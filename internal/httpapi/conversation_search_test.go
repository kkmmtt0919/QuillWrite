package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestConversationSearchIsScopedAndReadOnly(t *testing.T) {
	conversations := map[string]writing.Conversation{
		"a": {ID: "a", OwnerID: "alice", Title: "季度材料", UpdatedAt: "2026-12-13", Messages: []writing.Message{{Content: "Revenue增长"}}},
		"b": {ID: "b", OwnerID: "alice", Title: "小说", UpdatedAt: "2026-12-12", Messages: []writing.Message{{Content: "角色讨论"}, {Role: "assistant", Content: "秋天的风"}}},
		"c": {ID: "c", OwnerID: "bob", Title: "季度材料 Revenue", Messages: []writing.Message{{Content: "秋天的风"}}},
	}
	saves := 0
	h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 1, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { saves++; return nil })
	for _, tc := range []struct {
		query string
		ids   []string
	}{
		{"", []string{"a", "b"}},
		{"  ", []string{"a", "b"}},
		{"季度", []string{"a"}},
		{"revenue", []string{"a"}},
		{"  REVENUE  ", []string{"a"}},
		{"秋天的风", []string{"b"}},
		{"不存在的词", []string{}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/conversations?q="+url.QueryEscape(tc.query), nil)
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			var got []writing.Conversation
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.ids) {
				t.Fatalf("ids=%v results=%+v", tc.ids, got)
			}
			for i, c := range got {
				if c.ID != tc.ids[i] || c.Messages != nil {
					t.Fatalf("unexpected result %+v", c)
				}
			}
		})
	}
	if saves != 0 || len(conversations["a"].Messages) != 1 || len(conversations["b"].Messages) != 2 {
		t.Fatal("search modified saved history")
	}
}
