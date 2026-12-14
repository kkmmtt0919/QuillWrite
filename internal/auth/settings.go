package auth

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func (m *Manager) updateNickname(token, nickname string) (User, error) {
	nickname = strings.TrimSpace(nickname)
	if utf8.RuneCountInString(nickname) > 32 || strings.IndexFunc(nickname, unicode.IsControl) >= 0 {
		return User{}, fail(422, "昵称最多32个字符，不能包含换行或控制字符。")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	user := m.current(token)
	if user == nil {
		return User{}, fail(401, "身份已过期，请重新登录。")
	}
	if user.Role == "guest" {
		return User{}, fail(403, "游客请先注册账号。")
	}
	next := m.copyState()
	a := next.Users[user.ID]
	a.Nickname = nickname
	next.Users[user.ID] = a
	if err := m.commit(next); err != nil {
		return User{}, err
	}
	return a.User, nil
}

// Changing a password rotates this session and invalidates this user's other
// sessions in the same atomic auth-file write. User IDs and all owned data stay.
func (m *Manager) changePassword(token, currentPassword, newPassword string) (User, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	user := m.current(token)
	if user == nil {
		return User{}, "", fail(401, "身份已过期，请重新登录。")
	}
	if user.Role == "guest" {
		return User{}, "", fail(403, "游客请先注册账号。")
	}
	a := m.data.Users[user.ID]
	if len(currentPassword) > 256 || !matches(a, currentPassword) {
		return User{}, "", fail(403, "当前密码不正确。")
	}
	if err := validateCredentials(a.Username, newPassword); err != nil {
		return User{}, "", err
	}
	if currentPassword == newPassword {
		return User{}, "", fail(400, "新密码应与当前密码不同。")
	}
	replacement, err := makeAccount(a.User, newPassword)
	if err != nil {
		return User{}, "", err
	}
	next := m.copyState()
	next.Users[user.ID] = replacement
	for key, s := range next.Sessions {
		if s.UserID == user.ID {
			delete(next.Sessions, key)
		}
	}
	return m.issue(next, a.User, token)
}
