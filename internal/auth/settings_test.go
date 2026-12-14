package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountSettingsPersistenceRotationAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	m, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u, first, err := m.login("admin", "123456", "")
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := m.login("admin", "123456", "")
	if err != nil {
		t.Fatal(err)
	}
	_, guest, err := m.guest("")
	if err != nil {
		t.Fatal(err)
	}
	nick, err := m.updateNickname(first, " 小林 ")
	if err != nil || nick.ID != u.ID || nick.Username != "admin" || nick.Nickname != "小林" {
		t.Fatal(nick, err)
	}
	if _, err := m.updateNickname(first, "坏\n昵称"); err == nil {
		t.Fatal("control characters accepted")
	}
	if _, err := m.updateNickname(guest, "越权"); err == nil {
		t.Fatal("guest profile accepted")
	}
	if _, _, err := m.changePassword(first, "incorrect", "next-password"); err == nil {
		t.Fatal("wrong current password accepted")
	}
	// A failed auth-file commit must preserve the password and every session.
	m.path = filepath.Join(t.TempDir(), "missing", "auth.json")
	if _, err := m.updateNickname(first, "不应保存"); err == nil {
		t.Fatal("profile save should fail")
	}
	if _, _, err := m.changePassword(first, "123456", "next-password"); err == nil {
		t.Fatal("password save should fail")
	}
	if m.Current(first) == nil || m.Current(second) == nil || m.Current(first).Nickname != "小林" {
		t.Fatal("failed save changed sessions/profile")
	}
	m.path = path
	updated, rotated, err := m.changePassword(first, "123456", "next-password")
	if err != nil || updated.ID != u.ID || updated.Nickname != "小林" {
		t.Fatal(updated, err)
	}
	if m.Current(first) != nil || m.Current(second) != nil || m.Current(rotated) == nil || m.Current(guest) == nil {
		t.Fatal("wrong session invalidation")
	}
	m, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if m.Current(rotated) == nil || m.Current(rotated).Nickname != "小林" {
		t.Fatal("settings lost after restart")
	}
	if _, _, err := m.login("admin", "123456", ""); err == nil {
		t.Fatal("old password still accepted")
	}
	if _, _, err := m.login("admin", "next-password", ""); err != nil {
		t.Fatal("new password login failed", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"123456", "next-password", rotated} {
		if strings.Contains(string(data), secret) {
			t.Fatal("plaintext credential stored")
		}
	}
}

func TestAccountSettingsHTTPProtectionAndCookieRotation(t *testing.T) {
	m, err := Open(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := m.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	request := func(method, path, body string, c *http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if c != nil {
			r.AddCookie(c)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/api/auth/profile", "/api/auth/password"} {
		method := "PATCH"
		if strings.HasSuffix(path, "password") {
			method = "POST"
		}
		if w := request(method, path, `{}`, nil, ""); w.Code != 401 {
			t.Fatal("unauthenticated mutation", w.Code)
		}
	}
	login := request("POST", "/api/auth/login", `{"username":"admin","password":"123456"}`, nil, "")
	if login.Code != 200 {
		t.Fatal(login.Body)
	}
	cookie := login.Result().Cookies()[0]
	if w := request("PATCH", "/api/auth/profile", `{"nickname":"小林"}`, cookie, "https://evil.example"); w.Code != 403 {
		t.Fatal("cross-site profile update", w.Code)
	}
	if w := request("PATCH", "/api/auth/profile", `{"nickname":"小林","id":"other"}`, cookie, ""); w.Code != 400 {
		t.Fatal("unexpected fields accepted", w.Code)
	}
	w := request("PATCH", "/api/auth/profile", `{"nickname":"小林"}`, cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"username":"admin"`) || !strings.Contains(w.Body.String(), `"nickname":"小林"`) {
		t.Fatal(w.Code, w.Body)
	}
	if w := request("POST", "/api/auth/password", `{"current_password":"wrong","new_password":"next-password"}`, cookie, ""); w.Code != 403 {
		t.Fatal("wrong old password", w.Code)
	}
	if w := request("POST", "/api/auth/password", `{"current_password":"123456","new_password":"x"}`, cookie, ""); w.Code != 400 {
		t.Fatal("invalid new password", w.Code)
	}
	w = request("POST", "/api/auth/password", `{"current_password":"123456","new_password":"next-password"}`, cookie, "")
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatal(w.Code, w.Body)
	}
	fresh := w.Result().Cookies()[0]
	if fresh.Value == cookie.Value || !fresh.HttpOnly || fresh.SameSite != http.SameSiteLaxMode {
		t.Fatal("cookie not rotated securely")
	}
	var result struct {
		User User `json:"user"`
	}
	json.Unmarshal(w.Body.Bytes(), &result)
	if result.User.ID != m.AdminID {
		t.Fatal("password change replaced owner")
	}
	if w := request("GET", "/api/preferences", "", cookie, ""); w.Code != 401 {
		t.Fatal("stale session accepted")
	}
	if w := request("GET", "/api/preferences", "", fresh, ""); w.Code != 204 {
		t.Fatal("current session lost")
	}
	guest := request("POST", "/api/auth/guest", "", nil, "").Result().Cookies()[0]
	if w := request("POST", "/api/auth/password", `{}`, guest, ""); w.Code != 403 {
		t.Fatal("guest password route", w.Code)
	}
}
