package store

import (
	"path/filepath"
	"testing"
	"writing-workbench/internal/memory"
	"writing-workbench/internal/preferences"
	"writing-workbench/internal/writing"
)

func TestAccountPreferencesRestartAndIndependentData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.db")
	db, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	if p, err := db.Preferences("alice"); err != nil || p != preferences.Default() {
		t.Fatal(p, err)
	}
	wanted := preferences.Settings{FontSize: 20, SendKey: "enter", ContextEnabled: false, RecentTurns: 3}
	if err := db.SavePreferences("alice", wanted); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.Preferences("bob"); p != preferences.Default() {
		t.Fatal("other owner's settings leaked", p)
	}
	for _, bad := range []preferences.Settings{{FontSize: 21, SendKey: "enter", RecentTurns: 3}, {FontSize: 18, SendKey: "x", RecentTurns: 3}, {FontSize: 18, SendKey: "enter", RecentTurns: 13}} {
		if err := db.SavePreferences("alice", bad); err == nil {
			t.Fatal("invalid preference saved", bad)
		}
	}
	if err := db.SetMemoryEnabled("alice", false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ApplyMemory("alice", memory.Change{Action: "upsert", Input: memory.Input{Kind: "preference", Scope: "writing", Key: "语气", Value: "简洁"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Save(RunSnapshot{Runs: map[string]writing.Run{}, NextID: 1, Conversations: map[string]writing.Conversation{}, NextConversationID: 1}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := db.Preferences("alice"); err != nil || p != wanted {
		t.Fatal("preferences lost after snapshot/restart", p, err)
	}
	if err := db.SavePreferences("alice", preferences.Default()); err != nil {
		t.Fatal(err)
	}
	if enabled, _ := db.MemoryEnabled("alice"); enabled {
		t.Fatal("resetting app preferences changed long-term switch")
	}
	if entries, _ := db.ListMemories("alice"); len(entries) != 1 {
		t.Fatal("resetting app preferences deleted memory")
	}
}
