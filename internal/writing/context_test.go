package writing

import (
	"strings"
	"testing"
	"writing-workbench/internal/model"
)

func TestContextKeepsWholeTurnsAndCurrentDocument(t *testing.T) {
	c := Conversation{ID: "c1", OwnerID: "alice", Memory: &MemorySettings{Enabled: true, RecentTurns: 2}}
	runs := map[string]Run{"r1": {ID: "r1", ConversationID: "c1", OwnerID: "alice", Intent: "create", Status: "completed", OriginalRequest: "500字", EffectiveRequest: "300字，轻松", Outline: "当前提纲", Result: strings.Repeat("完整正文", 900)}}
	c.ActiveRunID = "r1"
	for i := 0; i < 4; i++ {
		c.Messages = append(c.Messages, Message{Role: "user", Content: "旧问题"}, Message{Role: "assistant", Kind: "reply", Content: "旧回答"})
	}
	c.Messages = append(c.Messages, Message{Role: "user", Content: "没有成功的请求"}, Message{Role: "assistant", Kind: "error", Content: "错误"}, Message{Role: "user", Content: "还在执行"}, Message{Role: "assistant", Kind: "pending"})
	ctx := ContextFor(c, runs, true)
	if len(ctx.History) != 4 || ctx.Draft != runs["r1"].Result || ctx.EffectiveRequest != "300字，轻松" {
		t.Fatalf("unexpected context: history=%d draft=%d", len(ctx.History), len(ctx.Draft))
	}
	for _, m := range ctx.History {
		if strings.Contains(m.Content, "请求") || strings.Contains(m.Content, "执行") {
			t.Fatal("incomplete turn leaked")
		}
	}
	c.Memory = &MemorySettings{Enabled: false, RecentTurns: 2}
	ctx = ContextFor(c, runs, true)
	if len(ctx.History) > 0 || ctx.Draft != "" {
		t.Fatal("disabled memory injected context")
	}
	c.OwnerID = "bob"
	c.Memory = nil
	if _, ok := ActiveRun(c, runs); ok {
		t.Fatal("foreign document selected")
	}
}

func TestHistoryBudgetDropsWholeOldTurns(t *testing.T) {
	c := Conversation{ID: "c", Messages: []Message{{Role: "user", Content: strings.Repeat("旧", model.HistoryTokenBudget)}, {Role: "assistant", Kind: "reply", Content: "旧回复"}, {Role: "user", Content: "最新问题"}, {Role: "assistant", Kind: "reply", Content: "最新回复"}}}
	ctx := ContextFor(c, nil, false)
	if len(ctx.History) != 2 || ctx.History[0].Content != "最新问题" {
		t.Fatal("budget split a turn or dropped newest", ctx.History)
	}
}
