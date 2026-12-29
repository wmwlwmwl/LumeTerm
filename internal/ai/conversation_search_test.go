package ai

import (
	"testing"
)

// 增量索引必须覆盖三种变化：新增、内容修改、删除（含"不再可索引"）。
func TestReplaceAIConversationSearchRowsLockedIncremental(t *testing.T) {
	bridge := &configBridge{configDir: t.TempDir()}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		t.Fatalf("打开搜索库失败: %v", err)
	}
	// Windows 上打开的连接会锁住 db 文件，不关闭会让 TempDir 清理失败
	defer db.Close()

	applySnapshot := func(snapshot AIConversationSnapshot) {
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("开启事务失败: %v", err)
		}
		if err := bridge.ensureAIConversationSearchSchemaLocked(tx); err != nil {
			t.Fatalf("建表失败: %v", err)
		}
		if err := bridge.replaceAIConversationSearchRowsLocked(tx, snapshot); err != nil {
			t.Fatalf("写入索引失败: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("提交失败: %v", err)
		}
	}
	readBodies := func() map[string]string {
		rows, err := db.Query(`SELECT message_id, body FROM ai_conversation_message_index WHERE conversation_id = ?`, "conv-1")
		if err != nil {
			t.Fatalf("读取索引失败: %v", err)
		}
		defer rows.Close()
		result := map[string]string{}
		for rows.Next() {
			var messageID, body string
			if err := rows.Scan(&messageID, &body); err != nil {
				t.Fatalf("扫描索引失败: %v", err)
			}
			result[messageID] = body
		}
		return result
	}
	countFTS := func() int {
		var total int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ai_conversation_message_fts WHERE conversation_id = ?`, "conv-1").Scan(&total); err != nil {
			t.Fatalf("统计 FTS 失败: %v", err)
		}
		return total
	}
	readTitles := func() map[string]string {
		rows, err := db.Query(`SELECT message_id, conversation_title FROM ai_conversation_message_index WHERE conversation_id = ?`, "conv-1")
		if err != nil {
			t.Fatalf("读取索引标题失败: %v", err)
		}
		defer rows.Close()
		result := map[string]string{}
		for rows.Next() {
			var messageID, title string
			if err := rows.Scan(&messageID, &title); err != nil {
				t.Fatalf("扫描索引标题失败: %v", err)
			}
			result[messageID] = title
		}
		return result
	}
	readTimestamps := func() map[string]int64 {
		rows, err := db.Query(`SELECT message_id, updated_at FROM ai_conversation_message_index WHERE conversation_id = ?`, "conv-1")
		if err != nil {
			t.Fatalf("读取索引时间戳失败: %v", err)
		}
		defer rows.Close()
		result := map[string]int64{}
		for rows.Next() {
			var messageID string
			var updatedAt int64
			if err := rows.Scan(&messageID, &updatedAt); err != nil {
				t.Fatalf("扫描索引时间戳失败: %v", err)
			}
			result[messageID] = updatedAt
		}
		return result
	}

	first := AIConversationSnapshot{
		ID:    "conv-1",
		Title: "会话一",
		Messages: []AIConversationMessage{
			{ID: "m1", Kind: "user", Text: "第一条提问"},
			{ID: "m2", Kind: "assistant", Text: "第一条回答"},
			// kind 不在可索引范围内，应被忽略
			{ID: "m3", Kind: "tool", Text: "工具输出"},
		},
	}
	applySnapshot(first)
	bodies := readBodies()
	if len(bodies) != 2 || bodies["m1"] != "第一条提问" || bodies["m2"] != "第一条回答" {
		t.Fatalf("首次索引结果不符: %+v", bodies)
	}
	if got := countFTS(); got != 2 {
		t.Fatalf("首次 FTS 行数 = %d, 期望 2", got)
	}

	second := AIConversationSnapshot{
		ID:    "conv-1",
		Title: "会话一",
		Messages: []AIConversationMessage{
			{ID: "m1", Kind: "user", Text: "第一条提问（已编辑）"},
			{ID: "m2", Kind: "assistant", Text: "第一条回答"},
			{ID: "m4", Kind: "assistant", Text: "第二条回答"},
		},
	}
	applySnapshot(second)
	bodies = readBodies()
	if len(bodies) != 3 {
		t.Fatalf("增量后索引条数 = %d, 期望 3", len(bodies))
	}
	if bodies["m1"] != "第一条提问（已编辑）" {
		t.Fatalf("编辑后的消息未同步到索引: %q", bodies["m1"])
	}
	if bodies["m2"] != "第一条回答" || bodies["m4"] != "第二条回答" {
		t.Fatalf("未变化/新增消息索引错误: %+v", bodies)
	}
	if got := countFTS(); got != 3 {
		t.Fatalf("增量后 FTS 行数 = %d, 期望 3（编辑的行不能被重复插入）", got)
	}

	// 删除 m1/m4，只留 m2
	third := AIConversationSnapshot{
		ID:    "conv-1",
		Title: "会话一",
		Messages: []AIConversationMessage{
			{ID: "m2", Kind: "assistant", Text: "第一条回答"},
		},
	}
	applySnapshot(third)
	bodies = readBodies()
	if len(bodies) != 1 || bodies["m2"] != "第一条回答" {
		t.Fatalf("删除后索引错误: %+v", bodies)
	}
	if got := countFTS(); got != 1 {
		t.Fatalf("删除后 FTS 行数 = %d, 期望 1", got)
	}

	// 改名：索引里的 conversation_title 必须同步（title 参与变化判断）
	renamed := AIConversationSnapshot{
		ID:        "conv-1",
		Title:     "改名后的会话",
		UpdatedAt: 1000,
		Messages:  third.Messages,
	}
	applySnapshot(renamed)
	titles := readTitles()
	if len(titles) != 1 || titles["m2"] != "改名后的会话" {
		t.Fatalf("改名后索引标题未同步: %+v", titles)
	}
	// 时间戳变化：所有行的 updated_at 统一刷新为快照时间（保持会话级排序语义）
	timestamps := readTimestamps()
	if len(timestamps) != 1 || timestamps["m2"] != 1000 {
		t.Fatalf("时间戳未统一刷新: %+v", timestamps)
	}
}

func TestReplaceAIConversationSearchRowsLockedRequiresConversationID(t *testing.T) {
	bridge := &configBridge{configDir: t.TempDir()}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		t.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	defer tx.Rollback()
	if err := bridge.ensureAIConversationSearchSchemaLocked(tx); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	if err := bridge.replaceAIConversationSearchRowsLocked(tx, AIConversationSnapshot{}); err == nil {
		t.Fatal("缺少对话 ID 时应报错")
	}
}

func TestReplaceAIConversationSearchRowsLockedUnchangedContentFastPath(t *testing.T) {
	bridge := &configBridge{configDir: t.TempDir()}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		t.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	apply := func(snapshot AIConversationSnapshot) {
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("开启事务失败: %v", err)
		}
		if err := bridge.ensureAIConversationSearchSchemaLocked(tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("建表失败: %v", err)
		}
		if err := bridge.replaceAIConversationSearchRowsLocked(tx, snapshot); err != nil {
			_ = tx.Rollback()
			t.Fatalf("写入索引失败: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("提交失败: %v", err)
		}
	}
	base := AIConversationSnapshot{
		ID:        "conv-fast",
		Title:     "标题",
		UpdatedAt: 10,
		Messages: []AIConversationMessage{
			{ID: "m1", Kind: "user", Text: "问题一"},
			{ID: "m2", Kind: "assistant", Text: "回答一"},
		},
	}
	apply(base)

	// 仅 UpdatedAt 变化：走快速路径，只更新会话级状态，搜索结果返回新时间戳且不产生重复 FTS 行
	base.UpdatedAt = 20
	apply(base)
	var updatedAt int64
	if err := db.QueryRow(`SELECT updated_at FROM ai_conversation_search_state WHERE conversation_id = ?`, "conv-fast").Scan(&updatedAt); err != nil {
		t.Fatalf("读取时间戳失败: %v", err)
	}
	if updatedAt != 20 {
		t.Fatalf("时间戳未刷新: %d", updatedAt)
	}
	results, err := bridge.appendAIConversationSearchResultsFromLike(db, nil, map[string]struct{}{}, "回答", "conv-fast", 10)
	if err != nil {
		t.Fatalf("查询搜索结果失败: %v", err)
	}
	if len(results) != 1 || results[0].UpdatedAt != 20 {
		t.Fatalf("搜索结果时间戳 = %+v, 期望 20", results)
	}
	var ftsCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ai_conversation_message_fts WHERE conversation_id = ?`, "conv-fast").Scan(&ftsCount); err != nil {
		t.Fatalf("统计 FTS 失败: %v", err)
	}
	if ftsCount != 2 {
		t.Fatalf("FTS 行数 = %d, 期望 2", ftsCount)
	}

	// 内容变化：仍能正常更新索引与 FTS
	base.UpdatedAt = 30
	base.Messages[1].Text = "回答一（已修改）"
	apply(base)
	var body string
	if err := db.QueryRow(`SELECT body FROM ai_conversation_message_index WHERE message_id = ?`, "m2").Scan(&body); err != nil {
		t.Fatalf("读取正文失败: %v", err)
	}
	if body != "回答一（已修改）" {
		t.Fatalf("索引正文未更新: %q", body)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM ai_conversation_message_fts WHERE conversation_id = ?`, "conv-fast").Scan(&ftsCount); err != nil {
		t.Fatalf("统计 FTS 失败: %v", err)
	}
	if ftsCount != 2 {
		t.Fatalf("修改后 FTS 行数 = %d, 期望 2", ftsCount)
	}
}

func TestEnsureAIConversationMessageIndexBodyHashColumnMigration(t *testing.T) {
	bridge := &configBridge{configDir: t.TempDir()}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		t.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE ai_conversation_message_index (
		message_id TEXT PRIMARY KEY,
		conversation_id TEXT NOT NULL,
		conversation_title TEXT NOT NULL,
		role TEXT NOT NULL,
		body TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatalf("创建旧表失败: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE ai_conversation_search_state (
		conversation_id TEXT PRIMARY KEY,
		updated_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatalf("创建旧状态表失败: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO ai_conversation_message_index (message_id, conversation_id, conversation_title, role, body, updated_at) VALUES ('m1', 'conv-old', '旧会话', 'user', '旧问题', 1)`); err != nil {
		t.Fatalf("写入旧索引失败: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	if err := bridge.ensureAIConversationSearchSchemaLocked(tx); err != nil {
		_ = tx.Rollback()
		t.Fatalf("迁移 schema 失败: %v", err)
	}
	if err := bridge.replaceAIConversationSearchRowsLocked(tx, AIConversationSnapshot{
		ID:        "conv-old",
		Title:     "旧会话",
		UpdatedAt: 2,
		Messages:  []AIConversationMessage{{ID: "m1", Kind: "user", Text: "旧问题"}},
	}); err != nil {
		_ = tx.Rollback()
		t.Fatalf("同步索引失败: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交失败: %v", err)
	}
	var bodyHash string
	if err := db.QueryRow(`SELECT body_hash FROM ai_conversation_message_index WHERE message_id = 'm1'`).Scan(&bodyHash); err != nil {
		t.Fatalf("读取 body_hash 失败: %v", err)
	}
	if bodyHash == "" {
		t.Fatal("旧库迁移后 body_hash 应被补齐")
	}
	var ftsCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ai_conversation_message_fts WHERE conversation_id = 'conv-old'`).Scan(&ftsCount); err != nil {
		t.Fatalf("统计 FTS 失败: %v", err)
	}
	if ftsCount != 1 {
		t.Fatalf("迁移后 FTS 行数 = %d, 期望 1", ftsCount)
	}
}

func TestSearchAIConversationMessagesUsesConversationUpdatedAt(t *testing.T) {
	bridge := &configBridge{configDir: t.TempDir()}
	db, err := bridge.getAIConversationSearchDB()
	if err != nil {
		t.Fatalf("打开搜索库失败: %v", err)
	}
	defer db.Close()
	snapshot := AIConversationSnapshot{
		ID:        "conv-search",
		Title:     "搜索会话",
		CreatedAt: 1,
		UpdatedAt: 10,
		Messages: []AIConversationMessage{
			{ID: "m1", Kind: "user", Text: "hello searchable"},
			{ID: "m2", Kind: "assistant", Text: "中文搜索内容"},
		},
	}
	if _, err := bridge.SaveAIConversation(snapshot); err != nil {
		t.Fatalf("保存会话失败: %v", err)
	}
	snapshot.UpdatedAt = 20
	if _, err := bridge.SaveAIConversation(snapshot); err != nil {
		t.Fatalf("更新会话失败: %v", err)
	}
	ftsResults, err := bridge.SearchAIConversationMessages("hello", "", 10)
	if err != nil {
		t.Fatalf("FTS 搜索失败: %v", err)
	}
	if len(ftsResults) != 1 || ftsResults[0].UpdatedAt != 20 || ftsResults[0].MessageID != "m1" {
		t.Fatalf("FTS 搜索结果不符: %+v", ftsResults)
	}
	likeResults, err := bridge.SearchAIConversationMessages("中文", "", 10)
	if err != nil {
		t.Fatalf("LIKE 搜索失败: %v", err)
	}
	if len(likeResults) != 1 || likeResults[0].UpdatedAt != 20 || likeResults[0].MessageID != "m2" {
		t.Fatalf("LIKE 搜索结果不符: %+v", likeResults)
	}
}
