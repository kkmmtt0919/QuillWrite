package auth

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const cookieName = "quill_session"

func requestToken(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}
func sessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	c := &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionLifetime.Seconds()), Expires: time.Now().Add(sessionLifetime)}
	if token == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, c)
}
func sameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return err == nil && u.Scheme == scheme && strings.EqualFold(u.Host, r.Host)
}

// Handler authenticates every private API, including material parsing. Identity
// is derived exclusively from the server session, never request JSON or IDs.
func (m *Manager) Handler(next http.Handler) http.Handler {
	authRoutes := http.NewServeMux()
	m.registerAccountSettings(authRoutes)
	writeUser := func(w http.ResponseWriter, user *User) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"user": user})
	}
	authRoutes.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) { writeUser(w, m.Current(requestToken(r))) })
	authRoutes.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if err := m.logout(requestToken(r)); err != nil {
			http.Error(w, "退出保存失败，请重试。", 500)
			return
		}
		sessionCookie(w, r, "")
		w.WriteHeader(204)
	})
	for _, action := range []string{"guest", "register", "login"} {
		authRoutes.HandleFunc("POST /api/auth/"+action, func(w http.ResponseWriter, r *http.Request) {
			ip, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				ip = r.RemoteAddr
			}
			if !m.allow(ip) {
				w.Header().Set("Retry-After", "600")
				http.Error(w, "身份操作过于频繁，请稍后重试。", 429)
				return
			}
			var input struct {
				Username string `json:"username"`
				Password string `json:"password"`
			}
			if action != "guest" {
				if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
					http.Error(w, "请填写用户名和密码。", 400)
					return
				}
			}
			var user User
			var token string
			switch action {
			case "guest":
				user, token, err = m.guest(requestToken(r))
			case "register":
				user, token, err = m.register(input.Username, input.Password, requestToken(r))
			case "login":
				user, token, err = m.login(input.Username, input.Password, requestToken(r))
			}
			if err != nil {
				var f *failure
				if errors.As(err, &f) {
					http.Error(w, f.message, f.status)
				} else {
					http.Error(w, "账号状态保存失败，请重试。", 500)
				}
				return
			}
			sessionCookie(w, r, token)
			writeUser(w, &user)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/admin" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" && r.Method != "HEAD" && !sameOrigin(r) {
			http.Error(w, "不允许跨站提交。", 403)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/auth/") {
			authRoutes.ServeHTTP(w, r)
			return
		}
		user := m.Current(requestToken(r))
		if user == nil {
			http.Error(w, "请先登录或选择游客身份。", 401)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), *user)))
	})
}
