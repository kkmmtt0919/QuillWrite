package store

import (
	"errors"
	"path/filepath"
	"testing"

	"writing-workbench/internal/memory"
	"writing-workbench/internal/writing"
)

func TestUserMemoryPersistenceIsolationAndAtomicDeletion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	db, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	snapshot := RunSnapshot{Runs: map[string]writing.Run{}, NextID: 1, NextConversationID: 2, Conversations: map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", Messages: []writing.Message{{ID: "m1", Role: "user", Content: "记住我喜欢简洁"}}}}}
	if err := db.Save(snapshot); err != nil {
		t.Fatal(err)
	}
	change := memory.Change{Action: "upsert", Input: memory.Input{Kind: "preference", Scope: "writing", Key: "语气", Value: "简洁"}, SourceConversationID: "c1", SourceMessageID: "m1"}
	first, err := db.ApplyMemory("alice", change)
	if err != nil {
		t.Fatal(err)
	}
	change.Input.Value = "口语化"
	updated, err := db.ApplyMemory("alice", change)
	if err != nil || first.ID != updated.ID || first.CreatedAt != updated.CreatedAt {
		t.Fatal("update duplicated record", updated, err)
	}
	if got, _ := db.ListMemories("bob"); len(got) != 0 {
		t.Fatal("owner leakage")
	}
	change.ID = first.ID
	if _, err := db.ApplyMemory("bob", change); !errors.Is(err, memory.ErrNotFound) {
		t.Fatal("foreign edit", err)
	}
	if _, err := db.ApplyMemory("bob", memory.Change{Action: "forget", IDs: []string{first.ID}}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatal("foreign delete", err)
	}
	if err := db.SetMemoryEnabled("alice", false); err != nil {
		t.Fatal(err)
	}
	if enabled, _ := db.MemoryEnabled("bob"); !enabled {
		t.Fatal("cross-owner settings")
	}
	db.Close()
	db, err = OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.ListMemories("alice")
	if err != nil || len(got) != 1 || got[0].Value != "口语化" || !got[0].SourceAvailable {
		t.Fatal("restart/provenance lost", got, err)
	}
	if enabled, err := db.MemoryEnabled("alice"); err != nil || enabled {
		t.Fatal("off flag lost", err)
	}
	// Failing the chat snapshot rolls back both an upsert and a source cleanup.
	broken := snapshot
	c := snapshot.Conversations["c1"]
	c.Messages = append(c.Messages, writing.Message{ID: "m1"})
	broken.Conversations = map[string]writing.Conversation{"c1": c}
	change.ID = ""
	change.Input.Value = "不应保存"
	for _, mutation := range []memory.Change{change, {Action: "forget_source", SourceConversationID: "c1"}} {
		if err := db.SaveWithMemory(broken, "alice", mutation); err == nil {
			t.Fatal("bad snapshot accepted")
		}
		got, _ = db.ListMemories("alice")
		if len(got) != 1 || got[0].Value != "口语化" {
			t.Fatal("memory partially committed", got)
		}
	}
	if _, err := db.ApplyMemory("alice", memory.Change{Action: "forget", IDs: []string{first.ID, "missing"}}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatal(err)
	}
	if got, _ = db.ListMemories("alice"); len(got) != 1 {
		t.Fatal("partial multi-delete committed")
	}
	// Default conversation deletion keeps explicit memory, with an unavailable source.
	snapshot.Conversations = map[string]writing.Conversation{}
	if err := db.Save(snapshot); err != nil {
		t.Fatal(err)
	}
	got, _ = db.ListMemories("alice")
	if len(got) != 1 || got[0].SourceAvailable {
		t.Fatal("default delete lost memory", got)
	}
	if err := db.SaveWithMemory(snapshot, "alice", memory.Change{Action: "forget_source", SourceConversationID: "c1"}); err != nil {
		t.Fatal(err)
	}
	got, _ = db.ListMemories("alice")
	if len(got) != 0 {
		t.Fatal("optional source cleanup failed")
	}
	// Explicit settings edit detaches the record from its former conversation.
	change.SourceConversationID = "c1"
	entry, err := db.ApplyMemory("alice", change)
	if err != nil {
		t.Fatal(err)
	}
	change.ID = entry.ID
	change.SourceConversationID = ""
	change.SourceMessageID = ""
	change.Input.Value = "手动整理"
	if _, err = db.ApplyMemory("alice", change); err != nil {
		t.Fatal(err)
	}
	if err = db.SaveWithMemory(snapshot, "alice", memory.Change{Action: "forget_source", SourceConversationID: "c1"}); err != nil {
		t.Fatal(err)
	}
	got, _ = db.ListMemories("alice")
	if len(got) != 1 || got[0].Value != "手动整理" || got[0].SourceConversationID != "" {
		t.Fatal("edited memory should survive old source deletion", got)
	}
}
