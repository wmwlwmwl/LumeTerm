package config

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// mutateOnReadStorage 在第一次读云端备份时触发回调，用来模拟「同步进行中用户又改了本地」。
type mutateOnReadStorage struct {
	*memoryStorage
	onRead func()
}

func (s *mutateOnReadStorage) ReadFile(name string) ([]byte, error) {
	if s.onRead != nil {
		fn := s.onRead
		s.onRead = nil
		fn()
	}
	return s.memoryStorage.ReadFile(name)
}

func TestAutoSyncProviderSkipsStaleWritebackWhenLocalChangedDuringSync(t *testing.T) {
	cm := testSyncManager(t)
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "a", Host: "a", LastModified: 10},
		{ID: "b", Host: "b", LastModified: 20},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.SetRecoveryPassword("密码"); err != nil {
		t.Fatal(err)
	}
	remote := &SyncSnapshot{Connections: []Connection{
		{ID: "a", Host: "a", LastModified: 30}, // 云端较新，本会触发本地回写
		{ID: "b", Host: "b", LastModified: 20},
	}}
	storage := &mutateOnReadStorage{
		memoryStorage: &memoryStorage{files: map[string][]byte{
			"connections_backup_20260101_000000.000_+0000.lumin2": encryptedSyncSnapshot(t, "密码", remote),
		}},
	}
	// 同步读取云端期间，用户又改了本地数据
	storage.onRead = func() {
		cm.mu.Lock()
		_ = cm.saveConnectionsFile([]Connection{
			{ID: "a", Host: "a-local", LastModified: 40},
			{ID: "b", Host: "b", LastModified: 40},
		})
		cm.mu.Unlock()
	}

	if err := cm.autoSyncProvider(storage, 0, "webdav"); !errors.Is(err, errSyncStale) {
		t.Fatalf("丢弃轮次应返回 errSyncStale（AutoSync 视为安全跳过），得到 %v", err)
	}
	got := cm.GetConnections()
	if got[0].Host != "a-local" || got[0].LastModified != 40 {
		t.Fatalf("同步期间的新改动被旧快照覆盖：%+v", got)
	}
	if len(storage.writes) != 0 {
		t.Fatalf("放弃的轮次不应上传旧快照：%v", storage.writes)
	}
	if !cm.syncPending.Load() {
		t.Fatal("放弃旧快照后应记录补跑")
	}
}

func TestRetrySyncReportsUnfinishedRoundWhenLocalChangedDuringSync(t *testing.T) {
	cm := testSyncManager(t)
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "a", Host: "a", LastModified: 10},
		{ID: "b", Host: "b", LastModified: 20},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.SetRecoveryPassword("密码"); err != nil {
		t.Fatal(err)
	}
	remote := &SyncSnapshot{Connections: []Connection{
		{ID: "a", Host: "a", LastModified: 30},
		{ID: "b", Host: "b", LastModified: 20},
	}}
	storage := &mutateOnReadStorage{
		memoryStorage: &memoryStorage{files: map[string][]byte{
			"connections_backup_20260101_000000.000_+0000.lumin2": encryptedSyncSnapshot(t, "密码", remote),
		}},
	}
	storage.onRead = func() {
		cm.mu.Lock()
		_ = cm.saveConnectionsFile([]Connection{
			{ID: "a", Host: "a-local", LastModified: 40},
			{ID: "b", Host: "b", LastModified: 40},
		})
		cm.mu.Unlock()
	}
	cm.syncProvidersForTest = func() ([]providerEntry, []providerFailure) {
		return []providerEntry{{provider: "webdav", storage: storage}}, nil
	}

	if msg := cm.RetrySync(); msg == "" {
		t.Fatal("手动重试的丢弃轮次必须返回未完成提示，不能报成功")
	}
	if len(storage.writes) != 0 {
		t.Fatalf("放弃的轮次不应上传旧快照：%v", storage.writes)
	}
}

func TestPersistSyncSnapshotRejectsStaleVersion(t *testing.T) {
	cm := testSyncManager(t)
	if err := cm.saveConnectionsFile([]Connection{{ID: "a", Host: "a-local", LastModified: 40}}); err != nil {
		t.Fatal(err)
	}
	snap := cm.localSyncSnapshot()
	snap.Connections = []Connection{{ID: "a", Host: "a-old", LastModified: 10}}
	// 同步开始后才发生的写入已把代次推高，旧快照不得落盘
	if err := cm.persistSyncSnapshot(snap, cm.syncDataVersion.Load()-1); !errors.Is(err, errSyncStale) {
		t.Fatalf("期望 errSyncStale，得到 %v", err)
	}
	if got := cm.GetConnections(); len(got) != 1 || got[0].Host != "a-local" {
		t.Fatalf("旧快照覆盖了新改动：%+v", got)
	}
}

func TestRetrySyncReportsUnfinishedRoundWhenNoProviderAvailable(t *testing.T) {
	cm := testSyncManager(t)
	if msg := cm.RetrySync(); msg == "" {
		t.Fatal("没有可用同步目标时必须返回未完成提示，不能报成功")
	}
}

func TestOrderSourceKeptWhenUploadFailsAfterLocalCommit(t *testing.T) {
	cm := testSyncManager(t)
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "a", Host: "a", LastModified: 100},
		{ID: "b", Host: "b", LastModified: 100},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.SetRecoveryPassword("密码"); err != nil {
		t.Fatal(err)
	}
	remote := &SyncSnapshot{Connections: []Connection{
		{ID: "b", Host: "b", LastModified: 200},
		{ID: "a", Host: "a", LastModified: 200},
	}}
	storage := &memoryStorage{
		files: map[string][]byte{
			"connections_backup_20260101_000000.000_+0000.lumin2": encryptedSyncSnapshot(t, "密码", remote),
		},
		writeErr: errors.New("上传失败"),
	}

	if err := cm.autoSyncProvider(storage, 0, "webdav"); err == nil {
		t.Fatal("上传失败应返回错误")
	}
	// 连接顺序已在本地按远端骨架落盘：来源必须已记录，重试成功后迁移不能重新压制它
	if !cm.syncDoneSinceStart.Load() || !cm.lastSyncRemoteOrderWon.Load() {
		t.Fatalf("落盘后即应记录远端顺序来源：done=%v remoteWon=%v",
			cm.syncDoneSinceStart.Load(), cm.lastSyncRemoteOrderWon.Load())
	}
}

func TestAutoSyncRerunsWhenRequestedWhileRunning(t *testing.T) {
	cm := testSyncManager(t)
	cm.autoSyncEnabledFile = filepath.Join(cm.configDir, "auto_sync_enabled.json")
	if err := cm.SetAutoSyncEnabled(true); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	cm.syncProvidersForTest = func() ([]providerEntry, []providerFailure) {
		calls.Add(1)
		return nil, nil
	}
	// 运行中再次触发只会置 pending（这里手动模拟），结束后应自动补跑
	cm.syncPending.Store(true)
	cm.AutoSync()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if calls.Load() >= 2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pending 请求未补跑：getSyncProviders calls=%d", calls.Load())
}
