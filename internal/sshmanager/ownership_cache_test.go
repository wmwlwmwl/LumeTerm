package sshmanager

import (
	"testing"
	"time"
)

func TestOwnershipCandidatesCacheHitExpiryAndSessionInstance(t *testing.T) {
	session := &SessionData{}
	manager := &SSHManager{sessions: map[string]*SessionData{"s1": session}}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	candidates := OwnershipCandidates{
		Users:  []OwnershipCandidateEntry{{ID: "0", Name: "root"}, {ID: "1000", Name: "alice"}},
		Groups: []OwnershipCandidateEntry{{ID: "0", Name: "root"}},
	}
	manager.setCachedOwnershipCandidates("s1", session, candidates, now)

	got, ok := manager.getCachedOwnershipCandidates("s1", session, now.Add(30*time.Second))
	if !ok {
		t.Fatal("expected cache hit within TTL")
	}
	if len(got.Users) != 2 || got.Users[1].Name != "alice" || len(got.Groups) != 1 {
		t.Fatalf("unexpected cached candidates: %+v", got)
	}
	// 返回副本，调用方修改不应污染缓存
	got.Users[0].Name = "mutated"
	again, ok := manager.getCachedOwnershipCandidates("s1", session, now.Add(31*time.Second))
	if !ok || again.Users[0].Name != "root" {
		t.Fatalf("cache was mutated through returned slice: %+v", again)
	}
	if _, ok := manager.getCachedOwnershipCandidates("s1", session, now.Add(ownershipCandidatesCacheTTL)); ok {
		t.Fatal("expected cache expiry at TTL boundary")
	}
	if _, ok := manager.getCachedOwnershipCandidates("other-session", session, now); ok {
		t.Fatal("cache should be scoped per session")
	}
	// 同 ID 重连后会话实例变化，旧缓存必须失效
	reconnected := &SessionData{}
	manager.sessions["s1"] = reconnected
	if _, ok := manager.getCachedOwnershipCandidates("s1", manager.currentSessionInstance("s1"), now); ok {
		t.Fatal("cache must not be reused after session instance was replaced")
	}
	// 已断开会话（无实例）不得命中缓存
	delete(manager.sessions, "s1")
	if _, ok := manager.getCachedOwnershipCandidates("s1", manager.currentSessionInstance("s1"), now); ok {
		t.Fatal("cache must not hit for disconnected session")
	}
}

func TestOwnershipCandidatesCacheEvictsWhenFull(t *testing.T) {
	session := &SessionData{}
	manager := &SSHManager{}
	now := time.Now()
	for i := 0; i < ownershipCandidatesCacheMaxSize; i++ {
		manager.setCachedOwnershipCandidates(string(rune('a'+i%26))+string(rune('0'+i/26)), session, OwnershipCandidates{}, now)
	}
	manager.setCachedOwnershipCandidates("overflow", session, OwnershipCandidates{}, now)
	manager.ownershipCacheMu.Lock()
	size := len(manager.ownershipCache)
	manager.ownershipCacheMu.Unlock()
	if size != 1 {
		t.Fatalf("expected cache reset on overflow, size = %d", size)
	}
	if _, ok := manager.getCachedOwnershipCandidates("overflow", session, now); !ok {
		t.Fatal("new entry should be present after reset")
	}
}

func TestParseOwnershipCandidatesOutput(t *testing.T) {
	out := "__LUMETERM_USERS__\nroot:x:0:0:root:/root:/bin/sh\nalice:x:1000:1000::/home/alice:/bin/sh\n__LUMETERM_USERS_OK__\n__LUMETERM_GROUPS__\nroot:x:0:\nstaff:x:50:\n__LUMETERM_GROUPS_OK__\n"
	result, ok := parseOwnershipCandidatesOutput(out)
	if !ok {
		t.Fatal("expected both sections to be marked ok")
	}
	if len(result.Users) != 2 || result.Users[1].ID != "1000" || len(result.Groups) != 2 || result.Groups[1].Name != "staff" {
		t.Fatalf("unexpected parsed candidates: %+v", result)
	}

	partial := "__LUMETERM_USERS__\nroot:x:0:0:root:/root:/bin/sh\n__LUMETERM_USERS_OK__\n__LUMETERM_GROUPS__\n__LUMETERM_GROUPS_FAIL__\n"
	result, ok = parseOwnershipCandidatesOutput(partial)
	if ok {
		t.Fatal("failed section must not be reported as cacheable")
	}
	if len(result.Users) != 1 {
		t.Fatalf("partial users should still be returned for display, got %+v", result.Users)
	}

	legacy := "__LUMETERM_USERS__\nroot:x:0:0:root:/root:/bin/sh\n__LUMETERM_GROUPS__\nroot:x:0:\n"
	if _, ok := parseOwnershipCandidatesOutput(legacy); ok {
		t.Fatal("missing status markers must not be treated as success")
	}
}
