package store

import (
	"encoding/json"
	"testing"

	"writing-workbench/internal/writing"
)

func TestRestartRestoresOutlineWithoutPromotingPartial(t *testing.T) {
	for _, previousKind := range []string{"outline", "error"} {
		t.Run(previousKind, func(t *testing.T) {
			run := writing.Run{ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "running", Outline: "提纲", OutlineVersion: 2, ReplyMessageID: "c1-m3"}
			c := writing.Conversation{ID: "c1", OwnerID: "alice", ActiveRunID: "1", Messages: []writing.Message{
				{ID: "c1-m1", Role: "assistant", Kind: previousKind, RunID: "1", Content: "提纲", OutlineVersion: 2},
				{ID: "c1-m2", Role: "user", Kind: "action", RunID: "1"},
				{ID: "c1-m3", Role: "assistant", Kind: "pending", RunID: "1"},
			}}
			s := RunSnapshot{Runs: map[string]writing.Run{"1": run}, Conversations: map[string]writing.Conversation{"c1": c}, NextConversationID: 2}
			if !PrepareConversations(&s) {
				t.Fatal("interruption not recovered")
			}
			want := "awaiting_outline_approval"
			if previousKind == "error" {
				want = "failed"
			}
			if s.Runs["1"].Status != want || s.Runs["1"].ReplyMessageID != "c1-m1" || s.Runs["1"].OutlineVersion != 2 || s.Conversations["c1"].Messages[2].Kind != "error" {
				t.Fatalf("bad recovery: %+v %+v", s.Runs["1"], s.Conversations["c1"])
			}
			if PrepareConversations(&s) {
				t.Fatal("recovery not idempotent")
			}
		})
	}
}

func TestPrepareConversations(t *testing.T) {
	snapshot := RunSnapshot{Runs: map[string]writing.Run{"5": {ID: "5", Intent: "rewrite", Topic: "旧的写作要求", Source: "原文", Status: "completed", Result: "旧稿件"}}, NextID: 6}
	if !PrepareConversations(&snapshot) {
		t.Fatal("legacy snapshot not upgraded")
	}
	run := snapshot.Runs["5"]
	if run.ID != "5" || run.Source != "原文" || run.ConversationID == "" || len(snapshot.Conversations) != 1 {
		t.Fatalf("run=%+v", run)
	}
	conversation := snapshot.Conversations[run.ConversationID]
	if len(conversation.Messages) != 2 || conversation.Messages[0].Content != run.Topic || conversation.Messages[1].Content != run.Result {
		t.Fatalf("messages=%+v", conversation.Messages)
	}
	if PrepareConversations(&snapshot) {
		t.Fatal("migration not idempotent")
	}
	conversation.Messages = append(conversation.Messages, writing.Message{ID: "pending", Kind: "pending", Role: "assistant", Content: "处理中"})
	snapshot.Conversations[conversation.ID] = conversation
	if !PrepareConversations(&snapshot) || snapshot.Conversations[conversation.ID].Messages[2].Kind != "error" {
		t.Fatal("pending message not recovered")
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var restored RunSnapshot
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if len(restored.Conversations[run.ConversationID].Messages) != 3 || restored.Runs["5"].Result != "旧稿件" {
		t.Fatal("snapshot lost conversation/task content")
	}
}
