package transfer

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lumeterm/internal/stallguard"
)

type downloadTransferTask struct {
	id              string
	sessionId       string
	cancel          context.CancelFunc
	mu              sync.Mutex
	localTempDir    string
	localTargetPath string
	remoteArchive   string
}

func (task *downloadTransferTask) setLocalTempDir(localTempDir string) {
	task.mu.Lock()
	task.localTempDir = localTempDir
	task.mu.Unlock()
}

func (task *downloadTransferTask) clearLocalTempDir() {
	task.mu.Lock()
	task.localTempDir = ""
	task.mu.Unlock()
}

func (task *downloadTransferTask) setLocalTargetPath(localTargetPath string) {
	task.mu.Lock()
	task.localTargetPath = localTargetPath
	task.mu.Unlock()
}

func (task *downloadTransferTask) clearLocalTargetPath() {
	task.mu.Lock()
	task.localTargetPath = ""
	task.mu.Unlock()
}

func (task *downloadTransferTask) setRemoteArchive(remoteArchive string) {
	task.mu.Lock()
	task.remoteArchive = remoteArchive
	task.mu.Unlock()
}

func (task *downloadTransferTask) clearRemoteArchive() {
	task.mu.Lock()
	task.remoteArchive = ""
	task.mu.Unlock()
}

func (task *downloadTransferTask) snapshot() (string, string, string) {
	task.mu.Lock()
	defer task.mu.Unlock()
	return task.localTempDir, task.localTargetPath, task.remoteArchive
}

func (task *downloadTransferTask) cleanupLocal() {
	localTempDir, localTargetPath, _ := task.snapshot()
	if localTempDir != "" {
		_ = os.RemoveAll(localTempDir)
		task.clearLocalTempDir()
	}
	if localTargetPath != "" {
		_ = os.RemoveAll(localTargetPath)
		task.clearLocalTargetPath()
	}
}

func (task *downloadTransferTask) cleanup(service *Service) {
	task.cleanupLocal()
	_, _, remoteArchive := task.snapshot()
	if remoteArchive != "" {
		_ = service.backend.DeleteRemote(context.Background(), task.sessionId, remoteArchive, false)
		task.clearRemoteArchive()
	}
}

func (task *downloadTransferTask) detachOnDisconnect() (string, string) {
	task.mu.Lock()
	defer task.mu.Unlock()
	localTempDir := task.localTempDir
	localTargetPath := task.localTargetPath
	task.localTempDir = ""
	task.localTargetPath = ""
	task.remoteArchive = ""
	return localTempDir, localTargetPath
}

func cleanupDownloadLocalPaths(localTempDir, localTargetPath string) {
	if localTempDir != "" {
		_ = os.RemoveAll(localTempDir)
	}
	if localTargetPath != "" {
		_ = os.RemoveAll(localTargetPath)
	}
}
func (s *Service) registerDownloadTransferTask(downloadID string, task *downloadTransferTask) error {
	if downloadID == "" {
		return fmt.Errorf("missing download id")
	}
	if _, loaded := s.downloadTasks.LoadOrStore(downloadID, task); loaded {
		return fmt.Errorf("download transfer already exists")
	}
	return nil
}

func (s *Service) unregisterDownloadTransferTask(downloadID string, task *downloadTransferTask) {
	if current, ok := s.downloadTasks.Load(downloadID); ok && current == task {
		s.downloadTasks.Delete(downloadID)
	}
}

func (s *Service) abortDownloadTransferTaskByID(downloadID string, task *downloadTransferTask) {
	if task == nil {
		return
	}
	task.cancel()
	task.cleanup(s)
	if downloadID != "" {
		s.downloadTasks.Delete(downloadID)
	}
}

func (s *Service) AbortDownloadTransfer(identifier string) error {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return fmt.Errorf("missing download identifier")
	}
	if current, ok := s.downloadTasks.Load(identifier); ok {
		task, _ := current.(*downloadTransferTask)
		s.abortDownloadTransferTaskByID(identifier, task)
		return nil
	}
	s.downloadTasks.Range(func(key, value any) bool {
		downloadID, _ := key.(string)
		task, _ := value.(*downloadTransferTask)
		if task != nil && task.sessionId == identifier {
			s.abortDownloadTransferTaskByID(downloadID, task)
		}
		return true
	})
	return nil
}

type DownloadProgress struct {
	SessionID  string
	DownloadID string
	Mode       string
	Phase      string
	Status     string
	Progress   float64
	BytesDone  int64
	BytesTotal int64
	Current    string
	Detail     string
}

func (s *Service) emitDownloadTransferProgress(sessionId string, downloadID string, mode string, phase string, status string, progress float64, bytesDone int64, bytesTotal int64, current string, detail string) {
	s.sink.Emit("download-transfer-progress-"+sessionId, DownloadProgress{
		SessionID: sessionId, DownloadID: downloadID, Mode: mode, Phase: phase, Status: status,
		Progress: ClampPercent(progress), BytesDone: bytesDone, BytesTotal: bytesTotal,
		Current: current, Detail: detail,
	})
}

// downloadProgressWriter 只做磁盘写入与原子计数，绝不在 Write 内触发进度上报。
// pkg/sftp 的 File.WriteTo 采用严格按 offset 串行的 Reduce 阶段，w.Write 是整条下载
// 流水线的唯一出口；一旦在这里触发事件（同步 IPC 到 WebView）或抢占
// 带锁的 MCP 传输存储，所有并发读 worker 都会堵在投递上，调度协程随之停止派发，
// 表现为进度长时间停在 0 之后极慢推进。上传路径之所以不受影响，是因为它的进度上报
// 发生在多个并行 worker 内部，单个 worker 被阻塞不会冻结整条流水线。
type downloadProgressWriter struct {
	ctx       context.Context
	dst       io.Writer
	totalSize int64
	copied    atomic.Int64
}

func (w *downloadProgressWriter) Write(p []byte) (int, error) {
	if err := ensureContextActive(w.ctx); err != nil {
		return 0, err
	}
	written, err := w.dst.Write(p)
	if written > 0 {
		w.copied.Add(int64(written))
	}
	return written, err
}

// startDownloadProgressReporter 用独立协程按固定间隔上报进度，把 IPC 开销从数据
// 流水线的关键路径上彻底移出。返回的 stop 函数会结束协程。
func startDownloadProgressReporter(ctx context.Context, writer *downloadProgressWriter, totalSize int64, onProgress func(int64, int64)) func() {
	if onProgress == nil {
		return func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		lastReported := int64(-1)
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				current := writer.copied.Load()
				if current == lastReported {
					continue
				}
				lastReported = current
				onProgress(current, totalSize)
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

func copyReaderWithProgressContext(ctx context.Context, dst io.Writer, src io.Reader, totalSize int64, onProgress func(int64, int64)) error {
	writer := &downloadProgressWriter{
		ctx:       ctx,
		dst:       dst,
		totalSize: totalSize,
	}
	stopReporter := startDownloadProgressReporter(ctx, writer, totalSize, onProgress)
	_, copyErr := io.Copy(writer, src)
	stopReporter()
	if copyErr != nil {
		return copyErr
	}
	if err := ensureContextActive(ctx); err != nil {
		return err
	}
	// 部分服务器对超长 READ 只回短数据甚至提前 EOF,pkg/sftp 的并发读会把它当
	// 正常结束(io.Copy 返回 nil)。这里校验实际字节数,把静默截断变成显式失败,
	// 让上层 cleanup 删除半成品而不是留下损坏文件(issue #334)。
	if totalSize > 0 {
		if copied := writer.copied.Load(); copied < totalSize {
			return fmt.Errorf("download incomplete: received %d of %d bytes (remote returned short reads or early EOF)", copied, totalSize)
		}
	}
	if onProgress != nil {
		onProgress(writer.copied.Load(), totalSize)
	}
	return nil
}

func sanitizeDownloadArchiveName(name string) string {
	replacer := strings.NewReplacer(
		"/", "_",
		"\\", "_",
		":", "_",
		"*", "_",
		"?", "_",
		"\"", "_",
		"<", "_",
		">", "_",
		"|", "_",
		" ", "_",
	)
	cleaned := replacer.Replace(strings.TrimSpace(name))
	if cleaned == "" {
		return "download"
	}
	return cleaned
}

// wrapSFTPStallError 把「看门狗已触发」的上下文补进底层 IO 错误，便于用户理解
// 不是普通断连，而是远端 SFTP 长时间无进展被主动中断。
func wrapSFTPStallError(stall *stallguard.Guard, err error) error {
	if err == nil {
		return nil
	}
	if stall != nil && stall.Stalled() {
		return fmt.Errorf("%w (last error: %v)", stall.Err(), err)
	}
	return err
}

// newDownloadStallGuard 仅在专用 SFTP 通道上启用看门狗；回退共享 client 时没有
// 安全的关闭方式（会误伤终端），保持旧行为。
func newDownloadStallGuard(dedicated bool, closeFn func()) *stallguard.Guard {
	if !dedicated {
		return nil
	}
	return stallguard.New(stallguard.DefaultIdleLimit, stallguard.DefaultInterval, closeFn)
}

func touchDownloadStall(stall *stallguard.Guard) {
	if stall != nil {
		stall.Touch()
	}
}

func ensureLocalDirectoryAvailable(localDir string) error {
	cleaned := strings.TrimSpace(localDir)
	if cleaned == "" {
		return fmt.Errorf("missing local directory")
	}
	return os.MkdirAll(cleaned, 0o755)
}

func extractTarGzArchive(ctx context.Context, archivePath string, destinationDir string) error {
	if err := ensureLocalDirectoryAvailable(destinationDir); err != nil {
		return err
	}
	archiveFile, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer archiveFile.Close()

	gzipReader, err := gzip.NewReader(archiveFile)
	if err != nil {
		return err
	}
	defer gzipReader.Close()

	tarReader := tar.NewReader(gzipReader)
	cleanDestination := filepath.Clean(destinationDir)
	for {
		if err := ensureContextActive(ctx); err != nil {
			return err
		}
		header, err := tarReader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		targetPath := filepath.Join(cleanDestination, filepath.FromSlash(header.Name))
		cleanTargetPath := filepath.Clean(targetPath)
		if cleanTargetPath != cleanDestination && !strings.HasPrefix(cleanTargetPath, cleanDestination+string(os.PathSeparator)) {
			return fmt.Errorf("archive entry escapes destination: %s", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(cleanTargetPath, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(cleanTargetPath), 0o755); err != nil {
				return err
			}
			targetFile, err := os.OpenFile(cleanTargetPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(header.Mode))
			if err != nil {
				return err
			}
			if err := copyReaderWithProgressContext(ctx, targetFile, tarReader, header.Size, nil); err != nil {
				targetFile.Close()
				return err
			}
			if err := targetFile.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// 校验符号链接目标解析后仍落在解压目录内，防止恶意包借链接写出界
			linkDest := filepath.Clean(filepath.Join(filepath.Dir(cleanTargetPath), filepath.FromSlash(header.Linkname)))
			if linkDest != cleanDestination && !strings.HasPrefix(linkDest, cleanDestination+string(os.PathSeparator)) {
				return fmt.Errorf("archive symlink escapes destination: %s", header.Name)
			}
			if err := os.MkdirAll(filepath.Dir(cleanTargetPath), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(header.Linkname, cleanTargetPath); err != nil && !os.IsExist(err) {
				return err
			}
		default:
			return fmt.Errorf("unsupported archive entry type: %s", header.Name)
		}
	}
}

func (s *Service) DownloadFileToLocal(sessionId string, downloadID string, remotePath string, localPath string, optionsJSON string) error {
	options := ParseDownloadConflictOptions(optionsJSON)
	localPath = filepath.Clean(strings.TrimSpace(localPath))
	if localPath == "" {
		return fmt.Errorf("missing local path")
	}
	localTargetExisted := false
	if _, err := os.Stat(localPath); err == nil {
		localTargetExisted = true
		if options.StrategyFor(".") == DownloadConflictStrategyAutoRename {
			renamedPath, renameErr := BuildDownloadRenamedPath(localPath, options.RenameSuffixMode, false)
			if renameErr != nil {
				return renameErr
			}
			localPath = renamedPath
			localTargetExisted = false
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &downloadTransferTask{
		id:        downloadID,
		sessionId: sessionId,
		cancel:    cancel,
	}
	if err := s.registerDownloadTransferTask(downloadID, task); err != nil {
		cancel()
		return err
	}
	defer func() {
		cancel()
		task.cleanup(s)
		s.unregisterDownloadTransferTask(downloadID, task)
	}()
	if !localTargetExisted {
		task.setLocalTargetPath(localPath)
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}
	sftpClient, closeSFTP, dedicated, err := s.openDownloadSFTP(sessionId)
	if err != nil {
		return err
	}
	defer closeSFTP()
	// 下载专用通道的看门狗：120s 无字节进展即关闭本次通道，让阻塞的 Read 立刻返回。
	stall := newDownloadStallGuard(dedicated, closeSFTP)
	if stall != nil {
		defer stall.Stop()
	}

	src, err := sftpClient.Open(remotePath)
	if err != nil {
		return wrapSFTPStallError(stall, err)
	}
	defer src.Close()

	remoteInfo, err := src.Stat()
	if err != nil {
		return err
	}
	totalSize := remoteInfo.Size()

	if existingInfo, err := os.Stat(localPath); err == nil {
		if existingInfo.IsDir() {
			if err := os.RemoveAll(localPath); err != nil {
				return err
			}
		} else if options.StrategyFor(".") == DownloadConflictStrategyDiffOverwrite && !AreDownloadFilesDifferent(existingInfo, remoteInfo, options) {
			task.clearLocalTargetPath()
			s.emitDownloadTransferProgress(sessionId, downloadID, "download-file", "completed", "completed", 100, totalSize, totalSize, filepath.Base(remotePath), "skipped")
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	dst, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer dst.Close()

	fileName := filepath.Base(remotePath)
	s.emitDownloadTransferProgress(sessionId, downloadID, "download-file", "downloading", "uploading", 0, 0, totalSize, fileName, "")
	if err := copyReaderWithProgressContext(ctx, dst, src, totalSize, func(done int64, total int64) {
		touchDownloadStall(stall)
		progress := float64(100)
		if total > 0 {
			progress = float64(done) / float64(total) * 100
		}
		s.emitDownloadTransferProgress(sessionId, downloadID, "download-file", "downloading", "uploading", progress, done, total, fileName, "")
	}); err != nil {
		return wrapSFTPStallError(stall, err)
	}
	if err := SyncPathTimestamps(localPath, remoteInfo.ModTime()); err != nil {
		return err
	}
	task.clearLocalTargetPath()
	s.emitDownloadTransferProgress(sessionId, downloadID, "download-file", "completed", "completed", 100, totalSize, totalSize, fileName, "")
	return nil
}

// resolveLocalDownloadPath 将远端相对路径映射到下载临时根目录内，并校验结果不逃出该目录。
func resolveLocalDownloadPath(tempRoot string, relativePath string) (string, error) {
	if relativePath == "" {
		return tempRoot, nil
	}
	localPath := filepath.Join(tempRoot, filepath.FromSlash(relativePath))
	rel, err := filepath.Rel(tempRoot, localPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("invalid download path %q", relativePath)
	}
	return localPath, nil
}

func (s *Service) DownloadDirectoryToLocal(sessionId string, downloadID string, remotePath string, localRoot string, optionsJSON string) error {
	options := ParseDownloadConflictOptions(optionsJSON)
	normalizedRemotePath := NormalizeRemoteDownloadPath(remotePath)
	if normalizedRemotePath == "" || normalizedRemotePath == "/" {
		return fmt.Errorf("invalid remote directory")
	}
	localRoot = filepath.Clean(strings.TrimSpace(localRoot))
	if localRoot == "" {
		return fmt.Errorf("missing local directory")
	}
	localTargetExisted := false
	if _, err := os.Stat(localRoot); err == nil {
		localTargetExisted = true
		if options.StrategyFor(".") == DownloadConflictStrategyAutoRename {
			renamedPath, renameErr := BuildDownloadRenamedPath(localRoot, options.RenameSuffixMode, true)
			if renameErr != nil {
				return renameErr
			}
			localRoot = renamedPath
			localTargetExisted = false
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := ensureLocalDirectoryAvailable(filepath.Dir(localRoot)); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	task := &downloadTransferTask{
		id:        downloadID,
		sessionId: sessionId,
		cancel:    cancel,
	}
	if err := s.registerDownloadTransferTask(downloadID, task); err != nil {
		cancel()
		return err
	}
	defer func() {
		cancel()
		task.cleanup(s)
		s.unregisterDownloadTransferTask(downloadID, task)
	}()

	if !localTargetExisted {
		task.setLocalTargetPath(localRoot)
	}
	tempDir, err := os.MkdirTemp("", "lumeterm-download-dir-*")
	if err != nil {
		return err
	}
	task.setLocalTempDir(tempDir)

	sftpClient, closeSFTP, dedicated, err := s.openDownloadSFTP(sessionId)
	if err != nil {
		return err
	}
	defer closeSFTP()
	stall := newDownloadStallGuard(dedicated, closeSFTP)
	if stall != nil {
		defer stall.Stop()
	}

	treeEntries, err := collectRemoteTree(ctx, sftpClient, normalizedRemotePath, func() { touchDownloadStall(stall) })
	if err != nil {
		return wrapSFTPStallError(stall, err)
	}
	var totalBytes int64
	var fileCount int64
	for _, entry := range treeEntries {
		if entry.info != nil && !entry.info.IsDir() {
			totalBytes += entry.info.Size()
			fileCount++
		}
	}
	s.emitDownloadTransferProgress(sessionId, downloadID, "download-directory", "downloading", "uploading", 0, 0, totalBytes, "", fmt.Sprintf("%d files", fileCount))

	tempRoot := filepath.Join(tempDir, RemoteDownloadBaseName(normalizedRemotePath))
	dirEntries := make([]remoteTreeEntry, 0, len(treeEntries))
	fileEntries := make([]remoteTreeEntry, 0, len(treeEntries))
	for _, entry := range treeEntries {
		if err := ensureContextActive(ctx); err != nil {
			_ = os.RemoveAll(tempDir)
			return err
		}
		localPath, err := resolveLocalDownloadPath(tempRoot, entry.relativePath)
		if err != nil {
			return err
		}
		if entry.info.IsDir() {
			if err := os.MkdirAll(localPath, 0o755); err != nil {
				return err
			}
			dirEntries = append(dirEntries, entry)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
			return err
		}
		fileEntries = append(fileEntries, entry)
	}

	// 文件并发下载：专用 SFTP 通道上并发 Open/Read，进度按原子字节数汇总。
	// 共享 client 回退时无法安全关闭通道来打断阻塞中的 Open/Read，退回串行以保持
	// 旧实现“首错立即返回”的行为；专用通道首错时主动关闭通道解除在途请求阻塞。
	downloadCtx, cancelDownloads := context.WithCancel(ctx)
	defer cancelDownloads()
	var downloaded atomic.Int64
	var progressMu sync.Mutex
	var firstErr error
	var errOnce sync.Once
	setErr := func(err error) {
		if err == nil {
			return
		}
		errOnce.Do(func() {
			firstErr = err
			cancelDownloads()
			if dedicated && closeSFTP != nil {
				closeSFTP()
			}
		})
	}
	maxConcurrentFileDownloads := options.MaxConcurrentFiles
	if maxConcurrentFileDownloads <= 0 {
		maxConcurrentFileDownloads = defaultDownloadMaxConcurrentFiles
	}
	if !dedicated {
		maxConcurrentFileDownloads = 1
	}
	sem := make(chan struct{}, maxConcurrentFileDownloads)
	var wg sync.WaitGroup
downloadLoop:
	for _, entry := range fileEntries {
		if err := ensureContextActive(downloadCtx); err != nil {
			setErr(err)
			break
		}
		select {
		case sem <- struct{}{}:
		case <-downloadCtx.Done():
			setErr(downloadCtx.Err())
			break downloadLoop
		}
		wg.Add(1)
		go func(entry remoteTreeEntry) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := ensureContextActive(downloadCtx); err != nil {
				setErr(err)
				return
			}
			localPath, err := resolveLocalDownloadPath(tempRoot, entry.relativePath)
			if err != nil {
				setErr(err)
				return
			}
			src, err := sftpClient.Open(entry.remotePath)
			if err != nil {
				setErr(err)
				return
			}
			dst, err := os.Create(localPath)
			if err != nil {
				_ = src.Close()
				setErr(err)
				return
			}
			var lastReported int64
			copyErr := copyReaderWithProgressContext(downloadCtx, dst, src, entry.info.Size(), func(done int64, total int64) {
				touchDownloadStall(stall)
				delta := done - lastReported
				lastReported = done
				// Add 与事件发送放在同一把锁内，保证并发回调的进度事件按累计值单调不减
				progressMu.Lock()
				current := downloaded.Add(delta)
				progress := float64(100)
				if totalBytes > 0 {
					progress = float64(current) / float64(totalBytes) * 100
				}
				s.emitDownloadTransferProgress(sessionId, downloadID, "download-directory", "downloading", "uploading", progress, current, totalBytes, entry.remotePath, "")
				progressMu.Unlock()
			})
			closeDstErr := dst.Close()
			closeSrcErr := src.Close()
			if copyErr != nil {
				setErr(copyErr)
				return
			}
			if closeDstErr != nil {
				setErr(closeDstErr)
				return
			}
			if closeSrcErr != nil {
				setErr(closeSrcErr)
				return
			}
			if err := SyncPathTimestamps(localPath, entry.info.ModTime()); err != nil {
				setErr(err)
				return
			}
		}(entry)
	}
	wg.Wait()
	if firstErr != nil {
		return wrapSFTPStallError(stall, firstErr)
	}
	// 目录时间戳最后按子→父顺序回填，避免创建子项时把父目录 mtime 覆盖成当前时间。
	for i := len(dirEntries) - 1; i >= 0; i-- {
		entry := dirEntries[i]
		localPath, err := resolveLocalDownloadPath(tempRoot, entry.relativePath)
		if err != nil {
			return err
		}
		if err := SyncPathTimestamps(localPath, entry.info.ModTime()); err != nil {
			return err
		}
	}
	// 远端遍历/读取已结束，后面是本地应用目录（可能很慢）：停掉看门狗，
	// 避免本地耗时被误判成 SFTP 无进展。
	if stall != nil {
		stall.Stop()
	}
	if err := ensureContextActive(ctx); err != nil {
		_ = os.RemoveAll(tempDir)
		return err
	}
	finalPath, err := ApplyDownloadedDirectoryFromSource(tempRoot, localRoot, options)
	if err != nil {
		return err
	}
	localRoot = finalPath
	task.clearLocalTargetPath()
	s.emitDownloadTransferProgress(sessionId, downloadID, "download-directory", "completed", "completed", 100, totalBytes, totalBytes, localRoot, fmt.Sprintf("%d files", fileCount))
	return nil
}

func (s *Service) DownloadDirectoryCompressed(sessionId string, downloadID string, remotePath string, localRoot string, optionsJSON string) error {
	options := ParseDownloadConflictOptions(optionsJSON)
	normalizedRemotePath := NormalizeRemoteDownloadPath(remotePath)
	if normalizedRemotePath == "" || normalizedRemotePath == "/" {
		return fmt.Errorf("invalid remote directory")
	}
	localRoot = filepath.Clean(strings.TrimSpace(localRoot))
	if localRoot == "" {
		return fmt.Errorf("missing local directory")
	}
	localTargetExisted := false
	if _, err := os.Stat(localRoot); err == nil {
		localTargetExisted = true
		if options.StrategyFor(".") == DownloadConflictStrategyAutoRename {
			renamedPath, renameErr := BuildDownloadRenamedPath(localRoot, options.RenameSuffixMode, true)
			if renameErr != nil {
				return renameErr
			}
			localRoot = renamedPath
			localTargetExisted = false
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := ensureLocalDirectoryAvailable(filepath.Dir(localRoot)); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	task := &downloadTransferTask{
		id:        downloadID,
		sessionId: sessionId,
		cancel:    cancel,
	}
	if err := s.registerDownloadTransferTask(downloadID, task); err != nil {
		cancel()
		return err
	}
	defer func() {
		cancel()
		task.cleanup(s)
		s.unregisterDownloadTransferTask(downloadID, task)
	}()

	if !localTargetExisted {
		task.setLocalTargetPath(localRoot)
	}
	tempDir, err := os.MkdirTemp("", "lumeterm-download-*")
	if err != nil {
		return err
	}
	task.setLocalTempDir(tempDir)

	client, _, err := s.backend.ClientEntry(sessionId)
	if err != nil {
		return err
	}

	remoteParentDir := pathpkg.Dir(normalizedRemotePath)
	remoteBaseName := pathpkg.Base(normalizedRemotePath)
	remoteArchiveName := fmt.Sprintf(".lumeterm_download_%d_%s.tar.gz", time.Now().UnixNano(), sanitizeDownloadArchiveName(remoteBaseName))
	remoteArchivePath := pathpkg.Join(remoteParentDir, remoteArchiveName)
	localArchivePath := filepath.Join(tempDir, remoteArchiveName)
	task.setRemoteArchive(remoteArchivePath)

	s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "preparing", "uploading", 0, 0, 0, "", "")
	s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "compressing", "uploading", 0, 0, 0, remoteBaseName, "")
	compressCommand := fmt.Sprintf("cd %s && tar -czf %s %s", shellQuotePath(remoteParentDir), shellQuotePath(remoteArchiveName), shellQuotePath(remoteBaseName))
	// 大目录（GB 级）的 tar -czf 远端压缩常超过 30s，必须走长超时通道，
	// 否则会被短命令的 30s 兜底打断（用户反馈：2GB 文件夹下载必失败）。
	if _, err := s.backend.ExecuteLongCommand(ctx, client, compressCommand); err != nil {
		return err
	}

	// 压缩走 SSH exec 通道（已有 30min 上限与 ctx 取消），SFTP 专用通道只用于
	// 后续读取归档；看门狗在压缩完成后才启动，避免把合法的长时间压缩误判为卡死。
	sftpClient, closeSFTP, dedicated, err := s.openDownloadSFTP(sessionId)
	if err != nil {
		return err
	}
	defer closeSFTP()
	stall := newDownloadStallGuard(dedicated, closeSFTP)
	if stall != nil {
		defer stall.Stop()
	}

	remoteArchiveFile, err := sftpClient.Open(remoteArchivePath)
	if err != nil {
		return wrapSFTPStallError(stall, err)
	}
	defer remoteArchiveFile.Close()

	archiveStat, err := remoteArchiveFile.Stat()
	if err != nil {
		return wrapSFTPStallError(stall, err)
	}
	archiveSize := archiveStat.Size()

	localArchiveFile, err := os.Create(localArchivePath)
	if err != nil {
		return err
	}
	defer localArchiveFile.Close()

	s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "downloading", "uploading", 0, 0, archiveSize, remoteArchiveName, "")
	if err := copyReaderWithProgressContext(ctx, localArchiveFile, remoteArchiveFile, archiveSize, func(done int64, total int64) {
		touchDownloadStall(stall)
		progress := float64(100)
		if total > 0 {
			progress = float64(done) / float64(total) * 100
		}
		s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "downloading", "uploading", progress, done, total, remoteArchiveName, "")
	}); err != nil {
		return wrapSFTPStallError(stall, err)
	}

	s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "extracting", "uploading", 99, 0, 0, remoteArchiveName, "")
	// 归档已下载完成，后续是本地解压/应用（GB 级可能 >120s）：停掉看门狗，
	// 避免把本地耗时误判成 SFTP 无进展，也避免在收尾阶段触发无谓的通道关闭。
	if stall != nil {
		stall.Stop()
	}
	extractBaseDir := filepath.Join(tempDir, "extract")
	if err := os.MkdirAll(extractBaseDir, 0o755); err != nil {
		return err
	}
	if err := extractTarGzArchive(ctx, localArchivePath, extractBaseDir); err != nil {
		return err
	}
	extractedRoot := filepath.Join(extractBaseDir, remoteBaseName)
	if _, err := os.Stat(extractedRoot); err != nil {
		return err
	}
	finalPath, err := ApplyDownloadedDirectoryFromSource(extractedRoot, localRoot, options)
	if err != nil {
		return err
	}
	localRoot = finalPath
	task.clearLocalTargetPath()

	s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "cleanup-local", "uploading", 99, 0, 0, remoteArchiveName, "")
	_ = os.RemoveAll(tempDir)
	task.clearLocalTempDir()

	s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "cleanup-remote", "uploading", 99, 0, 0, remoteArchiveName, "")
	if err := s.backend.DeleteRemote(context.Background(), sessionId, remoteArchivePath, false); err != nil {
		return err
	}
	task.clearRemoteArchive()

	s.emitDownloadTransferProgress(sessionId, downloadID, "download-compressed", "completed", "completed", 100, archiveSize, archiveSize, localRoot, "")
	return nil
}
