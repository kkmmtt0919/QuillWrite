package httpapi

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func TestEmptyConversationMessagesAreAnArray(t *testing.T) {
	conversations := map[string]writing.Conversation{"legacy": {ID: "legacy"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 1, model.Moonshot{},
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	request := func(method, path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w
	}
	var created writing.Conversation
	if err := json.Unmarshal(request("POST", "/api/conversations", 201).Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{created.ID, "legacy"} {
		path := "/api/conversations/" + id
		var detail struct{ Conversation writing.Conversation }
		if err := json.Unmarshal(request("GET", path, 200).Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		if messages := detail.Conversation.Messages; messages == nil || len(messages) != 0 {
			t.Errorf("%s: expected empty message array, got %#v", id, messages)
		}
		request("DELETE", path, 204)
	}
}

func TestConversationRenameDeleteAndRestart(t *testing.T) {
	conversations := map[string]writing.Conversation{
		"c1": {ID: "c1", OwnerID: "alice", Title: "原名", Messages: []writing.Message{{ID: "m1", Content: "原始输入", RunID: "1"}}},
		"c2": {ID: "c2", OwnerID: "bob", Title: "其他账号", Messages: []writing.Message{}},
	}
	runs := map[string]writing.Run{
		"1": {ID: "1", OwnerID: "alice", ConversationID: "c1", Topic: "原始输入", Source: "原文", Result: "正文", Status: "completed", Intent: "rewrite"},
		"2": {ID: "2", OwnerID: "bob", ConversationID: "c2", Result: "其他账号正文", Status: "completed", Intent: "chat"},
	}
	var saved []byte
	h := NewConversationHandler(runs, 3, conversations, 3, model.Moonshot{}, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int) error {
		var err error
		saved, err = json.Marshal(store.RunSnapshot{Runs: r, NextID: n, Conversations: c, NextConversationID: nc})
		return err
	})
	request := func(owner, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		if w := request("bob", method, "/api/conversations/c1", `{"title":"不能修改"}`); w.Code != 404 {
			t.Fatal("foreign action accepted", method, w.Code)
		}
		if w := request("alice", method, "/api/conversations/missing", `{"title":"不存在"}`); w.Code != 404 {
			t.Fatal(w.Code)
		}
	}
	for _, title := range []string{"", "   ", strings.Repeat("字", 81), "多\n行"} {
		data, _ := json.Marshal(map[string]string{"title": title})
		if w := request("alice", "PATCH", "/api/conversations/c1", string(data)); w.Code != 422 {
			t.Fatal(title, w.Code)
		}
	}
	w := request("alice", "PATCH", "/api/conversations/c1", `{"title":"  季度整理  ","owner_id":"bob"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	c := conversations["c1"]
	if c.Title != "季度整理" || !c.TitleEdited || c.OwnerID != "alice" || c.Messages[0].Content != "原始输入" || runs["1"].Source != "原文" {
		t.Fatal("rename changed content or owner", c)
	}
	var metadata writing.Conversation
	if err := json.Unmarshal(w.Body.Bytes(), &metadata); err != nil || metadata.Messages != nil {
		t.Fatal("rename response returned history", err)
	}
	if w := request("alice", "GET", "/api/conversations?q=季度整理", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "c1") {
		t.Fatal("renamed title not searchable")
	}
	var restored store.RunSnapshot
	if err := json.Unmarshal(saved, &restored); err != nil || restored.Conversations["c1"].Title != "季度整理" {
		t.Fatal("rename not saved", err)
	}
	if w := request("alice", "DELETE", "/api/conversations/c1", ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if _, ok := conversations["c1"]; ok {
		t.Fatal("conversation retained")
	}
	if _, ok := runs["1"]; ok {
		t.Fatal("materials/task retained")
	}
	if runs["2"].Result != "其他账号正文" || conversations["c2"].Title != "其他账号" {
		t.Fatal("another account's data changed")
	}
	for _, path := range []string{"/api/conversations/c1", "/api/runs/1"} {
		if w := request("alice", "GET", path, ""); w.Code != 404 {
			t.Fatal("deleted resource readable", path)
		}
	}
	restored = store.RunSnapshot{}
	if err := json.Unmarshal(saved, &restored); err != nil {
		t.Fatal(err)
	}
	store.PrepareConversations(&restored)
	if _, ok := restored.Conversations["c1"]; ok {
		t.Fatal("deleted history returned after restart")
	}
	if len(restored.Runs) != 1 || restored.NextID != 3 || restored.NextConversationID != 3 {
		t.Fatal("delete changed counters or remaining data")
	}
	if w := request("alice", "POST", "/api/conversations", ""); w.Code != 201 || !strings.Contains(w.Body.String(), `"id":"c3"`) {
		t.Fatal("deleted ID reused", w.Code, w.Body)
	}
}

func TestConversationActionSaveRollback(t *testing.T) {
	for _, method := range []string{"PATCH", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", Title: "原名", Messages: []writing.Message{{Content: "原始消息"}}}}
			runs := map[string]writing.Run{"1": {ID: "1", OwnerID: "alice", ConversationID: "c1", Source: "原始材料", Status: "completed"}}
			before, _ := json.Marshal([]any{conversations, runs})
			h := NewConversationHandler(runs, 2, conversations, 2, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error {
				return errors.New("disk full")
			})
			r := httptest.NewRequest(method, "/api/conversations/c1", strings.NewReader(`{"title":"新名称"}`))
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 500 {
				t.Fatal(w.Code, w.Body)
			}
			after, _ := json.Marshal([]any{conversations, runs})
			if string(after) != string(before) {
				t.Fatal("failed persistence changed in-memory state")
			}
		})
	}
}

func TestConversationBusyDeleteAndManualEmptyTitle(t *testing.T) {
	conversations := map[string]writing.Conversation{
		"pending": {ID: "pending", OwnerID: "alice", Messages: []writing.Message{{Kind: "pending"}}},
		"running": {ID: "running", OwnerID: "alice", Messages: []writing.Message{}},
		"empty":   {ID: "empty", OwnerID: "alice", Title: "新对话", Messages: []writing.Message{}},
	}
	runs := map[string]writing.Run{"1": {ID: "1", OwnerID: "alice", ConversationID: "running", Status: "running"}}
	h := NewConversationHandler(runs, 2, conversations, 4, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, id := range []string{"pending", "running"} {
		if w := request("DELETE", "/api/conversations/"+id, ""); w.Code != 409 {
			t.Fatal("busy deletion allowed", id, w.Code)
		}
	}
	if w := request("PATCH", "/api/conversations/pending", `{"title":"处理中改名"}`); w.Code != 200 || conversations["pending"].Messages[0].Kind != "pending" {
		t.Fatal("rename disrupted pending task")
	}
	if w := request("PATCH", "/api/conversations/empty", `{"title":"我的固定标题"}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	before := conversations["empty"].Title
	// This known clarification runs the first-message path without a model call.
	if w := request("POST", "/api/runs", `{"conversation_id":"empty","topic":"整理一下"}`); w.Code != 422 {
		t.Fatal(w.Code, w.Body)
	}
	if conversations["empty"].Title != before {
		t.Fatal("first message overwrote manual title")
	}
}
