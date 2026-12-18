package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func documentRequest(h http.Handler, owner, path string, payload any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(payload)
	r := httptest.NewRequest("POST", "/api/conversations/"+path, strings.NewReader(string(body)))
	r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDocumentEditVersionsPersistAndIsolate(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "edits.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	original := "🙂开头。重复句。\n第二段🙂重复句。[1.1]结尾"
	runs := map[string]writing.Run{"1": {ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1",
		ReplyMessageID: "m2", Intent: "create", Status: "completed", Result: original, DocumentVersion: 1,
		Evidence: []writing.EvidenceParagraph{{ID: "1.1", Text: "原始资料"}}}}
	conversations := map[string]writing.Conversation{
		"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "1", Messages: []writing.Message{
			{ID: "m1", Role: "user", Content: "写稿", RunID: "1"},
			{ID: "m2", Role: "assistant", Kind: "reply", Content: original, RunID: "1"}}},
		"c2": {ID: "c2", OwnerID: "bob"},
	}
	if err := db.Save(store.RunSnapshot{Runs: runs, Conversations: conversations, NextID: 2, NextConversationID: 3}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"replacement":"新句。"}`}}}})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	var fail atomic.Bool
	makeHandler := func(rs map[string]writing.Run, cs map[string]writing.Conversation, next int) http.Handler {
		return NewConversationHandler(rs, next, cs, 3, model.Moonshot{}.WithHTTPClient(client), nil,
			WithIncrementalSave(func(c store.Changes) error {
				if fail.Load() {
					return errors.New("injected failure")
				}
				return db.ApplyChanges(c)
			}))
	}
	h := makeHandler(runs, conversations, 2)
	post := func(owner, path string, body any, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := documentRequest(h, owner, path, body)
		if w.Code != status {
			t.Fatalf("%s: got %d want %d: %s", path, w.Code, status, w.Body)
		}
		return w
	}
	start := len([]rune("🙂开头。重复句。\n第二段🙂"))
	preview := map[string]any{"base_run_id": "1", "document_version": 1, "action": "polish",
		"selection": writing.Selection{Start: start, End: start + 4, Text: "重复句。"}}
	post("bob", "c1/document-edits/preview", preview, 404)
	bad := map[string]any{"base_run_id": "1", "document_version": 1, "action": "polish",
		"selection": writing.Selection{Start: start, End: start + 4, Text: "不匹配"}}
	post("alice", "c1/document-edits/preview", bad, 422)
	if calls.Load() != 0 {
		t.Fatal("invalid preview called model")
	}
	getPreview := func() string {
		w := post("alice", "c1/document-edits/preview", preview, 200)
		var p map[string]string
		if json.Unmarshal(w.Body.Bytes(), &p) != nil || p["original"] != "重复句。" || p["replacement"] != "新句。" || p["preview_id"] == "" {
			t.Fatal("invalid preview", w.Body)
		}
		return p["preview_id"]
	}
	first, second := getPreview(), getPreview()
	if conversations["c1"].ActiveRunID != "1" || len(runs) != 1 {
		t.Fatal("preview changed document")
	}
	post("bob", "c1/document-edits/accept", map[string]string{"preview_id": first}, 404)
	fail.Store(true)
	post("alice", "c1/document-edits/accept", map[string]string{"preview_id": first}, 500)
	if conversations["c1"].ActiveRunID != "1" || len(runs) != 1 || len(conversations["c1"].Messages) != 2 {
		t.Fatal("failed save changed state")
	}
	fail.Store(false)
	// Two tabs can accept concurrently. Exactly one creates a version.
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for _, token := range []string{first, second} {
		wg.Add(1)
		go func(token string) {
			defer wg.Done()
			statuses <- documentRequest(h, "alice", "c1/document-edits/accept", map[string]string{"preview_id": token}).Code
		}(token)
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for code := range statuses {
		counts[code]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal("concurrent acceptance", counts)
	}
	active := conversations["c1"].ActiveRunID
	edited := runs[active]
	if edited.Result != "🙂开头。重复句。\n第二段🙂新句。[1.1]结尾" || edited.ParentRunID != "1" || edited.TaskID != "1" || edited.DocumentVersion != 2 || runs["1"].Result != original {
		t.Fatalf("bad edit: %+v", edited)
	}
	token := strings.TrimPrefix(edited.DocumentChange.OperationID, "preview:")
	post("alice", "c1/document-edits/accept", map[string]string{"preview_id": token}, 200)
	if len(runs) != 2 {
		t.Fatal("duplicate acceptance")
	}
	restore := map[string]any{"base_run_id": active, "document_version": 2, "source_run_id": "1", "operation_id": "0123456789abcdef"}
	post("bob", "c1/document-edits/restore", restore, 404)
	fail.Store(true)
	post("alice", "c1/document-edits/restore", restore, 500)
	if conversations["c1"].ActiveRunID != active {
		t.Fatal("failed restore changed active version")
	}
	fail.Store(false)
	post("alice", "c1/document-edits/restore", restore, 200)
	restoredID := conversations["c1"].ActiveRunID
	restored := runs[restoredID]
	if restored.Result != original || restored.ParentRunID != active || restored.DocumentVersion != 3 || runs[active].Result != edited.Result {
		t.Fatal("bad restore", restored)
	}
	post("alice", "c1/document-edits/restore", restore, 200)
	restore["source_run_id"] = active
	post("alice", "c1/document-edits/restore", restore, 409)
	loaded, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Conversations["c1"].ActiveRunID != restoredID || loaded.Runs[restoredID].Result != original || len(loaded.Runs) != 3 {
		t.Fatal("versions not persisted")
	}
	h = makeHandler(loaded.Runs, loaded.Conversations, loaded.NextID)
	restore["source_run_id"] = "1"
	post("alice", "c1/document-edits/restore", restore, 200)
	post("alice", "c1/document-edits/accept", map[string]string{"preview_id": token}, 200)
	undo := map[string]any{"base_run_id": restoredID, "document_version": 3, "source_run_id": active, "operation_id": "fedcba9876543210"}
	post("alice", "c1/document-edits/restore", undo, 200)
	loaded, err = db.Load()
	if err != nil || loaded.Runs[loaded.Conversations["c1"].ActiveRunID].Result != edited.Result ||
		loaded.Runs[loaded.Conversations["c1"].ActiveRunID].DocumentVersion != 4 {
		t.Fatal("undo of restore did not preserve history", err)
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected model calls", calls.Load())
	}
}

func TestDocumentPreviewRechecksVersionAfterModel(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	started, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"replacement":"新稿"}`}}}})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	runs := map[string]writing.Run{"1": {ID: "1", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "completed", Result: "旧稿", DocumentVersion: 1},
		"2": {ID: "2", TaskID: "1", ParentRunID: "1", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "completed", Result: "另一稿", DocumentVersion: 2}}
	cs := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "2"}}
	h := NewConversationHandler(runs, 3, cs, 2, model.Moonshot{}.WithHTTPClient(client), func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	done := make(chan int, 1)
	go func() {
		w := documentRequest(h, "alice", "c1/document-edits/preview", map[string]any{"base_run_id": "2", "document_version": 2, "action": "polish", "selection": writing.Selection{Start: 0, End: 3, Text: "另一稿"}})
		done <- w.Code
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("model did not start")
	}
	// A second tab restores an earlier version while the model is working.
	w := documentRequest(h, "alice", "c1/document-edits/restore", map[string]any{"base_run_id": "2", "document_version": 2, "source_run_id": "1", "operation_id": "0123456789abcdef"})
	if w.Code != 200 {
		t.Fatal("restore failed", w.Code, w.Body)
	}
	close(release)
	select {
	case code := <-done:
		if code != 409 {
			t.Fatal("stale preview accepted", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("preview did not finish")
	}
}
