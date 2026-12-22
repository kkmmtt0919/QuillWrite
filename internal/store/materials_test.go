package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"writing-workbench/internal/materials"
)

func TestSQLiteMaterialScopeLifetimeAndDeletion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "materials.db")
	db, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	ref := materials.Reference{ID: "r1", Owner: "alice", Conversation: "c1", Hash: "hash", Name: "notes.txt", Format: "txt", Text: "材料", Bytes: 6, Expires: time.Now().Add(time.Hour)}
	if err = db.PutMaterial(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err = db.GetMaterial(ctx, "bob", "c1", "r1"); !errors.Is(err, materials.ErrReference) {
		t.Fatal("foreign owner", err)
	}
	if _, err = db.GetMaterial(ctx, "alice", "c2", "r1"); !errors.Is(err, materials.ErrReference) {
		t.Fatal("foreign conversation", err)
	}
	if err = db.ApplyChanges(Changes{MaterialOwner: "alice", MaterialConversation: "c1", KeepMaterialIDs: []string{"r1", "missing"}, NextID: 1, NextConversationID: 2}); err == nil {
		t.Fatal("missing reference should roll back")
	}
	if got, err := db.GetMaterial(ctx, "alice", "c1", "r1"); err != nil || got.Expires.IsZero() {
		t.Fatal("partial retention committed", err)
	}
	if err = db.ApplyChanges(Changes{MaterialOwner: "alice", MaterialConversation: "c1", KeepMaterialIDs: []string{"r1"}, NextID: 1, NextConversationID: 2}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := db.FindMaterial(ctx, "alice", "c1", "hash")
	if err != nil || got.Text != ref.Text || got.Bytes != ref.Bytes || !got.Expires.IsZero() {
		t.Fatal("restart lost committed material", err)
	}
	if err = db.ApplyChanges(Changes{DeleteConversations: []string{"c1"}, NextID: 1, NextConversationID: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.GetMaterial(ctx, "alice", "c1", "r1"); !errors.Is(err, materials.ErrReference) {
		t.Fatal("deleted material accessible", err)
	}
}
