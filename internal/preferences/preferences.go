package preferences

import "errors"

type Settings struct {
	FontSize       int    `json:"font_size"`
	SendKey        string `json:"send_key"`
	ContextEnabled bool   `json:"context_enabled"`
	RecentTurns    int    `json:"recent_turns"`
}

var ErrInvalid = errors.New("字号须为16、18或20；发送方式须为enter或ctrl_enter；近期对话轮数须为1至12")

func Default() Settings {
	return Settings{FontSize: 18, SendKey: "ctrl_enter", ContextEnabled: true, RecentTurns: 6}
}
func (s Settings) Validate() error {
	if (s.FontSize != 16 && s.FontSize != 18 && s.FontSize != 20) || (s.SendKey != "enter" && s.SendKey != "ctrl_enter") || s.RecentTurns < 1 || s.RecentTurns > 12 {
		return ErrInvalid
	}
	return nil
}

type Repository interface {
	Preferences(owner string) (Settings, error)
	SavePreferences(owner string, settings Settings) error
}
