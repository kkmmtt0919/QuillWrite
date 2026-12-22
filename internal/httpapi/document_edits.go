package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

type documentPreview struct {
	owner, conversation, base, action, replacement string
	version                                        int
	selection                                      writing.Selection
	expires                                        time.Time
}

type documentTarget struct {
	BaseRunID string `json:"base_run_id"`
	Version   int    `json:"document_version"`
}

func documentVersion(run writing.Run) int {
	if run.DocumentVersion < 1 {
		return 1
	}
	return run.DocumentVersion
}

func registerDocumentEdits(mux *http.ServeMux, mu *measuredMutex, runs map[string]writing.Run,
	conversations map[string]writing.Conversation, nextID *int, moonshot model.Moonshot,
	busy func(string) bool, appendMessage func(string, string, string, string, string, int) string,
	finishReply func(string, string, writing.Run), persist func(string, string, []string, ...string) error, membership *store.SQLite) {
	previews := map[string]documentPreview{} // Protected by mu. Previews are deliberately temporary.
	prune := func() {
		now := time.Now()
		for id, p := range previews {
			if !now.Before(p.expires) {
				delete(previews, id)
			}
		}
		if len(previews) >= 128 {
			var oldest string
			var expiry time.Time
			for id, p := range previews {
				if oldest == "" || p.expires.Before(expiry) {
					oldest, expiry = id, p.expires
				}
			}
			delete(previews, oldest)
		}
	}
	// All helpers below that access shared state are called with mu held.
	target := func(r *http.Request, t documentTarget) (writing.Run, int, string) {
		cid, owner := r.PathValue("id"), auth.UserID(r.Context())
		c, ok := conversations[cid]
		if !ok || owner == "" || c.OwnerID != owner {
			return writing.Run{}, 404, "对话不存在。"
		}
		run, ok := runs[t.BaseRunID]
		if !ok || run.OwnerID != owner || run.ConversationID != cid {
			return writing.Run{}, 404, "稿件不存在。"
		}
		if c.ActiveRunID != run.ID || run.Status != "completed" || run.Intent == "chat" ||
			strings.TrimSpace(run.Result) == "" || t.Version != documentVersion(run) || busy(cid) {
			return writing.Run{}, 409, "当前稿件或版本已变化，请重新选择。"
		}
		return run, 0, ""
	}
	// Repeated acceptance must return the same version even after a lost response.
	previous := func(cid, owner, op, hash string) (writing.Run, bool, bool) {
		c := conversations[cid]
		if c.OwnerID != owner || owner == "" {
			return writing.Run{}, false, false
		}
		for _, message := range c.Messages {
			run, ok := runs[message.RunID]
			if !ok || run.OwnerID != owner || run.ConversationID != cid || run.DocumentChange == nil {
				continue
			}
			change := run.DocumentChange
			if change.OperationID == op {
				return run, true, change.RequestHash == hash
			}
		}
		return writing.Run{}, false, false
	}
	respond := func(w http.ResponseWriter, run writing.Run) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"run_id": run.ID, "document_version": documentVersion(run)})
	}
	saveVersion := func(w http.ResponseWriter, base, contentRun writing.Run, text, label string, change writing.DocumentChange) {
		cid := base.ConversationID
		before := conversations[cid]
		id := fmt.Sprint(*nextID)
		*nextID++
		run := writing.CloneRun(contentRun)
		run.ID, run.TaskID, run.ParentRunID = id, base.TaskID, base.ID
		if run.TaskID == "" {
			run.TaskID = base.ID
		}
		run.DocumentVersion = documentVersion(base) + 1
		run.Action, run.Status, run.Phase, run.Result = change.Kind, "completed", "done", text
		run.RequestHash, run.RequestInput, run.RetryInput = "", nil, nil
		run.DocumentChange = &change
		userID := appendMessage(cid, "user", label, "action", id, 0)
		run.ReplyMessageID = appendMessage(cid, "assistant", text, "reply", id, 0)
		run.CitationWarnings = nil
		if len(run.Evidence) > 0 {
			run.CitationWarnings = writing.DocumentCitationWarnings(run, text)
		}
		run.CitationWarnings = append(run.CitationWarnings, webresearch.ApplyCitations(run.Research, text)...)
		runs[id] = run
		finishReply(cid, run.ReplyMessageID, run)
		if err := persist("document_"+change.Kind, cid, []string{id}, userID, run.ReplyMessageID); err != nil {
			delete(runs, id)
			*nextID--
			conversations[cid] = before
			http.Error(w, "版本保存失败，当前稿件未改变。", 500)
			return
		}
		respond(w, run)
	}
	decode := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(v); err != nil {
			http.Error(w, "请求格式无效。", 400)
			return false
		}
		return true
	}
	mux.HandleFunc("POST /api/conversations/{id}/document-edits/preview", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			documentTarget
			Selection writing.Selection `json:"selection"`
			Action    string            `json:"action"`
		}
		if !decode(w, r, &input) {
			return
		}
		if input.Action != "polish" && input.Action != "shorten" && input.Action != "expand" && input.Action != "rephrase" {
			http.Error(w, "修改方式无效。", 422)
			return
		}
		mu.Lock()
		base, status, message := target(r, input.documentTarget)
		if status == 0 {
			base = writing.CloneRun(base)
		}
		mu.Unlock()
		if status != 0 {
			http.Error(w, message, status)
			return
		}
		if err := writing.ValidateSelection(base.Result, input.Selection); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		meter, err := newOutputMeter(membership, auth.CurrentUser(r.Context()))
		if err != nil {
			quotaHTTP(w, err)
			return
		}
		defer meter.settle()
		runes := []rune(base.Result)
		start, end := input.Selection.Start-300, input.Selection.End+300
		if start < 0 {
			start = 0
		}
		if end > len(runes) {
			end = len(runes)
		}
		replacement, err := trackedModel(moonshot, membership, auth.UserID(r.Context()), nil, nil).WithExecution(r.Context(), nil).SuggestSelection(input.Action,
			string(runes[start:input.Selection.Start]), input.Selection.Text, string(runes[input.Selection.End:end]),
			writing.SelectionReferences(base, input.Selection))
		if err != nil {
			http.Error(w, "修改建议生成失败，请重试。", 502)
			return
		}
		if _, err = writing.ReplaceSelection(base, input.Selection, replacement); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		if meter != nil {
			replacement, _, err = meter.replacement(replacement)
			if err != nil {
				quotaHTTP(w, err)
				return
			}
		}
		var random [24]byte
		if _, err := rand.Read(random[:]); err != nil {
			http.Error(w, "无法创建修改建议。", 500)
			return
		}
		id := hex.EncodeToString(random[:])
		mu.Lock()
		if _, status, message = target(r, input.documentTarget); status != 0 {
			mu.Unlock()
			http.Error(w, message, status)
			return
		}
		prune()
		previews[id] = documentPreview{owner: base.OwnerID, conversation: base.ConversationID, base: base.ID,
			version: input.Version, action: input.Action, selection: input.Selection, replacement: replacement,
			expires: time.Now().Add(15 * time.Minute)}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"preview_id": id, "original": input.Selection.Text, "replacement": replacement})
	})
	mux.HandleFunc("POST /api/conversations/{id}/document-edits/accept", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			PreviewID string `json:"preview_id"`
		}
		if !decode(w, r, &input) {
			return
		}
		cid, owner := r.PathValue("id"), auth.UserID(r.Context())
		mu.Lock()
		defer mu.Unlock()
		if c, ok := conversations[cid]; !ok || owner == "" || c.OwnerID != owner {
			http.Error(w, "对话不存在。", 404)
			return
		}
		op := "preview:" + input.PreviewID
		if run, found, same := previous(cid, owner, op, input.PreviewID); found && same {
			respond(w, run)
			return
		}
		p, ok := previews[input.PreviewID]
		if !ok || p.owner != owner || p.conversation != cid || !time.Now().Before(p.expires) {
			http.Error(w, "修改建议已过期，请重新生成。", 409)
			return
		}
		base, status, message := target(r, documentTarget{p.base, p.version})
		if status != 0 {
			http.Error(w, message, status)
			return
		}
		text, err := writing.ReplaceSelection(base, p.selection, p.replacement)
		if err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		change := writing.DocumentChange{Kind: "selection_edit", OperationID: op, RequestHash: input.PreviewID,
			SourceRunID: base.ID, Start: p.selection.Start, End: p.selection.End}
		labels := map[string]string{"polish": "润色这段", "shorten": "缩短选段", "expand": "扩写选段", "rephrase": "换种说法"}
		saveVersion(w, base, base, text, "接受修改 · "+labels[p.action], change)
	})
	mux.HandleFunc("POST /api/conversations/{id}/document-edits/restore", func(w http.ResponseWriter, r *http.Request) {
		if membership != nil {
			u := auth.CurrentUser(r.Context())
			m, err := membership.Membership(u.ID, u.Role == "guest", time.Now())
			if err != nil {
				quotaHTTP(w, err)
				return
			}
			if m.Plan == "guest" {
				writeJSON(w, 403, map[string]string{"error": "注册后可恢复历史版本。"})
				return
			}
		}
		var input struct {
			documentTarget
			SourceRunID string `json:"source_run_id"`
			OperationID string `json:"operation_id"`
		}
		if !decode(w, r, &input) {
			return
		}
		if !clientIDPattern.MatchString(input.OperationID) {
			http.Error(w, "操作标识无效。", 422)
			return
		}
		cid, owner := r.PathValue("id"), auth.UserID(r.Context())
		data, _ := json.Marshal(input.documentTarget)
		sum := sha256.Sum256(append(data, []byte(input.SourceRunID)...))
		hash, op := hex.EncodeToString(sum[:]), "restore:"+input.OperationID
		mu.Lock()
		defer mu.Unlock()
		if c, ok := conversations[cid]; !ok || owner == "" || c.OwnerID != owner {
			http.Error(w, "对话不存在。", 404)
			return
		}
		if run, found, same := previous(cid, owner, op, hash); found {
			if same {
				respond(w, run)
			} else {
				http.Error(w, "操作标识已用于其他版本。", 409)
			}
			return
		}
		base, status, message := target(r, input.documentTarget)
		if status != 0 {
			http.Error(w, message, status)
			return
		}
		// Only ancestors of the active document can be restored.
		ancestor, found := writing.Run{}, false
		seen := map[string]bool{base.ID: true}
		for id := base.ParentRunID; id != "" && !seen[id]; {
			seen[id] = true
			run, ok := runs[id]
			if !ok || run.OwnerID != owner || run.ConversationID != cid {
				break
			}
			if id == input.SourceRunID && run.Status == "completed" && run.Intent != "chat" && strings.TrimSpace(run.Result) != "" {
				ancestor, found = run, true
				break
			}
			id = run.ParentRunID
		}
		if !found {
			http.Error(w, "找不到可恢复的历史稿件。", 404)
			return
		}
		change := writing.DocumentChange{Kind: "restore", OperationID: op, RequestHash: hash, SourceRunID: ancestor.ID}
		saveVersion(w, base, ancestor, ancestor.Result, "恢复历史版本", change)
	})
}
