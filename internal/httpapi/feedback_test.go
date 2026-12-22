package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/feedback"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
)

type failingFeedbackRepository struct{}

func (failingFeedbackRepository) SaveFeedback(string, feedback.Input) (feedback.Entry, error) {
	return feedback.Entry{}, errors.New("database unavailable")
}

func TestFeedbackDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feedback.db")
	db, err := store.OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	newHandler := func(repo feedback.Repository) http.Handler {
		return NewConversationHandler(nil, 1, nil, 1, model.Moonshot{}, nil, WithFeedback(repo))
	}
	post := func(h http.Handler, owner, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/feedback", strings.NewReader(body))
		if owner != "" {
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	h := newHandler(db)
	const input = `{"request_id":"0123456789abcdef0123456789abcdef","kind":"issue","description":"  页面卡住  "}`
	if w := post(h, "", input); w.Code != 401 {
		t.Fatal("unauthenticated", w.Code)
	}
	for _, body := range []string{
		`{"request_id":"0123456789abcdef","kind":"issue","description":" "}`,
		`{"request_id":"0123456789abcdef","kind":"other","description":"内容"}`,
		`{"request_id":"short","kind":"issue","description":"内容"}`,
		`{"request_id":"0123456789abcdef","kind":"issue","description":"` + strings.Repeat("字", 2001) + `"}`,
	} {
		if w := post(h, "alice", body); w.Code != 422 {
			t.Fatal("invalid input", w.Code)
		}
	}
	for _, body := range []string{input + `{}`, `{"request_id":"0123456789abcdef","kind":"issue","description":"内容","logs":"private"}`} {
		if w := post(h, "alice", body); w.Code != 400 {
			t.Fatal("unexpected fields", w.Code)
		}
	}
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := post(h, "alice", input)
			var result struct {
				ID string `json:"id"`
			}
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.ID == "" {
				ids <- ""
				return
			}
			ids <- result.ID
		}()
	}
	wg.Wait()
	close(ids)
	var id string
	for got := range ids {
		if got == "" || (id != "" && got != id) {
			t.Fatal("duplicate submission produced different IDs")
		}
		id = got
	}
	if w := post(h, "alice", strings.Replace(input, "页面卡住", "另一内容", 1)); w.Code != 409 {
		t.Fatal("conflict", w.Code)
	}
	if w := post(h, "bob", input); w.Code != 201 || strings.Contains(w.Body.String(), id) {
		t.Fatal("owner isolation", w.Code)
	}
	if w := post(newHandler(failingFeedbackRepository{}), "alice", input); w.Code != 500 || strings.Contains(w.Body.String(), "database unavailable") {
		t.Fatal("failure", w.Code)
	}
	query, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer query.Close()
	var owner, kind, description string
	if err := query.QueryRow(`SELECT owner_id,kind,description FROM feedback WHERE id=?`, id).Scan(&owner, &kind, &description); err != nil {
		t.Fatal(err)
	}
	if owner != "alice" || kind != "issue" || description != "页面卡住" {
		t.Fatal("stored feedback mismatch")
	}
	var count int
	if err := query.QueryRow(`SELECT COUNT(*) FROM feedback`).Scan(&count); err != nil || count != 2 {
		t.Fatal("unexpected row count", count, err)
	}
}
