package httpapi

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/store"
)

//go:embed admin.html
var adminPage string

func WithMembership(db *store.SQLite, accounts *auth.Manager) HandlerOption {
	return func(o *handlerOptions) { o.membership = db; o.accounts = accounts }
}
func membershipError(w http.ResponseWriter, err error) {
	var q *store.QuotaError
	if errors.As(err, &q) {
		writeJSON(w, 429, map[string]any{"error": q.Error(), "quota": q})
		return
	}
	if errors.Is(err, store.ErrAccess) {
		writeJSON(w, 403, map[string]string{"error": "账号无权执行此操作。"})
		return
	}
	writeJSON(w, 503, map[string]string{"error": "权益服务暂不可用，请稍后重试。"})
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func registerMembership(mux *http.ServeMux, o handlerOptions) {
	if o.membership == nil || o.accounts == nil {
		return
	}
	db := o.membership
	admin := func(w http.ResponseWriter, r *http.Request) bool {
		a, err := db.Access(auth.UserID(r.Context()))
		if err != nil || a.Role != "admin" || a.Frozen {
			membershipError(w, store.ErrAccess)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /api/membership", func(w http.ResponseWriter, r *http.Request) {
		u := auth.CurrentUser(r.Context())
		m, err := db.Membership(u.ID, u.Role == "guest", time.Now())
		if err != nil {
			membershipError(w, err)
			return
		}
		writeJSON(w, 200, m)
	})
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		if !admin(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(adminPage))
	})
	mux.HandleFunc("GET /api/admin/overview", func(w http.ResponseWriter, r *http.Request) {
		if !admin(w, r) {
			return
		}
		users := o.accounts.Users()
		registered := 0
		// Include pre-existing accounts that have never opened the workbench.
		for _, u := range users {
			if u.Role != "guest" {
				registered++
			}
			if err := db.EnsureAccess(u.ID, time.Now()); err != nil {
				membershipError(w, err)
				return
			}
		}
		stats, err := db.AdminStats(time.Now())
		if err != nil {
			membershipError(w, err)
			return
		}
		stats["registered"] = registered
		lists, err := db.AdminLists()
		if err != nil {
			membershipError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"stats": stats, "lists": lists, "users": users})
	})
	mux.HandleFunc("GET /api/admin/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !admin(w, r) {
			return
		}
		u, ok := o.accounts.UserByID(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		m, err := db.Membership(u.ID, u.Role == "guest", time.Now())
		if err != nil {
			membershipError(w, err)
			return
		}
		usage, err := db.AdminAccount(u.ID)
		if err != nil {
			membershipError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"user": u, "membership": m, "usage": usage})
	})
	mux.HandleFunc("POST /api/admin/change", func(w http.ResponseWriter, r *http.Request) {
		if !admin(w, r) {
			return
		}
		var c store.AdminChange
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		d.DisallowUnknownFields()
		if err := d.Decode(&c); err != nil {
			writeJSON(w, 400, map[string]string{"error": "请求格式无效。"})
			return
		}
		if c.Action != "plan" {
			if user, ok := o.accounts.UserByID(c.Target); !ok {
				writeJSON(w, 404, map[string]string{"error": "账号不存在。"})
				return
			} else {
				c.Guest = user.Role == "guest"
			}
		}
		if err := db.AdminChange(auth.UserID(r.Context()), c, time.Now()); err != nil {
			membershipError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
}
func membershipGuard(next http.Handler, db *store.SQLite) http.Handler {
	if db == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := auth.UserID(r.Context()); id != "" {
			if err := db.TouchAccess(id, time.Now()); err != nil {
				membershipError(w, err)
				return
			}
			a, err := db.Access(id)
			if err != nil {
				membershipError(w, err)
				return
			}
			if a.Frozen && r.URL.Path != "/api/membership" {
				membershipError(w, store.ErrAccess)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
