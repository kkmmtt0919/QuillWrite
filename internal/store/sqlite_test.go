package store

import (
	"os"
	"path/filepath"
	"testing"
	"writing-workbench/internal/writing"
)

func TestSQLiteRestartAndAtomicRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workbench.db")
	db, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Load(); !os.IsNotExist(err) {
		t.Fatal("new db must be uninitialized", err)
	}
	s := RunSnapshot{NextID: 3, NextConversationID: 2, Runs: map[string]writing.Run{"2": {ID: "2", OwnerID: "alice", ConversationID: "c1", TaskID: "1", ParentRunID: "1", OriginalRequest: "500字", EffectiveRequest: "300字", Result: "完整稿件", DocumentVersion: 2}}, Conversations: map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "2", Memory: &writing.MemorySettings{Enabled: true, RecentTurns: 4}, Messages: []writing.Message{{ID: "m1", Role: "user", Content: "改为300字"}, {ID: "m2", Role: "assistant", Kind: "reply", RunID: "2", Content: "完整稿件"}}}}}
	if err := db.Save(s); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	loaded, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Runs["2"].EffectiveRequest != "300字" || loaded.Conversations["c1"].Memory.RecentTurns != 4 || len(loaded.Conversations["c1"].Messages) != 2 || loaded.Conversations["c1"].ActiveRunID != "2" {
		t.Fatal("restart lost state", loaded)
	}
	c := s.Conversations["c1"]
	c.Messages = append(c.Messages, writing.Message{ID: "m1"})
	s.Conversations["c1"] = c
	if err := db.Save(s); err == nil {
		t.Fatal("duplicate message must roll back")
	}
	loaded, err = db.Load()
	if err != nil || len(loaded.Conversations["c1"].Messages) != 2 || loaded.Runs["2"].Result != "完整稿件" {
		t.Fatal("transaction partially committed", err)
	}
	delete(loaded.Conversations, "c1")
	delete(loaded.Runs, "2")
	if err := db.Save(loaded); err != nil {
		t.Fatal(err)
	}
	loaded, err = db.Load()
	if err != nil || len(loaded.Runs) != 0 || len(loaded.Conversations) != 0 || loaded.NextID != 3 {
		t.Fatal("deleted data restored", err)
	}
}
