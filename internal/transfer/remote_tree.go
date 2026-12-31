package transfer

import (
	"context"
	"fmt"
	"os"
	pathpkg "path"
	"sort"
	"strings"

	"github.com/pkg/sftp"
)

// remoteTreeEntry 是远端目录树中的一个条目（Lstat/ReadDir 语义，不跟随符号链接）。
type remoteTreeEntry struct {
	remotePath   string
	relativePath string
	info         os.FileInfo
}

const remoteTreeReadConcurrency = 8

// validateRemoteEntryName 拒绝恶意 SFTP 服务返回的 "."/".." 及含路径分隔符的名称：
// pkg/sftp 先用原始名称过滤 "."/".." 再做 path.Base，返回 "x/.." 时 child.Name() 会变成 ".."。
// 反斜杠只在本地平台将其视为路径分隔符（Windows）时拒绝，Unix 上它是合法文件名字符。
func validateRemoteEntryName(name string) error {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") || strings.ContainsRune(name, os.PathSeparator) {
		return fmt.Errorf("invalid remote entry name %q", name)
	}
	return nil
}

// collectRemoteTree 与 sftp.Client.Walk 语义一致（Lstat 根 + ReadDir 逐层展开，
// 不跟随符号链接），但目录读取并发执行，降低高延迟链路下多目录遍历的往返耗时。
// 返回条目按 relativePath 升序排列（父目录总在子项之前）。
func collectRemoteTree(ctx context.Context, client *sftp.Client, root string, touch func()) ([]remoteTreeEntry, error) {
	rootInfo, err := client.Lstat(root)
	if err != nil {
		return nil, err
	}
	if touch != nil {
		touch()
	}
	entries := []remoteTreeEntry{{remotePath: root, info: rootInfo}}
	if !rootInfo.IsDir() {
		return entries, nil
	}

	type dirTask struct {
		dir string
		rel string
	}
	type dirResult struct {
		task dirTask
		list []os.FileInfo
		err  error
	}

	walkCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan dirResult, remoteTreeReadConcurrency)
	pending := 0
	queue := []dirTask{{dir: root}}
	for pending > 0 || len(queue) > 0 {
		for len(queue) > 0 && pending < remoteTreeReadConcurrency {
			task := queue[0]
			queue = queue[1:]
			pending++
			go func(task dirTask) {
				list, err := client.ReadDirContext(walkCtx, task.dir)
				if touch != nil {
					touch()
				}
				select {
				case results <- dirResult{task: task, list: list, err: err}:
				case <-walkCtx.Done():
				}
			}(task)
		}
		select {
		case res := <-results:
			pending--
			if res.err != nil {
				return nil, res.err
			}
			for _, child := range res.list {
				name := child.Name()
				if err := validateRemoteEntryName(name); err != nil {
					return nil, err
				}
				rel := name
				if res.task.rel != "" {
					rel = res.task.rel + "/" + name
				}
				childPath := pathpkg.Join(res.task.dir, name)
				entries = append(entries, remoteTreeEntry{
					remotePath:   childPath,
					relativePath: rel,
					info:         child,
				})
				if child.IsDir() {
					queue = append(queue, dirTask{dir: childPath, rel: rel})
				}
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].relativePath < entries[j].relativePath
	})
	return entries, nil
}
