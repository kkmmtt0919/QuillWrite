package store

import (
	"encoding/json"
	"testing"

	"writing-workbench/internal/writing"
)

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
