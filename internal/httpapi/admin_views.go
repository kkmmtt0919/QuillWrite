package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/store"
)

func adminQuery(r *http.Request) (store.AdminQuery, bool) {
	v := r.URL.Query()
	page, _ := strconv.Atoi(v.Get("page"))
	size, _ := strconv.Atoi(v.Get("size"))
	q := store.AdminQuery{Page: page, Size: size, Search: v.Get("q"), Plan: v.Get("plan"), Status: v.Get("status"), Sort: v.Get("sort"), Owner: v.Get("owner"), Resource: v.Get("resource"), Kind: v.Get("kind")}
	q.MemberStatus = v.Get("member_status")
	q.Active = v.Get("active") == "1"
	if len(q.Search) > 200 || len(q.Owner) > 200 {
		return q, false
	}
	zone := time.FixedZone("CST", 8*3600)
	for _, f := range []struct {
		key string
		dst *int64
		end bool
	}{{"from", &q.From, false}, {"to", &q.To, true}} {
		if raw := v.Get(f.key); raw != "" {
			d, err := time.ParseInLocation("2006-01-02", raw, zone)
			if err != nil {
				return q, false
			}
			if f.end {
				d = d.AddDate(0, 0, 1)
			}
			*f.dst = d.Unix()
		}
	}
	if q.Active && q.To == 0 {
		q.To = time.Now().Unix() + 1
	}
	return q, q.To == 0 || q.From == 0 || q.From < q.To
}

func registerAdminViews(mux *http.ServeMux, db *store.SQLite, accounts *auth.Manager, admin func(http.ResponseWriter, *http.Request) bool) {
	var mu sync.Mutex
	var version uint64
	initialized := false
	ready := func(w http.ResponseWriter, r *http.Request) bool {
		if !admin(w, r) {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if initialized && accounts.DirectoryVersion() == version {
			return true
		}
		v, users := accounts.DirectorySnapshot()
		entries := make([]store.DirectoryEntry, 0, len(users))
		for _, u := range users {
			entries = append(entries, store.DirectoryEntry{ID: u.ID, Username: u.Username, Nickname: u.Nickname, Role: u.Role, RegisteredAt: u.RegisteredAt})
		}
		if err := db.SyncAdminDirectory(entries, time.Now()); err != nil {
			membershipError(w, err)
			return false
		}
		version, initialized = v, true
		return true
	}
	fail := func(w http.ResponseWriter, err error) {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, 404, map[string]string{"error": "记录不存在。"})
			return
		}
		membershipError(w, err)
	}
	summary := func(w http.ResponseWriter, r *http.Request) {
		if !ready(w, r) {
			return
		}
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		data, err := db.AdminSummary(days, time.Now())
		if err != nil {
			fail(w, err)
			return
		}
		data["administrator"] = auth.CurrentUser(r.Context())
		writeJSON(w, 200, data)
	}
	mux.HandleFunc("GET /api/admin/identity", func(w http.ResponseWriter, r *http.Request) {
		if !admin(w, r) {
			return
		}
		writeJSON(w, 200, auth.CurrentUser(r.Context()))
	})
	mux.HandleFunc("GET /api/admin/summary", summary)
	// The former overview endpoint now returns the bounded summary.
	mux.HandleFunc("GET /api/admin/overview", summary)
	for _, module := range []string{"accounts", "memberships", "usage", "feedback", "audit"} {
		mux.HandleFunc("GET /api/admin/"+module, func(w http.ResponseWriter, r *http.Request) {
			if !ready(w, r) {
				return
			}
			q, ok := adminQuery(r)
			if !ok {
				writeJSON(w, 400, map[string]string{"error": "筛选条件无效。"})
				return
			}
			var page store.AdminPage
			var err error
			switch module {
			case "accounts", "memberships":
				page, err = db.AdminUsers(q, time.Now(), module == "memberships")
			case "usage":
				page, err = db.AdminUsage(q)
			case "feedback":
				page, err = db.AdminFeedback(q)
			case "audit":
				page, err = db.AdminAudit(q)
			}
			if err != nil {
				fail(w, err)
				return
			}
			writeJSON(w, 200, page)
		})
	}
	mux.HandleFunc("GET /api/admin/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w, r) {
			return
		}
		id := r.PathValue("id")
		if _, ok := accounts.UserByID(id); !ok {
			writeJSON(w, 404, map[string]string{"error": "账号不存在。"})
			return
		}
		d, err := db.AdminAccountDetail(id, time.Now())
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, d)
	})
	mux.HandleFunc("GET /api/admin/plans", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w, r) {
			return
		}
		p, err := db.AdminPlans()
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, p)
	})
	mux.HandleFunc("GET /api/admin/costs", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w, r) {
			return
		}
		q, ok := adminQuery(r)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "筛选条件无效。"})
			return
		}
		c, err := db.AdminFilteredCosts(q)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, c)
	})
	mux.HandleFunc("POST /api/admin/feedback/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w, r) {
			return
		}
		var in struct {
			Status string `json:"status"`
		}
		if err := decodeAdminBody(w, r, &in); err != nil {
			return
		}
		if err := db.ResolveFeedback(auth.UserID(r.Context()), r.PathValue("id"), in.Status, time.Now()); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
}

func decodeAdminBody(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式无效。"})
		return err
	}
	return nil
}
