package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const sessionLifetime = 7 * 24 * time.Hour
const passwordIterations = 600000

type User struct {
	RegisteredAt int64  `json:"registered_at,omitempty"`
	Nickname     string `json:"nickname,omitempty"`
	ID           string `json:"id"`
	Username     string `json:"username"`
	Role         string `json:"role"`
}

// Users returns public account identities for administration. Credentials stay private.
func (m *Manager) Users() []User {
	m.mu.Lock()
	defer m.mu.Unlock()
	users := make([]User, 0, len(m.data.Users))
	for _, a := range m.data.Users {
		users = append(users, a.User)
	}
	return users
}

func (m *Manager) UserByID(id string) (User, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.data.Users[id]
	return a.User, ok
}

type account struct {
	User
	Salt         string `json:"salt,omitempty"`
	PasswordHash string `json:"password_hash,omitempty"`
}
type session struct {
	UserID  string    `json:"user_id"`
	Expires time.Time `json:"expires"`
}
type state struct {
	Users    map[string]account `json:"users"`
	Sessions map[string]session `json:"sessions"`
}
type attempt struct {
	Count int
	Until time.Time
}
type Manager struct {
	mu               sync.Mutex
	path             string
	data             state
	attempts         map[string]attempt
	AdminID          string
	directoryVersion uint64
}

// DirectorySnapshot contains public identities only. The version changes when
// account details change, including registration and nickname edits.
func (m *Manager) DirectorySnapshot() (uint64, []User) {
	m.mu.Lock()
	defer m.mu.Unlock()
	users := make([]User, 0, len(m.data.Users))
	for _, a := range m.data.Users {
		users = append(users, a.User)
	}
	return m.directoryVersion, users
}
func (m *Manager) DirectoryVersion() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.directoryVersion
}

type failure struct {
	message string
	status  int
}

func (e *failure) Error() string            { return e.message }
func fail(status int, message string) error { return &failure{message, status} }

// Open creates the requested ordinary test account only on first startup.
// Neither passwords nor bearer session tokens are written in plaintext.
func Open(path string) (*Manager, error) {
	m := &Manager{path: path, attempts: map[string]attempt{}}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		id, err := randomToken(16)
		if err != nil {
			return nil, err
		}
		a, err := makeAccount(User{ID: id, Username: "admin", Role: "user", RegisteredAt: time.Now().Unix()}, "123456")
		if err != nil {
			return nil, err
		}
		if err := m.commit(state{Users: map[string]account{id: a}, Sessions: map[string]session{}}); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if err := json.Unmarshal(data, &m.data); err != nil {
		return nil, err
	}
	if m.data.Users == nil || m.data.Sessions == nil {
		return nil, errors.New("账号文件不完整")
	}
	for _, a := range m.data.Users {
		if a.Username == "admin" && a.Role == "user" {
			m.AdminID = a.ID
		}
	}
	if m.AdminID == "" {
		return nil, errors.New("账号文件缺少测试账号，拒绝重新分配历史数据")
	}
	return m, nil
}
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func makeAccount(user User, password string) (account, error) {
	salt, err := randomToken(16)
	if err != nil {
		return account{}, err
	}
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), passwordIterations, 32)
	return account{User: user, Salt: salt, PasswordHash: base64.RawURLEncoding.EncodeToString(key)}, err
}
func matches(a account, password string) bool {
	key, err := pbkdf2.Key(sha256.New, password, []byte(a.Salt), passwordIterations, 32)
	if err != nil {
		return false
	}
	expected, err := base64.RawURLEncoding.DecodeString(a.PasswordHash)
	return err == nil && subtle.ConstantTimeCompare(key, expected) == 1
}
func (m *Manager) commit(next state) error {
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(m.path+".tmp", data, 0600); err != nil {
		return err
	}
	if err := os.Rename(m.path+".tmp", m.path); err != nil {
		return err
	}
	if !maps.Equal(m.data.Users, next.Users) {
		m.directoryVersion++
	}
	m.data = next
	return nil
}
func (m *Manager) copyState() state {
	return state{maps.Clone(m.data.Users), maps.Clone(m.data.Sessions)}
}
func (m *Manager) current(token string) *User {
	s, ok := m.data.Sessions[tokenKey(token)]
	if token == "" || !ok || !time.Now().Before(s.Expires) {
		return nil
	}
	a, ok := m.data.Users[s.UserID]
	if !ok {
		return nil
	}
	u := a.User
	return &u
}
func (m *Manager) Current(token string) *User {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current(token)
}
func (m *Manager) issue(next state, user User, oldToken string) (User, string, error) {
	token, err := randomToken(32)
	if err != nil {
		return User{}, "", err
	}
	delete(next.Sessions, tokenKey(oldToken))
	for key, s := range next.Sessions {
		if !time.Now().Before(s.Expires) {
			delete(next.Sessions, key)
		}
	}
	next.Sessions[tokenKey(token)] = session{user.ID, time.Now().Add(sessionLifetime)}
	if err := m.commit(next); err != nil {
		return User{}, "", err
	}
	return user, token, nil
}
func (m *Manager) guest(oldToken string) (User, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if user := m.current(oldToken); user != nil {
		if user.Role != "guest" {
			return User{}, "", fail(409, "请先退出当前账号。")
		}
		return m.issue(m.copyState(), *user, oldToken)
	}
	id, err := randomToken(16)
	if err != nil {
		return User{}, "", err
	}
	user := User{ID: id, Username: "游客", Role: "guest"}
	next := m.copyState()
	next.Users[id] = account{User: user}
	return m.issue(next, user, oldToken)
}
func validateCredentials(username, password string) error {
	if utf8.RuneCountInString(username) < 2 || utf8.RuneCountInString(username) > 32 {
		return fail(400, "用户名须为2至32个字母、数字、下划线或短横线。")
	}
	for _, r := range username {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return fail(400, "用户名仅支持字母、数字、下划线和短横线。")
		}
	}
	if utf8.RuneCountInString(password) < 6 || len(password) > 256 {
		return fail(400, "密码至少6个字符，且不超过256字节。")
	}
	return nil
}
func (m *Manager) register(username, password, oldToken string) (User, string, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if err := validateCredentials(username, password); err != nil {
		return User{}, "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.data.Users {
		if a.Role != "guest" && a.Username == username {
			return User{}, "", fail(409, "用户名已被使用。")
		}
	}
	var user User
	if current := m.current(oldToken); current != nil {
		if current.Role != "guest" {
			return User{}, "", fail(409, "请先退出当前账号再注册。")
		}
		user = *current
	} else {
		id, err := randomToken(16)
		if err != nil {
			return User{}, "", err
		}
		user.ID = id
	}
	user.Username = username
	user.Role = "user"
	user.RegisteredAt = time.Now().Unix()
	a, err := makeAccount(user, password)
	if err != nil {
		return User{}, "", err
	}
	next := m.copyState()
	next.Users[user.ID] = a
	return m.issue(next, user, oldToken)
}
func (m *Manager) login(username, password, oldToken string) (User, string, error) {
	if len(password) > 256 {
		return User{}, "", fail(401, "用户名或密码不正确。")
	}
	username = strings.ToLower(strings.TrimSpace(username))
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.data.Users[m.AdminID]
	found := false
	for _, candidate := range m.data.Users {
		if candidate.Role != "guest" && candidate.Username == username {
			a = candidate
			found = true
			break
		}
	}
	// Also derive a key for unknown accounts to avoid an obvious timing oracle.
	valid := matches(a, password)
	if !valid || !found {
		return User{}, "", fail(401, "用户名或密码不正确。")
	}
	return m.issue(m.copyState(), a.User, oldToken)
}
func (m *Manager) logout(token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data.Sessions[tokenKey(token)]; !ok {
		return nil
	}
	next := m.copyState()
	delete(next.Sessions, tokenKey(token))
	return m.commit(next)
}

// Limit costly authentication and account creation, without trusting forwarded IPs.
func (m *Manager) allow(ip string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for key, a := range m.attempts {
		if !now.Before(a.Until) {
			delete(m.attempts, key)
		}
	}
	a, ok := m.attempts[ip]
	if !ok {
		if len(m.attempts) >= 1024 {
			return false
		}
		a.Until = now.Add(10 * time.Minute)
	}
	if a.Count >= 20 {
		return false
	}
	a.Count++
	m.attempts[ip] = a
	return true
}

type contextKey struct{}

func WithUser(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, contextKey{}, user)
}
func UserID(ctx context.Context) string    { u, _ := ctx.Value(contextKey{}).(User); return u.ID }
func CurrentUser(ctx context.Context) User { u, _ := ctx.Value(contextKey{}).(User); return u }
