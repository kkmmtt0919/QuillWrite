package store

import (
	"os"
	"testing"
	"writing-workbench/internal/writing"
)

func TestLegacyOwnerMigration(t *testing.T) {
	s := RunSnapshot{Runs: map[string]writing.Run{
		"1": {ID: "1", Intent: "synthesize", Topic: "历史要求", Result: "历史正文[1.1]", Materials: []writing.Material{{Name: "a.txt", Text: "历史原文"}}},
		"2": {ID: "2", OwnerID: "other", ConversationID: "owned", Intent: "chat"},
		"3": {ID: "3", ConversationID: "owned", Intent: "chat"},
		"4": {ID: "4", OwnerID: "other", Intent: "chat"},
	}, NextID: 5, Conversations: map[string]writing.Conversation{"owned": {ID: "owned", OwnerID: "other"}}, NextConversationID: 1}
	PrepareConversations(&s)
	if !AssignLegacyOwner(&s, "admin-id") {
		t.Fatal("nothing migrated")
	}
	if s.Runs["1"].OwnerID != "admin-id" || s.Conversations[s.Runs["1"].ConversationID].OwnerID != "admin-id" {
		t.Fatal("history not assigned")
	}
	if s.Runs["1"].Result != "历史正文[1.1]" || s.Runs["1"].Materials[0].Text != "历史原文" {
		t.Fatal("migration changed content")
	}
	if s.Runs["2"].OwnerID != "other" || s.Runs["3"].OwnerID != "other" || s.Conversations["owned"].OwnerID != "other" {
		t.Fatal("existing user data reassigned")
	}
	if s.Conversations[s.Runs["4"].ConversationID].OwnerID != "other" {
		t.Fatal("owned standalone task migrated to wrong conversation owner")
	}
	if AssignLegacyOwner(&s, "admin-id") {
		t.Fatal("migration not idempotent")
	}
}

func TestLegacyBackupKeepsOriginalBytes(t *testing.T) {
	t.Chdir(t.TempDir())
	const original = "{\"runs\":{},\"next_id\":1}\n"
	if err := os.WriteFile("runs.json", []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := BackupLegacySnapshot(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("runs.json", []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := BackupLegacySnapshot(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("runs.pre-auth.json")
	if err != nil || string(data) != original {
		t.Fatal("backup overwritten", err)
	}
}
