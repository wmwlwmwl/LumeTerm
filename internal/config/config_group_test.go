package config

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

func testConfigManagerForGroup(t *testing.T) *ConfigManager {
	t.Helper()
	dir := t.TempDir()
	key := make([]byte, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	return &ConfigManager{
		configDir: dir,
		connFile:  filepath.Join(dir, "connections.json"),
		key:       key,
		gcm:       gcm,
	}
}

// 明文存储策略自检：encrypt 恒等；decrypt 兼容旧密文（hex+GCM）与明文（含 hex 形明文）。
func TestPlaintextEncryptDecryptCompat(t *testing.T) {
	c := testConfigManagerForGroup(t)

	// encrypt 恒等
	for _, s := range []string{"", "pass", "密码🔑", "123456"} {
		got, err := c.encrypt(s)
		if err != nil || got != s {
			t.Fatalf("encrypt(%q)=%q err=%v，应为恒等", s, got, err)
		}
	}

	// decrypt：明文原样返回
	for _, s := range []string{"pass", "密码🔑", "123456", "-----BEGIN OPENSSH PRIVATE KEY-----\nabc"} {
		if got := c.decrypt(s); got != s {
			t.Fatalf("decrypt(明文 %q)=%q，应原样返回", s, got)
		}
	}

	// decrypt：旧密文（手工按旧格式 Seal）解出明文
	plain := "legacy-secret"
	nonce := make([]byte, c.gcm.NonceSize())
	ct := c.gcm.Seal(nonce, nonce, []byte(plain), nil)
	if got := c.decrypt(hex.EncodeToString(ct)); got != plain {
		t.Fatalf("decrypt(旧密文)=%q，应解出 %q", got, plain)
	}
}

func TestRenameConnectionGroup_Success(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", Group: "prod"},
		{ID: "2", Host: "b", Port: 22, Username: "u", Group: "prod"},
		{ID: "3", Host: "c", Port: 22, Username: "u", Group: "dev"},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	if err := cm.RenameConnectionGroup("prod", "production"); err != nil {
		t.Fatal(err)
	}
	got := cm.GetConnections()
	byID := map[string]Connection{}
	for _, c := range got {
		byID[c.ID] = c
	}
	if byID["1"].Group != "production" || byID["2"].Group != "production" {
		t.Fatalf("expected prod servers renamed, got %+v %+v", byID["1"], byID["2"])
	}
	if byID["3"].Group != "dev" {
		t.Fatalf("dev group should be unchanged, got %q", byID["3"].Group)
	}
	if byID["1"].LastModified == 0 {
		t.Fatal("LastModified should be set on renamed connections")
	}
}

func TestRenameConnectionGroup_DuplicateRejected(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", Group: "prod"},
		{ID: "2", Host: "b", Port: 22, Username: "u", Group: "dev"},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	err := cm.RenameConnectionGroup("prod", "dev")
	if err == nil || !strings.Contains(err.Error(), "分组名称已存在") {
		t.Fatalf("expected duplicate error, got %v", err)
	}
	got := cm.GetConnections()
	for _, c := range got {
		if c.ID == "1" && c.Group != "prod" {
			t.Fatalf("group should be unchanged on failure, got %q", c.Group)
		}
	}
}

func TestRenameConnectionGroup_EmptyNewRejected(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	err := cm.RenameConnectionGroup("prod", "   ")
	if err == nil || !strings.Contains(err.Error(), "分组名称不能为空") {
		t.Fatalf("expected empty name error, got %v", err)
	}
}

func TestRenameConnectionGroup_EmptyOldRejected(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	err := cm.RenameConnectionGroup("", "prod")
	if err == nil || !strings.Contains(err.Error(), "不能重命名未分组") {
		t.Fatalf("expected ungrouped error, got %v", err)
	}
}

func TestRenameConnectionGroup_SameNameNoop(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", Group: "prod"},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	if err := cm.RenameConnectionGroup("prod", " prod "); err != nil {
		t.Fatal(err)
	}
	got := cm.GetConnections()
	if len(got) != 1 || got[0].Group != "prod" {
		t.Fatalf("same-name rename should leave data unchanged: %+v", got)
	}
}

func TestRenameConnectionGroup_NoMatchingGroupNoop(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", Group: "dev"},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	if err := cm.RenameConnectionGroup("missing", "other"); err != nil {
		t.Fatal(err)
	}
	got := cm.GetConnections()
	if len(got) != 1 || got[0].Group != "dev" {
		t.Fatalf("unexpected change: %+v", got)
	}
}

func TestReorderConnections_Success(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u"},
		{ID: "2", Host: "b", Port: 22, Username: "u"},
		{ID: "3", Host: "c", Port: 22, Username: "u"},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	if err := cm.ReorderConnections([]string{"3", "1", "2"}); err != nil {
		t.Fatal(err)
	}
	got := cm.GetConnections()
	want := []string{"3", "1", "2"}
	if len(got) != len(want) {
		t.Fatalf("reordered length = %d, want %d", len(got), len(want))
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("reordered[%d].ID = %s, want %s", i, got[i].ID, id)
		}
		if got[i].LastModified == 0 {
			t.Fatalf("reordered[%d] LastModified should be bumped for sync", i)
		}
	}
}

func TestReorderConnections_Invalid(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u"},
		{ID: "2", Host: "b", Port: 22, Username: "u"},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	cases := []struct {
		name string
		ids  []string
	}{
		{"count mismatch", []string{"1"}},
		{"duplicate id", []string{"1", "1"}},
		{"unknown id", []string{"1", "x"}},
	}
	for _, tc := range cases {
		if err := cm.ReorderConnections(tc.ids); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
		got := cm.GetConnections()
		if len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
			t.Fatalf("%s: data should stay unchanged, got %+v", tc.name, got)
		}
	}
}

func TestMoveConnectionToGroup_Success(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", Group: "G1"},
		{ID: "2", Host: "b", Port: 22, Username: "u", Group: "G2"},
		{ID: "3", Host: "c", Port: 22, Username: "u", Group: "G1"},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	if err := cm.MoveConnectionToGroup("3", "G2", []string{"2", "3", "1"}); err != nil {
		t.Fatalf("MoveConnectionToGroup failed: %v", err)
	}
	got := cm.GetConnections()
	wantIDs := []string{"2", "3", "1"}
	wantGroups := []string{"G2", "G2", "G1"}
	if len(got) != len(wantIDs) {
		t.Fatalf("len = %d, want %d", len(got), len(wantIDs))
	}
	for i := range wantIDs {
		if got[i].ID != wantIDs[i] || got[i].Group != wantGroups[i] {
			t.Fatalf("got[%d] = {ID:%s Group:%s}, want {ID:%s Group:%s}", i, got[i].ID, got[i].Group, wantIDs[i], wantGroups[i])
		}
		if got[i].LastModified == 0 {
			t.Fatalf("got[%d].LastModified = 0, want bumped", i)
		}
	}

	if err := cm.MoveConnectionToGroup("missing", "G2", []string{"1", "2", "3"}); err == nil {
		t.Fatal("expected error for unknown id")
	}
	if err := cm.MoveConnectionToGroup("1", "G2", []string{"1"}); err == nil {
		t.Fatal("expected error for count mismatch")
	}
}

func TestMergeWithDeletionPropagation_OrderFollowsNewerSide(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	local := []Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", LastModified: 100},
		{ID: "2", Host: "b", Port: 22, Username: "u", LastModified: 100},
		{ID: "3", Host: "c", Port: 22, Username: "u", LastModified: 100},
	}
	remote := []Connection{
		{ID: "3", Host: "c", Port: 22, Username: "u", LastModified: 200},
		{ID: "1", Host: "a", Port: 22, Username: "u", LastModified: 200},
		{ID: "2", Host: "b", Port: 22, Username: "u", LastModified: 200},
	}

	merged, _ := cm.mergeWithDeletionPropagation(local, remote, 50)
	want := []string{"3", "1", "2"}
	if len(merged) != len(want) {
		t.Fatalf("merged length = %d, want %d", len(merged), len(want))
	}
	for i, id := range want {
		if merged[i].ID != id {
			t.Fatalf("merged[%d].ID = %s, want %s", i, merged[i].ID, id)
		}
	}
}

func TestMigrateLegacyGroupOrder_KeepsLastModified(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", LastModified: 100},
		{ID: "2", Host: "b", Port: 22, Username: "u", LastModified: 200},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	status, err := cm.MigrateLegacyGroupOrder([]string{"2", "1"})
	if err != nil {
		t.Fatal(err)
	}
	// 未配置同步后端：无法判定云端是否更新，只在本机生效并保留偏好重试
	if status != "pending" {
		t.Fatalf("status = %s, want pending", status)
	}
	got := cm.GetConnections()
	if len(got) != 2 || got[0].ID != "2" || got[1].ID != "1" {
		t.Fatalf("order = %+v", got)
	}
	// 无法判定时不得 bump LastModified，否则本地旧偏好会冒充最新覆盖其它设备顺序
	if got[0].LastModified != 200 || got[1].LastModified != 100 {
		t.Fatalf("LastModified changed by migration: %+v", got)
	}
	if _, err := cm.MigrateLegacyGroupOrder([]string{"1"}); err == nil {
		t.Fatal("expected error for count mismatch")
	}
}

func TestMigrateLegacyGroupOrder_AbandonsWhenManualSortHappened(t *testing.T) {
	cm := testSyncManager(t)
	cm.mu.Lock()
	if err := cm.saveConnectionsFile([]Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", LastModified: 100},
		{ID: "2", Host: "b", Port: 22, Username: "u", LastModified: 200},
	}); err != nil {
		cm.mu.Unlock()
		t.Fatal(err)
	}
	cm.connCacheDirty = true
	cm.mu.Unlock()

	// 迁移读云端期间，用户保存了新的手动排序
	cm.syncProvidersForTest = func() ([]providerEntry, []providerFailure) {
		cm.syncProvidersForTest = nil
		if err := cm.ReorderConnections([]string{"1", "2"}); err != nil {
			t.Fatalf("手动排序失败：%v", err)
		}
		return nil, nil
	}

	status, err := cm.MigrateLegacyGroupOrder([]string{"2", "1"})
	if err != nil {
		t.Fatal(err)
	}
	if status != "skipped" {
		t.Fatalf("status = %s, want skipped", status)
	}
	got := cm.GetConnections()
	if len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
		t.Fatalf("旧迁移覆盖了更新的手动排序：%+v", got)
	}
}

func TestNoteSyncOrderOutcomeRecordsRemoteSourceNotOrderDiff(t *testing.T) {
	cm := testConfigManagerForGroup(t)
	local := []Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", LastModified: 100},
		{ID: "2", Host: "b", Port: 22, Username: "u", LastModified: 100},
	}
	remote := []Connection{
		{ID: "1", Host: "a", Port: 22, Username: "u", LastModified: 200},
		{ID: "2", Host: "b", Port: 22, Username: "u", LastModified: 200},
	}
	// 云端更新但顺序恰好与本地文件相同：也必须记成远端胜出，不能靠顺序是否变化推断
	cm.noteSyncOrderOutcome(local, remote)
	if !cm.syncDoneSinceStart.Load() || !cm.lastSyncRemoteOrderWon.Load() {
		t.Fatal("cloud newer should record remote order won even when order matches local")
	}

	cmLocal := testConfigManagerForGroup(t)
	cmLocal.noteSyncOrderOutcome(remote, local)
	if !cmLocal.syncDoneSinceStart.Load() || cmLocal.lastSyncRemoteOrderWon.Load() {
		t.Fatal("local newer must not record remote order won")
	}
}
