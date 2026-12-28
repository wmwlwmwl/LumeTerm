package transfer

import (
	"testing"

	"github.com/pkg/sftp"
)

// 新建终端需要通道时，上传池应能关闭空闲 client 并归还额度。
func TestCloseIdleClientsReleasesReservations(t *testing.T) {
	pool := newSFTPUploadPool(nil, 4, DefaultTuning())
	released := 0
	pool.releaseChannels = func(n int) {
		released += n
	}
	pool.mu.Lock()
	pool.created = 2
	pool.idleClients = []*sftp.Client{nil, nil}
	pool.mu.Unlock()

	if n := pool.CloseIdleClients(1); n != 1 {
		t.Fatalf("应关闭 1 个空闲 client，实际 %d", n)
	}
	if released != 1 {
		t.Fatalf("应归还 1 个通道额度，实际 %d", released)
	}
	pool.mu.Lock()
	created := pool.created
	idle := len(pool.idleClients)
	pool.mu.Unlock()
	if created != 1 || idle != 1 {
		t.Fatalf("关闭后应剩 1 个 client，实际 created=%d idle=%d", created, idle)
	}

	if n := pool.CloseIdleClients(5); n != 1 {
		t.Fatalf("最多只能关闭剩余 1 个空闲 client，实际 %d", n)
	}
	if released != 2 {
		t.Fatalf("累计应归还 2 个额度，实际 %d", released)
	}
}
