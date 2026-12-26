//go:build linux || darwin

package platformruntime

import (
	"path/filepath"
	"testing"
)

func TestAcquireMainLivenessLockRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.lock")
	release, err := AcquireMainLivenessLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireMainLivenessLock(path); err == nil {
		t.Fatal("重复获取存活锁应失败")
	}
	release()
	release()

	releaseAgain, err := AcquireMainLivenessLock(path)
	if err != nil {
		t.Fatalf("释放后重新获取失败：%v", err)
	}
	releaseAgain()
}
