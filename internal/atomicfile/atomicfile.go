// Package atomicfile 提供跨平台的原子文件写入。
package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// writeMu 串行化写入与 rename：Windows 上并发 rename 同一目标会偶发 Access denied。
// 配置/状态写入都是小文件，全局串行不会成为瓶颈。
var writeMu sync.Mutex

// Write 原子写入文件：先写临时文件 + fsync，再 rename 覆盖。
// fsync 防止进程快速退出时 OS 缓存未刷盘导致数据丢失。
// 临时文件名唯一：同一路径被并发写入时各自写自己的临时文件，最后完成的 rename 生效。
func Write(path string, data []byte, perm os.FileMode) error {
	writeMu.Lock()
	defer writeMu.Unlock()
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("open temp file: %w", err)
	}
	tmpFile := f.Name()
	// rename 成功前任何失败都要清理临时文件
	defer func() {
		if tmpFile != "" {
			_ = os.Remove(tmpFile)
		}
	}()
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpFile, path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	tmpFile = ""
	return nil
}
