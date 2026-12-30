package ai

import "testing"

func TestListAIConversationsCacheInvalidatesOnSaveAndDelete(t *testing.T) {
	bridge := &configBridge{configDir: t.TempDir()}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		t.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	save := func(id string, updatedAt int64) {
		t.Helper()
		snapshot := AIConversationSnapshot{
			ID:        id,
			Title:     id,
			CreatedAt: 1,
			UpdatedAt: updatedAt,
			Messages:  []AIConversationMessage{{ID: "m1", Kind: "user", Text: "hello"}},
		}
		if _, err := bridge.SaveAIConversation(snapshot); err != nil {
			t.Fatalf("保存会话失败: %v", err)
		}
	}
	save("conv-1", 10)
	first := bridge.ListAIConversations()
	if len(first) != 1 || first[0].ID != "conv-1" {
		t.Fatalf("首次列表不符: %+v", first)
	}
	cached := bridge.ListAIConversations()
	if len(cached) != 1 || cached[0].ID != "conv-1" {
		t.Fatalf("缓存列表不符: %+v", cached)
	}
	cached[0].Title = "mutated"
	if again := bridge.ListAIConversations(); again[0].Title != "conv-1" {
		t.Fatalf("返回列表应隔离调用方修改: %+v", again)
	}

	save("conv-2", 20)
	afterSave := bridge.ListAIConversations()
	if len(afterSave) != 2 || afterSave[0].ID != "conv-2" {
		t.Fatalf("保存后缓存未失效: %+v", afterSave)
	}
	if err := bridge.DeleteAIConversation("conv-2"); err != nil {
		t.Fatalf("删除会话失败: %v", err)
	}
	afterDelete := bridge.ListAIConversations()
	if len(afterDelete) != 1 || afterDelete[0].ID != "conv-1" {
		t.Fatalf("删除后缓存未失效: %+v", afterDelete)
	}
}
