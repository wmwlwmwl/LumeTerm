package ai

import (
	"fmt"
	"strings"
	"testing"
)

func buildAIConversationBenchSnapshot(messageCount int) AIConversationSnapshot {
	body := strings.Repeat("这是一段用于基准测试的对话内容，包含中文与 ASCII 混合文本。", 12)
	messages := make([]AIConversationMessage, 0, messageCount)
	apiMessages := make([]AIConversationAPIMessage, 0, messageCount)
	for i := 0; i < messageCount; i++ {
		id := fmt.Sprintf("m-%04d", i)
		kind := "assistant"
		role := "assistant"
		if i%2 == 0 {
			kind = "user"
			role = "user"
		}
		messages = append(messages, AIConversationMessage{
			ID:     id,
			TurnID: fmt.Sprintf("t-%04d", i/2),
			Kind:   kind,
			Text:   fmt.Sprintf("# 消息 %d\n\n%s", i, body),
		})
		apiMessages = append(apiMessages, AIConversationAPIMessage{
			Role:      role,
			Content:   fmt.Sprintf("# 消息 %d\n\n%s", i, body),
			MessageID: id,
		})
	}
	return AIConversationSnapshot{
		ID:          "conv-bench",
		Title:       "基准会话",
		CreatedAt:   1,
		UpdatedAt:   1,
		Status:      "idle",
		ToolProtocol: "xml",
		Messages:    messages,
		APIMessages: apiMessages,
	}
}

func BenchmarkSaveAIConversation500(b *testing.B) {
	bridge := &configBridge{configDir: b.TempDir()}
	snapshot := buildAIConversationBenchSnapshot(500)
	if _, err := bridge.SaveAIConversation(snapshot); err != nil {
		b.Fatalf("初始保存失败: %v", err)
	}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		b.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snapshot.UpdatedAt = int64(i + 2)
		if _, err := bridge.SaveAIConversation(snapshot); err != nil {
			b.Fatalf("保存失败: %v", err)
		}
	}
}

func BenchmarkSaveAIConversation500StreamingLastMessage(b *testing.B) {
	bridge := &configBridge{configDir: b.TempDir()}
	snapshot := buildAIConversationBenchSnapshot(500)
	if _, err := bridge.SaveAIConversation(snapshot); err != nil {
		b.Fatalf("初始保存失败: %v", err)
	}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		b.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snapshot.UpdatedAt = int64(i + 2)
		last := len(snapshot.Messages) - 1
		snapshot.Messages[last].Text = fmt.Sprintf("stream chunk %d", i)
		snapshot.APIMessages[last].Content = snapshot.Messages[last].Text
		if _, err := bridge.SaveAIConversation(snapshot); err != nil {
			b.Fatalf("保存失败: %v", err)
		}
	}
}

func BenchmarkReplaceAIConversationSearchRows500StreamingLastMessage(b *testing.B) {
	bridge := &configBridge{configDir: b.TempDir()}
	snapshot := buildAIConversationBenchSnapshot(500)
	if _, err := bridge.SaveAIConversation(snapshot); err != nil {
		b.Fatalf("初始保存失败: %v", err)
	}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		b.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snapshot.UpdatedAt = int64(i + 2)
		last := len(snapshot.Messages) - 1
		snapshot.Messages[last].Text = fmt.Sprintf("stream chunk %d", i)
		tx, err := db.Begin()
		if err != nil {
			b.Fatalf("事务开始失败: %v", err)
		}
		if err := bridge.replaceAIConversationSearchRowsLocked(tx, snapshot); err != nil {
			_ = tx.Rollback()
			b.Fatalf("替换索引失败: %v", err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatalf("事务提交失败: %v", err)
		}
	}
}

func BenchmarkListAIConversations100(b *testing.B) {
	bridge := &configBridge{configDir: b.TempDir()}
	for i := 0; i < 100; i++ {
		snapshot := buildAIConversationBenchSnapshot(20)
		snapshot.ID = fmt.Sprintf("conv-%03d", i)
		snapshot.Title = fmt.Sprintf("会话 %d", i)
		if _, err := bridge.SaveAIConversation(snapshot); err != nil {
			b.Fatalf("保存失败: %v", err)
		}
	}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		b.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := len(bridge.ListAIConversations()); got != 100 {
			b.Fatalf("会话数量 = %d, 期望 100", got)
		}
	}
}
