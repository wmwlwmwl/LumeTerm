package sshmanager

import "testing"

// 上传通道必须给监控/exec 预留至少一个槽位：8 个终端 + 上限 10 时只能开 1 个上传通道，
// 第 2 个必须等待，归还后可以继续复用。
func TestUploadChannelGateReservesHeadroom(t *testing.T) {
	const connKey = "conn-gate"
	manager := NewSSHManager()
	manager.sessions["s1"] = &SessionData{ConnKey: connKey}
	manager.connTerminals[connKey] = []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8"}
	globalSSHChannelUsage.setMaxSessions(connKey, 10)
	t.Cleanup(func() { globalSSHChannelUsage.forget(connKey) })

	if !manager.tryReserveUploadChannel("s1") {
		t.Fatal("8 个终端时应允许 1 个上传通道")
	}
	if manager.tryReserveUploadChannel("s1") {
		t.Fatal("通道达到预留水位后不应再允许上传通道")
	}
	manager.releaseUploadChannels("s1", 1)
	if !manager.tryReserveUploadChannel("s1") {
		t.Fatal("归还额度后应能重新占用上传通道")
	}
	// 上传占满到预留水位时，新建终端必须先让上传让出通道；没有可让出的池则拒绝终端。
	if manager.ensureTerminalChannelHeadroom("s1") {
		t.Fatal("只剩预留槽位时不应允许直接新建终端")
	}
	manager.releaseUploadChannels("s1", 1)
	if !manager.ensureTerminalChannelHeadroom("s1") {
		t.Fatal("没有上传占用时应允许新建终端")
	}
}

// 连接彻底断开后必须清掉 MaxSessions 探测缓存，重连才会重新读取服务器配置。
func TestDisconnectForgetsChannelLimitProbe(t *testing.T) {
	const connKey = "conn-forget"
	manager := NewSSHManager()
	manager.sessions["s1"] = &SessionData{ConnKey: connKey}
	manager.connTerminals[connKey] = []string{"s1"}
	globalSSHChannelUsage.setMaxSessions(connKey, 15)
	t.Cleanup(func() { globalSSHChannelUsage.forget(connKey) })

	if !globalSSHChannelUsage.markLimitProbed(connKey) {
		t.Fatal("首次探测标记应返回 true")
	}
	if globalSSHChannelUsage.markLimitProbed(connKey) {
		t.Fatal("已探测过应返回 false")
	}
	manager.disconnect("s1", nil)
	if !globalSSHChannelUsage.markLimitProbed(connKey) {
		t.Fatal("断开连接后应允许重新探测 MaxSessions")
	}
	if got := globalSSHChannelUsage.getMaxSessions(connKey); got != defaultSSHMaxSessions {
		t.Fatalf("断开后缓存的 MaxSessions 应被清除，实际 %d", got)
	}
}
