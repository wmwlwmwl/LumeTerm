package sshmanager

import (
	"testing"
	"time"
)

func TestOwnershipCandidatesCacheHitAndExpiry(t *testing.T) {
	manager := &SSHManager{}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	candidates := OwnershipCandidates{
		Users:  []OwnershipCandidateEntry{{ID: "0", Name: "root"}, {ID: "1000", Name: "alice"}},
		Groups: []OwnershipCandidateEntry{{ID: "0", Name: "root"}},
	}
	manager.setCachedOwnershipCandidates("s1", candidates, now)

	got, ok := manager.getCachedOwnershipCandidates("s1", now.Add(30*time.Second))
	if !ok {
		t.Fatal("expected cache hit within TTL")
	}
	if len(got.Users) != 2 || got.Users[1].Name != "alice" || len(got.Groups) != 1 {
		t.Fatalf("unexpected cached candidates: %+v", got)
	}
	// 返回副本，调用方修改不应污染缓存
	got.Users[0].Name = "mutated"
	again, ok := manager.getCachedOwnershipCandidates("s1", now.Add(31*time.Second))
	if !ok || again.Users[0].Name != "root" {
		t.Fatalf("cache was mutated through returned slice: %+v", again)
	}
	if _, ok := manager.getCachedOwnershipCandidates("s1", now.Add(ownershipCandidatesCacheTTL)); ok {
		t.Fatal("expected cache expiry at TTL boundary")
	}
	if _, ok := manager.getCachedOwnershipCandidates("other-session", now); ok {
		t.Fatal("cache should be scoped per session")
	}
}

func TestOwnershipCandidatesCacheEvictsWhenFull(t *testing.T) {
	manager := &SSHManager{}
	now := time.Now()
	for i := 0; i < ownershipCandidatesCacheMaxSize; i++ {
		manager.setCachedOwnershipCandidates(string(rune('a'+i%26))+string(rune('0'+i/26)), OwnershipCandidates{}, now)
	}
	manager.setCachedOwnershipCandidates("overflow", OwnershipCandidates{}, now)
	manager.ownershipCacheMu.Lock()
	size := len(manager.ownershipCache)
	manager.ownershipCacheMu.Unlock()
	if size != 1 {
		t.Fatalf("expected cache reset on overflow, size = %d", size)
	}
	if _, ok := manager.getCachedOwnershipCandidates("overflow", now); !ok {
		t.Fatal("new entry should be present after reset")
	}
}
