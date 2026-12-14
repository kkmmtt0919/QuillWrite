package store

import (
	"database/sql"
	"errors"

	"writing-workbench/internal/preferences"
)

func (s *SQLite) Preferences(owner string) (preferences.Settings, error) {
	result := preferences.Default()
	if owner == "" {
		return result, preferences.ErrInvalid
	}
	err := s.db.QueryRow(`SELECT font_size,send_key,context_enabled,recent_turns FROM user_preferences WHERE owner_id=?`, owner).Scan(&result.FontSize, &result.SendKey, &result.ContextEnabled, &result.RecentTurns)
	if errors.Is(err, sql.ErrNoRows) {
		return preferences.Default(), nil
	}
	return result, err
}
func (s *SQLite) SavePreferences(owner string, p preferences.Settings) error {
	if owner == "" {
		return preferences.ErrInvalid
	}
	if err := p.Validate(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO user_preferences(owner_id,font_size,send_key,context_enabled,recent_turns) VALUES(?,?,?,?,?) ON CONFLICT(owner_id) DO UPDATE SET font_size=excluded.font_size,send_key=excluded.send_key,context_enabled=excluded.context_enabled,recent_turns=excluded.recent_turns`, owner, p.FontSize, p.SendKey, p.ContextEnabled, p.RecentTurns)
	return err
}
