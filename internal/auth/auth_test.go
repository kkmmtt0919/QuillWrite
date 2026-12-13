package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdentityLifecycleAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	m, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	guest, token, err := m.guest("")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := m.guest("")
	if err != nil || other.ID == guest.ID {
		t.Fatal("guests share identity", err)
	}
	user, registered, err := m.register("Writer", "secret1", token)
	if err != nil || user.ID != guest.ID || user.Role != "user" || user.Username != "writer" {
		t.Fatal(user, err)
	}
	if m.Current(token) != nil {
		t.Fatal("old guest token still works")
	}
	admin, adminToken, err := m.login("admin", "123456", registered)
	if err != nil || admin.ID != m.AdminID || admin.Role != "user" {
		t.Fatal(admin, err)
	}
	if m.Current(registered) != nil {
		t.Fatal("old account session still works")
	}
	if _, _, err := m.login("admin", "wrong", ""); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, _, err := m.login("nonexistent", "123456", ""); err == nil {
		t.Fatal("unknown account accepted")
	}
	if _, _, err := m.register("ADMIN", "different", ""); err == nil {
		t.Fatal("duplicate case-insensitive username accepted")
	}
	if _, _, err := m.register("x", "123", ""); err == nil {
		t.Fatal("invalid credentials accepted")
	}
	restored, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if current := restored.Current(adminToken); current == nil || current.ID != admin.ID {
		t.Fatal("login lost after restart")
	}
	if _, _, err := restored.login("WRITER", "secret1", ""); err != nil {
		t.Fatal("registration lost", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"123456", "secret1", adminToken, registered, token} {
		if strings.Contains(string(data), secret) {
			t.Fatal("plaintext credential stored")
		}
	}
	if err := restored.logout(adminToken); err != nil {
		t.Fatal(err)
	}
	restored, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Current(adminToken) != nil {
		t.Fatal("logout not persisted")
	}
}

func TestFailureDoesNotChangeIdentity(t *testing.T) {
	m, err := Open(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	u, token, err := m.guest("")
	if err != nil {
		t.Fatal(err)
	}
	m.path = filepath.Join(t.TempDir(), "missing", "auth.json")
	if _, _, err := m.register("writer", "secret1", token); err == nil {
		t.Fatal("save should fail")
	}
	if current := m.Current(token); current == nil || current.ID != u.ID || current.Role != "guest" {
		t.Fatal("failed save changed identity")
	}
	if err := m.logout(token); err == nil {
		t.Fatal("logout save should fail")
	}
	if m.Current(token) == nil {
		t.Fatal("failed logout removed session")
	}
	m.data.Sessions[tokenKey(token)] = session{u.ID, time.Now().Add(-time.Second)}
	if m.Current(token) != nil {
		t.Fatal("expired session accepted")
	}
}

func TestAuthHTTPBoundaries(t *testing.T) {
	m, err := Open(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := m.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(UserID(r.Context()))) }))
	request := func(method, path, body string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "/api/conversations", "", nil, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request("POST", "/api/materials/parse", "", nil, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request("POST", "/api/auth/guest", "", nil, "https://evil.example"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := request("POST", "/api/auth/login", `{"user_id":"`+m.AdminID+`"}`, nil, ""); w.Code != 401 {
		t.Fatal("user ID login allowed", w.Code)
	}
	w := request("POST", "/api/auth/guest", "", nil, "http://example.com")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge <= 0 {
		t.Fatal("cookie settings", c)
	}
	var reply struct {
		User User `json:"user"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	w = request("GET", "/api/conversations", "", c, "")
	if w.Code != 200 || w.Body.String() != reply.User.ID || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body)
	}
	if w := request("POST", "/api/auth/logout", "", c, ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w := request("GET", "/api/conversations", "", c, ""); w.Code != 401 {
		t.Fatal("logged-out cookie accepted")
	}
	if w := request("GET", "/api/auth/session", "", nil, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"user":null`) {
		t.Fatal(w.Code, w.Body)
	}
	if w := request("GET", "/health", "", nil, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	secure := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "https://example.com/api/auth/guest", nil)
	h.ServeHTTP(secure, r)
	if !secure.Result().Cookies()[0].Secure {
		t.Fatal("HTTPS session cookie is not secure")
	}
	for i := 0; i < 20; i++ {
		if !m.allow("another-IP") {
			t.Fatal("limit reached too early")
		}
	}
	if m.allow("another-IP") {
		t.Fatal("authentication limit missing")
	}
}
