package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func TestPreferencesOnlySeedNewOwnedConversations(t *testing.T) {
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := map[string]writing.Conversation{"legacy": {ID: "legacy", OwnerID: "alice"}, "custom": {ID: "custom", OwnerID: "alice", Memory: &writing.MemorySettings{Enabled: true, RecentTurns: 10}}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 1, model.Moonshot{}, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int) error {
		return db.Save(store.RunSnapshot{Runs: r, NextID: n, Conversations: c, NextConversationID: nc})
	}, WithPreferences(db))
	request := func(owner, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	request("alice", "PUT", "/api/preferences", `{"font_size":20,"send_key":"enter","context_enabled":false,"recent_turns":3}`, 200)
	request("alice", "PUT", "/api/preferences", `{"font_size":20,"send_key":"enter","recent_turns":3}`, 400)
	request("alice", "PUT", "/api/preferences", `{"font_size":18,"send_key":"enter","context_enabled":false,"recent_turns":0}`, 422)
	request("alice", "PUT", "/api/preferences", `{"font_size":18,"send_key":"enter","context_enabled":true,"recent_turns":3,"owner_id":"bob"}`, 400)
	create := func(owner string) writing.Conversation {
		t.Helper()
		w := request(owner, "POST", "/api/conversations", "", 201)
		var c writing.Conversation
		if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := create("alice")
	if first.Memory == nil || first.Memory.Enabled || first.Memory.RecentTurns != 3 || first.OwnerID != "alice" {
		t.Fatal("new chat missing own defaults", first)
	}
	other := create("bob")
	if other.Memory == nil || !other.Memory.Enabled || other.Memory.RecentTurns != 6 {
		t.Fatal("foreign settings leak", other)
	}
	request("alice", "PUT", "/api/preferences", `{"font_size":18,"send_key":"ctrl_enter","context_enabled":true,"recent_turns":6}`, 200)
	next := create("alice")
	if !next.Memory.Enabled || next.Memory.RecentTurns != 6 {
		t.Fatal("reset not applied to new chat")
	}
	for _, id := range []string{"legacy", "custom", first.ID} {
		var data struct {
			Conversation writing.Conversation `json:"conversation"`
		}
		w := request("alice", "GET", "/api/conversations/"+id, "", 200)
		json.Unmarshal(w.Body.Bytes(), &data)
		if id == "legacy" && data.Conversation.Memory != nil {
			t.Fatal("legacy defaults overwritten")
		}
		if id == "custom" && data.Conversation.Memory.RecentTurns != 10 {
			t.Fatal("custom existing chat overwritten")
		}
		if id == first.ID && data.Conversation.Memory.Enabled {
			t.Fatal("existing chat overwritten by global reset")
		}
	}
	request("alice", "PATCH", "/api/conversations/"+first.ID+"/memory", `{"enabled":true,"recent_turns":8}`, 200)
	request("bob", "PATCH", "/api/conversations/"+first.ID+"/memory", `{"enabled":false,"recent_turns":2}`, 404)
	request("bob", "GET", "/api/preferences", "", 200)
}
