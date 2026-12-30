package wailsapp

import (
	"fmt"
	"lumeterm/internal/platformupdate"
	"lumeterm/internal/updatedownload"
	"lumeterm/internal/wailsevents"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

// UpdateApp downloads a platform update package, verifies it, and stores it as
// pending. Windows portable builds replace the executable immediately; other
// platforms apply the update in ApplyUpdate or on normal exit after DeferUpdate.
func (a *App) UpdateApp(downloadUrl string, filename string, proxyFirst bool) error {
	a.clearPendingUpdate()
	// 1. 强制 HTTPS + 仅允许 GitHub Release 资产下载地址
	if !strings.HasPrefix(downloadUrl, "https://") {
		return fmt.Errorf("更新地址必须使用 HTTPS")
	}
	if !platformupdate.IsAllowedDownloadURL(downloadUrl) {
		return fmt.Errorf("更新地址无效：仅允许 GitHub Release 安装包下载链接")
	}
	// Release asset names must not escape the temporary/download directory.
	filename = filepath.Base(strings.TrimSpace(filename))
	if !platformupdate.IsAllowedFilename(filename) {
		return fmt.Errorf("更新文件名无效或不受支持: %s", filename)
	}
	if goruntime.GOOS == "linux" {
		suffix := a.GetLinuxUpdatePackageSuffix()
		assetURL, err := url.Parse(downloadUrl)
		if suffix == "" || !strings.HasSuffix(strings.ToLower(filename), suffix) || err != nil || filepath.Base(assetURL.Path) != filename {
			return fmt.Errorf("未找到可安装的更新包，已取消自动替换")
		}
	}
	// 2. 下载新文件（带超时，防止慢网络永久阻塞）
	// ponytail: 对每个 URL 尝试完整的 下载→写入磁盘 流程，失败再试下一个。
	// 旧实现只在 Get() 阶段切换 URL，io.Copy 阶段超时直接放弃（"failed to save update file"），
	// 不会重试代理 URL。大文件 + 慢网络下直连极易在 body 读取阶段超时。
	client := updatedownload.NewHTTPClient()
	ghProxies := []string{"https://ghproxy.net/", "https://gh-proxy.com/", "https://proxy.gitwarp.top/"}
	var tryUrls []string
	if strings.Contains(downloadUrl, "github.com") {
		if proxyFirst {
			tryUrls = []string{ghProxies[0] + downloadUrl, ghProxies[1] + downloadUrl, ghProxies[2] + downloadUrl, downloadUrl}
		} else {
			tryUrls = []string{downloadUrl, ghProxies[0] + downloadUrl, ghProxies[1] + downloadUrl, ghProxies[2] + downloadUrl}
		}
	} else {
		tryUrls = []string{downloadUrl}
	}

	isDeb := strings.HasSuffix(strings.ToLower(filename), ".deb")
	isRpm := strings.HasSuffix(strings.ToLower(filename), ".rpm")
	isDmg := strings.HasSuffix(strings.ToLower(filename), ".dmg")
	isSetup := strings.Contains(strings.ToLower(filename), "installer") || strings.Contains(strings.ToLower(filename), "setup")
	var targetPath string
	var exePath string
	var needsElevated bool

	// 获取可执行文件路径，后续 deb 安装和便携版替换都可能需要
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("could not determine executable path: %w", err)
	}
	exePath = exe

	if isSetup || isDeb || isRpm || isDmg {
		// 安装包、.deb、.rpm 和 .dmg 都下载到临时目录
		targetPath = filepath.Join(os.TempDir(), filename)
	} else {
		// 便携版：下载到 exe 同级目录，或权限不足时降级到临时目录
		targetPath = exePath + ".update"

		// Test write access to exe directory upfront.
		// On Linux the app may be installed in /usr/bin/ where regular users
		// lack write permission, so we fall back to the temp directory.
		testFile, err := os.Create(targetPath)
		if err != nil {
			if os.IsPermission(err) {
				targetPath = filepath.Join(os.TempDir(), filepath.Base(exePath)+".update")
				needsElevated = true
			} else {
				return fmt.Errorf("could not create temporary update file: %w", err)
			}
		} else {
			testFile.Close()
			os.Remove(targetPath)
		}
	}

	downloader := updatedownload.Downloader{
		Client: client,
		Progress: func(progress float64) {
			wailsevents.Emit("app-update-progress", progress)
		},
	}

	// 2.5 先取远端 SHA256：既用于校验新下载的包，也用于判断上次已下载的包能否直接复用。
	expectedHash, shaErr := fetchExpectedSHA256(client, tryUrls)
	if shaErr != nil {
		return fmt.Errorf("failed to fetch .sha256 file: %w", shaErr)
	}

	if fileMatchesSHA256(targetPath, expectedHash) {
		downloader.Progress(100)
		fmt.Printf("[UpdateApp] 复用已下载更新包: %s\n", targetPath)
	} else {
		_ = os.Remove(targetPath)
		var lastErr error
		var failedSources []string
		for i, u := range tryUrls {
			src := updatedownload.SourceLabel(u)
			err := downloader.Download(a.ctx, u, targetPath)
			if err != nil {
				_ = os.Remove(targetPath)
				failedSources = append(failedSources, src)
				lastErr = err
				if i+1 < len(tryUrls) {
					next := updatedownload.SourceLabel(tryUrls[i+1])
					fmt.Printf("[UpdateApp] %s 整源失败，换源 → %s: %v\n", src, next, err)
					// 换源时进度归零，避免接在上一源半成品后面
					downloader.Progress(0)
				} else {
					fmt.Printf("[UpdateApp] %s 整源失败，无更多源: %v\n", src, err)
				}
				continue
			}

			lastErr = nil
			break
		}
		if lastErr != nil {
			if len(failedSources) == 0 {
				return fmt.Errorf("更新下载失败: %w", lastErr)
			}
			return fmt.Errorf("所有下载源均失败（%s）: %w", strings.Join(failedSources, " → "), lastErr)
		}

		actualHashHex, hashErr := fileSHA256(targetPath)
		if hashErr != nil {
			_ = os.Remove(targetPath)
			return fmt.Errorf("failed to hash downloaded file: %w", hashErr)
		}
		if !strings.EqualFold(actualHashHex, expectedHash) {
			_ = os.Remove(targetPath)
			return fmt.Errorf("SHA256 mismatch: expected %s, got %s", expectedHash, actualHashHex)
		}
	}

	portableReplaced := false
	if goruntime.GOOS == "windows" && !isSetup && !isDeb && !isRpm && !isDmg {
		if needsElevated {
			if err := platformupdate.ApplyElevated(targetPath, exePath); err != nil {
				return err
			}
		} else if err := replacePortableExecutable(targetPath, exePath); err != nil {
			return err
		}
		portableReplaced = true
	}

	a.setPendingUpdate(&pendingUpdateState{
		targetPath:       targetPath,
		exePath:          exePath,
		filename:         filename,
		isDeb:            isDeb,
		isRpm:            isRpm,
		isDmg:            isDmg,
		isSetup:          isSetup,
		needsElevated:    needsElevated,
		portableReplaced: portableReplaced,
	})
	return nil
}

// ApplyUpdate applies the update package downloaded by UpdateApp and restarts
// the application. It is called only after the user confirms the restart.
func (a *App) ApplyUpdate() error {
	pending := a.takePendingUpdate()
	if pending == nil {
		return fmt.Errorf("没有待应用的更新")
	}
	if pending.portableReplaced {
		if err := platformupdate.Restart(pending.exePath); err != nil {
			return err
		}
		os.Exit(0)
		return nil
	}
	if _, err := os.Stat(pending.targetPath); err != nil {
		return fmt.Errorf("更新包不存在，请重新下载: %w", err)
	}

	// 3. 处理 .deb 包安装（Linux）
	if pending.isDeb {
		if err := platformupdate.InstallDeb(pending.targetPath); err != nil {
			return err
		}
		// dpkg -i 已替换 /usr/bin/lumeterm，重启为新版本
		if err := platformupdate.Restart(pending.exePath); err != nil {
			return err
		}
		os.Exit(0)
		return nil
	}

	// 3.5 处理 .rpm 包安装（Linux）
	if pending.isRpm {
		if err := platformupdate.InstallRPM(pending.targetPath); err != nil {
			return err
		}
		if err := platformupdate.Restart(pending.exePath); err != nil {
			return err
		}
		os.Exit(0)
		return nil
	}

	// 4. macOS DMG 由独立更新进程替换 .app，并在旧进程退出后重启。
	if pending.isDmg {
		if err := platformupdate.InstallDMG(pending.targetPath, pending.exePath); err != nil {
			return err
		}
		os.Exit(0)
		return nil
	}

	// Windows 安装包交给系统安装器处理；其他文件走 Portable 替换。
	if pending.isSetup {
		if err := platformupdate.LaunchInstaller(pending.targetPath); err != nil {
			return err
		}
		// 退出当前应用以解除目录锁定
		os.Exit(0)
		return nil
	}

	// Portable 热更替换逻辑
	if pending.needsElevated {
		if err := platformupdate.ApplyElevated(pending.targetPath, pending.exePath); err != nil {
			return err
		}
	} else if err := replacePortableExecutable(pending.targetPath, pending.exePath); err != nil {
		return err
	}

	if err := platformupdate.Restart(pending.exePath); err != nil {
		return err
	}

	os.Exit(0)
	return nil
}

// DeferUpdate marks the downloaded update to be applied when the app exits normally.
func (a *App) DeferUpdate() error {
	a.pendingUpdateMu.Lock()
	defer a.pendingUpdateMu.Unlock()
	if a.pendingUpdate == nil {
		return nil
	}
	a.applyPendingOnExit = true
	return nil
}
