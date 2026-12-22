package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/feedback"
	"writing-workbench/internal/materials"
	"writing-workbench/internal/memory"
	"writing-workbench/internal/model"
	"writing-workbench/internal/ocr"
	"writing-workbench/internal/preferences"
	"writing-workbench/internal/store"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

type MemorySnapshotSave func(map[string]writing.Run, int, map[string]writing.Conversation, int, string, memory.Change) error
type handlerOptions struct {
	membership     *store.SQLite
	accounts       *auth.Manager
	feedbackRepo   feedback.Repository
	materialRepo   materials.Repository
	ocrClient      *ocr.Client
	preferences    preferences.Repository
	webClient      *webresearch.Client
	webRepo        WebRepository
	memories       memory.Repository
	saveWithMemory MemorySnapshotSave
	applyChanges   func(store.Changes) error
}
type HandlerOption func(*handlerOptions)

func WithMaterials(repo materials.Repository, client *ocr.Client) HandlerOption {
	return func(o *handlerOptions) { o.materialRepo, o.ocrClient = repo, client }
}

func WithIncrementalSave(save func(store.Changes) error) HandlerOption {
	return func(o *handlerOptions) { o.applyChanges = save }
}

func WithLongTermMemory(repo memory.Repository, save MemorySnapshotSave) HandlerOption {
	return func(o *handlerOptions) { o.memories = repo; o.saveWithMemory = save }
}
func memoryError(w http.ResponseWriter, err error) {
	status := 500
	message := "长期记忆保存或读取失败，请重试。"
	if errors.Is(err, memory.ErrNotFound) {
		status = 404
		message = err.Error()
	}
	if errors.Is(err, memory.ErrInvalid) || errors.Is(err, memory.ErrLimit) {
		status = 422
		message = err.Error()
	}
	// A duplicate edited name is a user validation error, not a storage detail.
	if err.Error() == "同名记忆已存在，请编辑已有条目" {
		status = 409
		message = err.Error()
	}
	http.Error(w, message, status)
}
func registerMemoryRoutes(mux *http.ServeMux, o handlerOptions) {
	if o.memories == nil {
		return
	}
	mux.HandleFunc("GET /api/user-memory", func(w http.ResponseWriter, r *http.Request) {
		owner := auth.UserID(r.Context())
		entries, err := o.memories.ListMemories(owner)
		if err != nil {
			memoryError(w, err)
			return
		}
		enabled, err := o.memories.MemoryEnabled(owner)
		if err != nil {
			memoryError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"enabled": enabled, "entries": entries})
	})
	mux.HandleFunc("PATCH /api/user-memory/settings", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in); err != nil || in.Enabled == nil {
			http.Error(w, "请提供长期记忆使用开关。", 400)
			return
		}
		if err := o.memories.SetMemoryEnabled(auth.UserID(r.Context()), *in.Enabled); err != nil {
			memoryError(w, err)
			return
		}
		w.WriteHeader(204)
	})
	save := func(w http.ResponseWriter, r *http.Request, id string) {
		var in memory.Input
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
			http.Error(w, "请填写记忆名称和内容。", 400)
			return
		}
		entry, err := o.memories.ApplyMemory(auth.UserID(r.Context()), memory.Change{Action: "upsert", ID: id, Input: in})
		if err != nil {
			memoryError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if id == "" {
			w.WriteHeader(201)
		}
		json.NewEncoder(w).Encode(entry)
	}
	mux.HandleFunc("POST /api/user-memory", func(w http.ResponseWriter, r *http.Request) { save(w, r, "") })
	mux.HandleFunc("PATCH /api/user-memory/{id}", func(w http.ResponseWriter, r *http.Request) { save(w, r, r.PathValue("id")) })
	mux.HandleFunc("DELETE /api/user-memory/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, err := o.memories.ApplyMemory(auth.UserID(r.Context()), memory.Change{Action: "forget", IDs: []string{r.PathValue("id")}}); err != nil {
			memoryError(w, err)
			return
		}
		w.WriteHeader(204)
	})
}
func personalize(o handlerOptions, m model.Moonshot, owner, query, intent string) (model.Moonshot, error) {
	if o.memories == nil {
		return m, nil
	}
	enabled, err := o.memories.MemoryEnabled(owner)
	if err != nil {
		return m, err
	}
	if !enabled {
		return m.WithMemories(nil), nil
	}
	entries, err := o.memories.ListMemories(owner)
	if err != nil {
		return m, err
	}
	return m.WithMemories(memory.Select(entries, query, intent)), nil
}
