package auth

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
)

func (m *Manager) registerAccountSettings(mux *http.ServeMux) {
	reply := func(w http.ResponseWriter, r *http.Request, user User, token string, err error) {
		if err != nil {
			var f *failure
			if errors.As(err, &f) {
				http.Error(w, f.message, f.status)
			} else {
				http.Error(w, "账号设置保存失败，请重试。", 500)
			}
			return
		}
		if token != "" {
			sessionCookie(w, r, token)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"user": user})
	}
	mux.HandleFunc("PATCH /api/auth/profile", func(w http.ResponseWriter, r *http.Request) {
		if m.Current(requestToken(r)) == nil {
			http.Error(w, "请先登录。", 401)
			return
		}
		var in struct {
			Nickname *string `json:"nickname"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil || in.Nickname == nil {
			http.Error(w, "请提供昵称。", 400)
			return
		}
		user, err := m.updateNickname(requestToken(r), *in.Nickname)
		reply(w, r, user, "", err)
	})
	mux.HandleFunc("POST /api/auth/password", func(w http.ResponseWriter, r *http.Request) {
		user := m.Current(requestToken(r))
		if user == nil {
			http.Error(w, "请先登录。", 401)
			return
		}
		if user.Role == "guest" {
			http.Error(w, "游客请先注册账号。", 403)
			return
		}
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		if !m.allow(ip) {
			w.Header().Set("Retry-After", "600")
			http.Error(w, "身份操作过于频繁，请稍后重试。", 429)
			return
		}
		var in struct {
			Current string `json:"current_password"`
			New     string `json:"new_password"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			http.Error(w, "请填写当前密码和新密码。", 400)
			return
		}
		updated, token, err := m.changePassword(requestToken(r), in.Current, in.New)
		reply(w, r, updated, token, err)
	})
}
