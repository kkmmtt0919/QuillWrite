package store

import (
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"writing-workbench/internal/memory"
	"writing-workbench/internal/writing"
)

func changeFixture() RunSnapshot {
	return RunSnapshot{NextID: 3, NextConversationID: 3,
		Conversations: map[string]writing.Conversation{
			"c1": {ID: "c1", OwnerID: "alice", Title: "旧标题", ActiveRunID: "1", Messages: []writing.Message{{ID: "c1-m1", Role: "user", Content: "记住"}, {ID: "c1-m2", Role: "assistant", Kind: "reply", RunID: "1", Content: "旧稿"}}},
			"c2": {ID: "c2", OwnerID: "bob", Title: "其他对话", Messages: []writing.Message{{ID: "c2-m1", Role: "user", Content: "私有"}}},
		},
		Runs: map[string]writing.Run{
			"1": {ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1", Status: "completed", Result: "旧稿"},
			"2": {ID: "2", TaskID: "2", OwnerID: "bob", ConversationID: "c2", Status: "cancelled", Result: "私有"},
		}}
}

func openChangeDB(t *testing.T) *SQLite {
	t.Helper()
	db, err := OpenSQLite(filepath.Join(t.TempDir(), "changes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Save(changeFixture()); err != nil {
		t.Fatal(err)
	}
	_, err = db.ApplyMemory("alice", memory.Change{Action: "upsert", Input: memory.Input{Kind: "preference", Scope: "general", Key: "语气", Value: "简洁"}, SourceConversationID: "c1", SourceMessageID: "c1-m1"})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func changedFixture() Changes {
	c := changeFixture().Conversations["c1"]
	c.Title, c.ActiveRunID = "新标题", "1"
	c.Messages[1].Content = "新稿"
	message := c.Messages[1]
	c.Messages = nil
	r := changeFixture().Runs["1"]
	r.Result = "新稿"
	return Changes{Reason: "test", NextID: 4, NextConversationID: 4,
		Conversations: []ConversationChange{{Conversation: c, Messages: []IndexedMessage{{Sequence: 1, Message: message}}}}, Runs: []writing.Run{r},
		MemoryOwner: "alice", Memory: &memory.Change{Action: "forget_source", SourceConversationID: "c1"}}
}

func TestChangesRollbackAtEveryStep(t *testing.T) {
	for name, trigger := range map[string]string{
		"memory": "BEFORE DELETE ON user_memories", "conversation": "BEFORE UPDATE ON conversations",
		"message": "BEFORE UPDATE ON messages", "run": "BEFORE UPDATE ON runs", "counters": "BEFORE UPDATE ON app_state",
	} {
		t.Run(name, func(t *testing.T) {
			db := openChangeDB(t)
			before, err := db.Load()
			if err != nil {
				t.Fatal(err)
			}
			mem, err := db.ListMemories("alice")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec("CREATE TRIGGER fail_step " + trigger + " BEGIN SELECT RAISE(ABORT,'injected'); END"); err != nil {
				t.Fatal(err)
			}
			if err := db.ApplyChanges(changedFixture()); err == nil {
				t.Fatal("expected injected failure")
			}
			after, err := db.Load()
			if err != nil {
				t.Fatal(err)
			}
			got, err := db.ListMemories("alice")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(mem, got) {
				t.Fatal("partial transaction", after, got)
			}
		})
	}
}

func TestChangesDeleteRollbackAndOwnership(t *testing.T) {
	for _, trigger := range []string{"BEFORE DELETE ON runs", "BEFORE DELETE ON conversations", "BEFORE UPDATE ON app_state"} {
		t.Run(trigger, func(t *testing.T) {
			db := openChangeDB(t)
			before, _ := db.Load()
			if _, err := db.db.Exec("CREATE TRIGGER fail_step " + trigger + " BEGIN SELECT RAISE(ABORT,'injected'); END"); err != nil {
				t.Fatal(err)
			}
			d := Changes{NextID: 3, NextConversationID: 3, DeleteRuns: []string{"1"}, DeleteConversations: []string{"c1"}, MemoryOwner: "alice", Memory: &memory.Change{Action: "forget_source", SourceConversationID: "c1"}}
			if err := db.ApplyChanges(d); err == nil {
				t.Fatal("expected failure")
			}
			after, _ := db.Load()
			mem, _ := db.ListMemories("alice")
			if !reflect.DeepEqual(before, after) || len(mem) != 1 {
				t.Fatal("delete partially committed")
			}
		})
	}
	db := openChangeDB(t)
	changes := changedFixture()
	if err := db.ApplyChanges(changes); err != nil {
		t.Fatal(err)
	}
	loaded, _ := db.Load()
	mem, _ := db.ListMemories("alice")
	if loaded.NextID != 4 || loaded.NextConversationID != 4 || loaded.Runs["1"].Result != "新稿" || loaded.Conversations["c1"].Messages[1].Content != "新稿" || loaded.Conversations["c1"].ActiveRunID != "1" || loaded.Runs["2"].OwnerID != "bob" || len(mem) != 0 {
		t.Fatal("incorrect incremental result", loaded, mem)
	}
	for _, conflict := range []Changes{
		{NextID: 9, Conversations: []ConversationChange{{Conversation: writing.Conversation{ID: "c2", OwnerID: "alice"}}}},
		{NextID: 9, Runs: []writing.Run{{ID: "2", OwnerID: "alice", ConversationID: "c2"}}},
		{NextID: 9, Conversations: []ConversationChange{{Conversation: changes.Conversations[0].Conversation, Messages: []IndexedMessage{{Sequence: 1, Message: writing.Message{ID: "different"}}}}}},
	} {
		if err := db.ApplyChanges(conflict); err == nil {
			t.Fatal("conflicting update accepted")
		}
	}
	after, _ := db.Load()
	if !reflect.DeepEqual(loaded, after) {
		t.Fatal("conflict changed stored data")
	}
}

func TestIncrementalTouchesOnlyRequestedRows(t *testing.T) {
	db := openChangeDB(t)
	_, err := db.db.Exec("CREATE TABLE audit (table_name TEXT, row_id TEXT); " +
		"CREATE TRIGGER audit_c AFTER UPDATE ON conversations BEGIN INSERT INTO audit VALUES('conversation',new.id); END; " +
		"CREATE TRIGGER audit_m AFTER UPDATE ON messages BEGIN INSERT INTO audit VALUES('message',new.id); END; " +
		"CREATE TRIGGER audit_r AFTER UPDATE ON runs BEGIN INSERT INTO audit VALUES('run',new.id); END; " +
		"CREATE TRIGGER audit_s AFTER UPDATE ON app_state BEGIN INSERT INTO audit VALUES('state',new.id); END; " +
		"CREATE TRIGGER audit_delete AFTER DELETE ON conversations BEGIN INSERT INTO audit VALUES('deleted',old.id); END")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyChanges(changedFixture()); err != nil {
		t.Fatal(err)
	}
	rows, err := db.db.Query("SELECT table_name,row_id FROM audit ORDER BY table_name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var table, id string
		if err := rows.Scan(&table, &id); err != nil {
			t.Fatal(err)
		}
		got = append(got, table+"/"+id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"conversation/c1", "message/c1-m2", "run/1", "state/1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("touched %v, want %v", got, want)
	}
}

func TestIncrementalRestartRecoversPendingCancelledAndLegacy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	db, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	seed := changeFixture()
	seed.Runs["3"] = writing.Run{ID: "3", OwnerID: "alice", Intent: "rewrite", Topic: "旧任务", Source: "原文", Result: "旧稿", Status: "completed"}
	seed.NextID = 5
	if err := db.Save(seed); err != nil {
		t.Fatal(err)
	}
	c := seed.Conversations["c1"]
	c.Messages = append(c.Messages, writing.Message{ID: "c1-m3", Role: "assistant", Kind: "pending", RunID: "4", Content: "处理中"}, writing.Message{ID: "c1-m4", Role: "assistant", Kind: "cancelled", RunID: "1", Content: "已停止"})
	pending := writing.Run{ID: "4", TaskID: "4", OwnerID: "alice", ConversationID: "c1", ReplyMessageID: "c1-m3", Intent: "chat", Status: "running"}
	changes := Changes{NextID: 5, NextConversationID: 3, Conversations: []ConversationChange{{Conversation: c, Messages: []IndexedMessage{{Sequence: 2, Message: c.Messages[2]}, {Sequence: 3, Message: c.Messages[3]}}}}, Runs: []writing.Run{pending}}
	if err := db.ApplyChanges(changes); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	loaded, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !PrepareConversations(&loaded) {
		t.Fatal("pending and legacy were not recovered")
	}
	if loaded.Runs["4"].Status != "failed" || loaded.Conversations["c1"].Messages[2].Kind != "error" || loaded.Conversations["c1"].Messages[3].Kind != "cancelled" || loaded.Conversations["c1"].ActiveRunID != "1" || loaded.Runs["1"].Result != "旧稿" || loaded.Runs["3"].ConversationID == "" {
		t.Fatal("recovery lost history", loaded)
	}
	if err := db.Save(loaded); err != nil {
		t.Fatal(err)
	}
	loaded, err = db.Load()
	if err != nil || PrepareConversations(&loaded) {
		t.Fatal("recovery is not durable and idempotent", err)
	}
}

// This measures actual updates on preloaded databases. Import time is excluded.
func TestStorageScaleComparison(t *testing.T) {
	if testing.Short() {
		t.Skip("storage comparison")
	}
	for _, rounds := range []int{10, 100, 1000} {
		t.Run(fmt.Sprint(rounds), func(t *testing.T) {
			s := RunSnapshot{NextID: rounds + 1, NextConversationID: 2, Runs: map[string]writing.Run{}, Conversations: map[string]writing.Conversation{}}
			c := writing.Conversation{ID: "c1", OwnerID: "alice"}
			for i := 1; i <= rounds; i++ {
				id := fmt.Sprint(i)
				c.Messages = append(c.Messages, writing.Message{ID: fmt.Sprintf("c1-m%d", 2*i-1), Role: "user", Content: "问题"}, writing.Message{ID: fmt.Sprintf("c1-m%d", 2*i), Role: "assistant", Content: "回答", RunID: id, Kind: "reply"})
				s.Runs[id] = writing.Run{ID: id, TaskID: id, OwnerID: "alice", ConversationID: "c1", Status: "completed", Result: "回答"}
			}
			s.Conversations["c1"] = c
			db, err := OpenSQLite(filepath.Join(t.TempDir(), "scale.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.Save(s); err != nil {
				t.Fatal(err)
			}
			var full, incremental, fullSamples, incrementalSamples []time.Duration
			const batch = 20
			update := func(value string) writing.Run {
				id := fmt.Sprint(rounds)
				c.Messages[len(c.Messages)-1].Content = value
				r := s.Runs[id]
				r.Result = value
				s.Runs[id] = r
				s.Conversations["c1"] = c
				return r
			}
			for sample := 0; sample < 5; sample++ {
				start := time.Now()
				for i := 0; i < batch; i++ {
					update(fmt.Sprint("全量", sample, "/", i))
					operation := time.Now()
					if err := db.Save(s); err != nil {
						t.Fatal(err)
					}
					fullSamples = append(fullSamples, time.Since(operation))
				}
				full = append(full, time.Since(start)/batch)
				start = time.Now()
				for i := 0; i < batch; i++ {
					r := update(fmt.Sprint("更新", sample, "/", i))
					metadata := c
					metadata.Messages = nil
					operation := time.Now()
					if err := db.ApplyChanges(Changes{NextID: s.NextID, NextConversationID: 2, Conversations: []ConversationChange{{Conversation: metadata, Messages: []IndexedMessage{{Sequence: len(c.Messages) - 1, Message: c.Messages[len(c.Messages)-1]}}}}, Runs: []writing.Run{r}}); err != nil {
						t.Fatal(err)
					}
					incrementalSamples = append(incrementalSamples, time.Since(operation))
				}
				incremental = append(incremental, time.Since(start)/batch)
			}
			sort.Slice(full, func(i, j int) bool { return full[i] < full[j] })
			sort.Slice(incremental, func(i, j int) bool { return incremental[i] < incremental[j] })
			sort.Slice(fullSamples, func(i, j int) bool { return fullSamples[i] < fullSamples[j] })
			sort.Slice(incrementalSamples, func(i, j int) bool { return incrementalSamples[i] < incrementalSamples[j] })
			t.Logf("rounds=%d transactions=100 each full_rows=%d incremental_rows=4 full_median=%s full_max=%s incremental_median=%s incremental_max=%s", rounds, 2*(3*rounds+1)+1, full[2], full[4], incremental[2], incremental[4])
			t.Logf("rounds=%d individual_full_median=%s individual_full_max=%s individual_incremental_median=%s individual_incremental_max=%s", rounds, fullSamples[50], fullSamples[99], incrementalSamples[50], incrementalSamples[99])
			loaded, err := db.Load()
			if err != nil || loaded.Runs[fmt.Sprint(rounds)].Result != "更新4/19" || loaded.Conversations["c1"].Messages[2*rounds-1].Content != "更新4/19" {
				t.Fatal("reload failed", err)
			}
		})
	}
}
