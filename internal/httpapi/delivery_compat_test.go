package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

// Exercise both older request contracts against the current backend and a
// database containing a version created by the selection editor.
func TestDeliveryLegacyClientsReadAndWriteVersions(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "compat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	runs := map[string]writing.Run{
		"1": {ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "completed", Result: "旧稿", DocumentVersion: 1},
		"2": {ID: "2", TaskID: "1", ParentRunID: "1", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "completed",
			Result: "新稿", DocumentVersion: 2, DocumentChange: &writing.DocumentChange{Kind: "selection_edit", OperationID: "preview:test", SourceRunID: "1"}},
	}
	conversations := map[string]writing.Conversation{
		"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "2", Messages: []writing.Message{
			{ID: "c1-m1", Role: "user", Content: "写稿", RunID: "1"}, {ID: "c1-m2", Role: "assistant", Kind: "reply", Content: "旧稿", RunID: "1"},
			{ID: "c1-m3", Role: "user", Content: "修改", RunID: "2"}, {ID: "c1-m4", Role: "assistant", Kind: "reply", Content: "新稿", RunID: "2"}}},
		"c2": {ID: "c2", OwnerID: "alice"},
	}
	if err := db.Save(store.RunSnapshot{Runs: runs, Conversations: conversations, NextID: 3, NextConversationID: 3}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	releaseStream := make(chan struct{})
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Stream bool `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		var body strings.Builder
		if input.Stream {
			select {
			case <-releaseStream:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			streamChunk(&body, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
			streamChunk(&body, "兼容回复")
			body.WriteString("data: [DONE]\n\n")
		} else {
			body.WriteString(`{"choices":[{"message":{"content":"兼容回复"}}]}`)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body.String()))}, nil
	})}
	h := NewConversationHandler(snapshot.Runs, snapshot.NextID, snapshot.Conversations, snapshot.NextConversationID,
		model.Moonshot{}.WithHTTPClient(client), nil, WithIncrementalSave(db.ApplyChanges))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"})))
	}))
	defer server.Close()
	httpClient := &http.Client{Timeout: 5 * time.Second}
	get := func(path string) (int, string) {
		t.Helper()
		res, err := httpClient.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(body)
	}
	post := func(body string, want int) string {
		t.Helper()
		res, err := httpClient.Post(server.URL+"/api/runs", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("post: %d %s %v", res.StatusCode, data, err)
		}
		return string(data)
	}
	if status, body := get("/api/conversations/c1"); status != 200 || !strings.Contains(body, `"active_run_id":"2"`) || !strings.Contains(body, `"result":"新稿"`) {
		t.Fatal("legacy conversation read failed", status, body)
	}
	// Old clients without a client message ID receive a Run with HTTP 201.
	var legacy writing.Run
	if err := json.Unmarshal([]byte(post(`{"conversation_id":"c2","topic":"你好"}`, 201)), &legacy); err != nil || legacy.ID == "" {
		t.Fatal("legacy receipt", legacy, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		status, body := get("/api/runs/" + legacy.ID)
		var run writing.Run
		if status != 200 || json.Unmarshal([]byte(body), &run) != nil {
			t.Fatal("legacy run read", status, body)
		}
		if run.Status == "completed" {
			if run.Result != "兼容回复" {
				t.Fatal("unexpected legacy result", run)
			}
			break
		}
		if run.Status == "failed" || time.Now().After(deadline) {
			t.Fatal("legacy run did not finish", run)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The previous asynchronous client subscribes without a reply ID.
	var receipt map[string]string
	if err := json.Unmarshal([]byte(post(`{"conversation_id":"c2","client_message_id":"legacy-client-012345","topic":"你好"}`, 202)), &receipt); err != nil {
		t.Fatal(err)
	}
	stream, err := httpClient.Get(server.URL + "/api/runs/" + receipt["run_id"] + "/events")
	if err != nil {
		close(releaseStream)
		t.Fatal(err)
	}
	close(releaseStream)
	events, err := io.ReadAll(stream.Body)
	stream.Body.Close()
	if err != nil || stream.StatusCode != 200 || !strings.Contains(string(events), "event: delta") || !strings.Contains(string(events), "兼容回复") || !strings.Contains(string(events), "event: end") {
		t.Fatal("legacy event contract failed", stream.StatusCode, string(events), err)
	}
	loaded, err := db.Load()
	if err != nil || loaded.Runs["2"].DocumentChange == nil || loaded.Runs["2"].Result != "新稿" || loaded.Conversations["c1"].ActiveRunID != "2" {
		t.Fatal("new versions lost after legacy writes", err)
	}
}
