package httpapi

import (
	"encoding/json"
	"net/http"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/webresearch"
)

type WebRepository interface {
	WebEnabled(owner string) (bool, error)
	SaveWebEnabled(owner string, enabled bool) error
	SourceCredibility(owner, domain string) (float64, error)
	ReviewSource(owner, domain, sourceURL, verdict string) (float64, error)
}

func WithWebResearch(client *webresearch.Client, repo WebRepository) HandlerOption {
	return func(o *handlerOptions) { o.webClient, o.webRepo = client, repo }
}

func registerWebRoutes(mux *http.ServeMux, o handlerOptions) {
	if o.webRepo == nil {
		return
	}
	mux.HandleFunc("GET /api/web/settings", func(w http.ResponseWriter, r *http.Request) {
		enabled, err := o.webRepo.WebEnabled(auth.UserID(r.Context()))
		if err != nil {
			http.Error(w, "联网设置读取失败", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"enabled": enabled, "available": o.webClient != nil && o.webClient.Available()})
	})
	mux.HandleFunc("PUT /api/web/settings", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || input.Enabled == nil {
			http.Error(w, "请提供联网设置", 400)
			return
		}
		if err := o.webRepo.SaveWebEnabled(auth.UserID(r.Context()), *input.Enabled); err != nil {
			http.Error(w, "联网设置保存失败", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"enabled": *input.Enabled, "available": o.webClient != nil && o.webClient.Available()})
	})
}
