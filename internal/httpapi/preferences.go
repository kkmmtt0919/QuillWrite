package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/preferences"
)

func WithPreferences(repo preferences.Repository) HandlerOption {
	return func(o *handlerOptions) { o.preferences = repo }
}
func registerPreferenceRoutes(mux *http.ServeMux, o handlerOptions) {
	if o.preferences == nil {
		return
	}
	mux.HandleFunc("GET /api/preferences", func(w http.ResponseWriter, r *http.Request) {
		p, err := o.preferences.Preferences(auth.UserID(r.Context()))
		if err != nil {
			http.Error(w, "设置读取失败，请重试。", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p)
	})
	mux.HandleFunc("PUT /api/preferences", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			FontSize       int    `json:"font_size"`
			SendKey        string `json:"send_key"`
			ContextEnabled *bool  `json:"context_enabled"`
			RecentTurns    int    `json:"recent_turns"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil || in.ContextEnabled == nil {
			http.Error(w, "请提供完整的设置。", 400)
			return
		}
		p := preferences.Settings{FontSize: in.FontSize, SendKey: in.SendKey, ContextEnabled: *in.ContextEnabled, RecentTurns: in.RecentTurns}
		if err := o.preferences.SavePreferences(auth.UserID(r.Context()), p); err != nil {
			if errors.Is(err, preferences.ErrInvalid) {
				http.Error(w, err.Error(), 422)
			} else {
				http.Error(w, "设置保存失败，请重试。", 500)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p)
	})
}
