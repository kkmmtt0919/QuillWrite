package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

func TestSearchProgressVisibleBeforeNetworkCompletes(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
		var payload struct {
			Messages []model.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			return nil, err
		}
		content := "回答"
		system := payload.Messages[0].Content
		if strings.Contains(system, "意图分类器") {
			content = `{"intent":"chat","base_material":0,"reference_materials":[]}`
		}
		if strings.Contains(system, "检索规划助手") {
			content = `{"need_search":true,"recent":true,"queries":["最新城市资讯"]}`
		}
		body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	started, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	search := &webresearch.Client{BaseURL: "https://search.example", HTTP: &http.Client{Transport: voiceTestTransport(func(r *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-release
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"results":[]}`))}, nil
	})}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", Messages: []writing.Message{}}}, 2, model.Moonshot{}, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int) error {
		return db.Save(store.RunSnapshot{Runs: r, NextID: n, Conversations: c, NextConversationID: nc})
	}, WithWebResearch(search, db))
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("POST", "/api/runs", `{"conversation_id":"c1","topic":"查询最新城市资讯","new_task":true}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	var run writing.Run
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("search did not start")
	}
	w = request("GET", "/api/runs/"+run.ID, "")
	if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	if run.Status != "running" || run.Research == nil || run.Research.Status != "searching" || len(run.Research.Queries) != 1 {
		t.Fatal("search progress was not published before network result", run)
	}
	snapshot, err := db.Load()
	if err != nil || snapshot.Runs[run.ID].Research == nil || snapshot.Runs[run.ID].Research.Status != "searching" {
		t.Fatal("progress was not persisted", err)
	}
	unblock()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w = request("GET", "/api/runs/"+run.ID, "")
		json.Unmarshal(w.Body.Bytes(), &run)
		if run.Status != "running" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if run.Status != "completed" || run.Research.Status == "searching" {
		t.Fatal("progress did not reach final state", run)
	}
}
