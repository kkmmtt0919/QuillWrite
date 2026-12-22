package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/feedback"
)

func WithFeedback(repo feedback.Repository) HandlerOption {
	return func(o *handlerOptions) { o.feedbackRepo = repo }
}

func registerFeedbackRoutes(mux *http.ServeMux, repo feedback.Repository) {
	if repo == nil {
		return
	}
	mux.HandleFunc("POST /api/feedback", func(w http.ResponseWriter, r *http.Request) {
		owner := auth.UserID(r.Context())
		if owner == "" {
			http.Error(w, "请先登录或选择游客身份。", http.StatusUnauthorized)
			return
		}
		var input feedback.Input
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			http.Error(w, "反馈格式无效，请检查描述。", http.StatusBadRequest)
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			http.Error(w, "反馈格式无效。", http.StatusBadRequest)
			return
		}
		input, err := input.Normalize()
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		entry, err := repo.SaveFeedback(owner, input)
		if errors.Is(err, feedback.ErrConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "反馈保存失败，输入已保留，请重试。", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]string{"id": entry.ID})
	})
}
