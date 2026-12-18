// Creates a disposable database for the rollback rehearsal.
package main

import (
	"fmt"
	"os"

	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "provide a new temporary database path")
		os.Exit(2)
	}
	path := os.Args[1]
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "database path must not exist")
		os.Exit(2)
	}
	db, err := store.OpenSQLite(path)
	if err != nil {
		panic(err)
	}
	defer db.Close()
	runs := map[string]writing.Run{
		"1": {ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1", ReplyMessageID: "c1-m2",
			Intent: "create", Status: "completed", Result: "原稿🙂", DocumentVersion: 1},
		"2": {ID: "2", TaskID: "1", ParentRunID: "1", OwnerID: "alice", ConversationID: "c1", ReplyMessageID: "c1-m4",
			Intent: "create", Status: "completed", Result: "改稿🙂", DocumentVersion: 2,
			DocumentChange: &writing.DocumentChange{Kind: "selection_edit", OperationID: "preview:fixture", SourceRunID: "1"}},
	}
	conversations := map[string]writing.Conversation{
		"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "2", Messages: []writing.Message{
			{ID: "c1-m1", Role: "user", Content: "写稿", RunID: "1"},
			{ID: "c1-m2", Role: "assistant", Kind: "reply", Content: "原稿🙂", RunID: "1"},
			{ID: "c1-m3", Role: "user", Content: "修改", RunID: "2"},
			{ID: "c1-m4", Role: "assistant", Kind: "reply", Content: "改稿🙂", RunID: "2"}}},
	}
	if err := db.Save(store.RunSnapshot{Runs: runs, Conversations: conversations, NextID: 3, NextConversationID: 2}); err != nil {
		panic(err)
	}
}
