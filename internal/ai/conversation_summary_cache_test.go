package ai

import "testing"

func TestSummaryCacheInvalidatesOnSaveAndDelete(t *testing.T) {
	bridge := &configBridge{configDir: t.TempDir()}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		t.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()

	saved, err := bridge.SaveAIConversation(AIConversationSnapshot{
		ID:        "conv-cache",
		Title:     "conv-A",
		CreatedAt: 1,
		UpdatedAt: 10,
		Messages:  []AIConversationMessage{{ID: "m1", Kind: "user", Text: "hello"}},
	})
	if err != nil {
		t.Fatalf("保存会话失败: %v", err)
	}
	if _, err := bridge.GetAIConversation(saved.ID); err != nil {
		t.Fatalf("读取会话失败: %v", err)
	}

	updated := saved
	updated.Title = "conv-B"
	if _, err := bridge.SaveAIConversation(updated); err != nil {
		t.Fatalf("再次保存会话失败: %v", err)
	}
	got, err := bridge.GetAIConversation(saved.ID)
	if err != nil {
		t.Fatalf("读取更新后的会话失败: %v", err)
	}
	if got.Title != "conv-B" {
		t.Fatalf("摘要缓存未随保存失效: got %q", got.Title)
	}

	if err := bridge.DeleteAIConversation(saved.ID); err != nil {
		t.Fatalf("删除会话失败: %v", err)
	}
	path := bridge.aiConversationMetadataPath(saved.ID)
	bridge.summaryCacheMu.Lock()
	_, cached := bridge.summaryCache[path]
	bridge.summaryCacheMu.Unlock()
	if cached {
		t.Fatalf("删除会话后摘要缓存仍保留: %s", path)
	}
}
