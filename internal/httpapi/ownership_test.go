package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func TestIdentityIsolationAcrossAllRoutes(t *testing.T) {
	accounts, err := auth.Open(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := store.RunSnapshot{Runs: map[string]writing.Run{
		"1": {ID: "1", ConversationID: "legacy", Intent: "create", Status: "awaiting_outline_approval", Outline: "历史提纲", OutlineVersion: 1, Source: "私有原文", Result: "旧正文"},
		"2": {ID: "2", Intent: "create", Status: "failed", Outline: "无对话旧提纲", OutlineVersion: 1},
	}, NextID: 3, Conversations: map[string]writing.Conversation{"legacy": {ID: "legacy", Title: "旧对话", Messages: []writing.Message{{ID: "m1", RunID: "1", Content: "旧正文"}}}}, NextConversationID: 1}
	store.AssignLegacyOwner(&s, accounts.AdminID)
	h := accounts.Handler(NewConversationHandler(s.Runs, s.NextID, s.Conversations, s.NextConversationID, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil }))
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	login := func(action, body string, cookie *http.Cookie) *http.Cookie {
		t.Helper()
		w := request("POST", "/api/auth/"+action, body, cookie)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return w.Result().Cookies()[0]
	}
	admin := login("login", `{"username":"admin","password":"123456"}`, nil)
	guest := login("guest", "", nil)
	other := login("guest", "", nil)
	if w := request("GET", "/api/conversations", "", admin); !strings.Contains(w.Body.String(), "旧对话") {
		t.Fatal(w.Body)
	}
	if w := request("GET", "/api/conversations", "", guest); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatal("admin history leaked", w.Body)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/conversations/legacy", ""},
		{"GET", "/api/runs/1", ""},
		{"GET", "/api/runs/2", ""},
		{"POST", "/api/runs", `{"conversation_id":"legacy","topic":"你好"}`},
		{"POST", "/api/runs/1/outline-revisions", `{"outline_version":1,"feedback":"修改提纲"}`},
		{"POST", "/api/runs/1/approve", `{"outline_version":1}`},
		{"POST", "/api/runs/2/retry-draft", `{"outline_version":1}`},
	} {
		if w := request(tc.method, tc.path, tc.body, guest); w.Code != 404 {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body)
		}
	}
	if s.Runs["1"].Status != "awaiting_outline_approval" || len(s.Conversations["legacy"].Messages) != 1 {
		t.Fatal("foreign write changed data")
	}
	w := request("POST", "/api/conversations", `{"owner_id":"`+accounts.AdminID+`"}`, guest)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	var c writing.Conversation
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	if c.OwnerID == "" || c.OwnerID == accounts.AdminID {
		t.Fatal("client forged owner", c)
	}
	for _, cookie := range []*http.Cookie{admin, other} {
		if w := request("GET", "/api/conversations/"+c.ID, "", cookie); w.Code != 404 {
			t.Fatal("guest history leaked", w.Code)
		}
	}
	registered := login("register", `{"username":"writer","password":"secret1"}`, guest)
	if w := request("GET", "/api/conversations/"+c.ID, "", registered); w.Code != 200 {
		t.Fatal("guest data lost on registration", w.Code)
	}
	if w := request("GET", "/api/conversations/"+c.ID, "", guest); w.Code != 401 {
		t.Fatal("rotated guest session accepted", w.Code)
	}
	switchToAdmin := login("login", `{"username":"admin","password":"123456"}`, registered)
	if w := request("GET", "/api/conversations/"+c.ID, "", switchToAdmin); w.Code != 404 {
		t.Fatal("login merged accounts", w.Code)
	}
	if w := request("GET", "/api/conversations/legacy", "", switchToAdmin); w.Code != 200 {
		t.Fatal("admin history inaccessible", w.Code)
	}
	if w := request("GET", "/api/runs/1", "", switchToAdmin); w.Code != 200 || !strings.Contains(w.Body.String(), "私有原文") {
		t.Fatal("owner task inaccessible", w.Code)
	}
	// A corrupt cross-owner link must not leak materials via conversation detail.
	foreign := s.Runs["1"]
	foreign.ID = "foreign"
	foreign.OwnerID = c.OwnerID
	s.Runs[foreign.ID] = foreign
	conversation := s.Conversations["legacy"]
	conversation.Messages = append(conversation.Messages, writing.Message{RunID: foreign.ID})
	s.Conversations["legacy"] = conversation
	if w := request("GET", "/api/conversations/legacy", "", switchToAdmin); strings.Contains(w.Body.String(), `"owner_id":"`+c.OwnerID+`"`) {
		t.Fatal("foreign run leaked through conversation")
	}
}
