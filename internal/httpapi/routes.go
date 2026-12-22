package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"writing-workbench/internal/auth"
	intentrules "writing-workbench/internal/intent"
	"writing-workbench/internal/materials"
	"writing-workbench/internal/memory"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

var errMaterialTotal = errors.New("文件合计不能超过 50 MiB")

func materialReferenceStatus(err error) int {
	if errors.Is(err, errMaterialTotal) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusNotFound
}

func NewHandler(runs map[string]writing.Run, nextID int, moonshot model.Moonshot, save func(map[string]writing.Run, int) error) http.Handler {
	return NewConversationHandler(runs, nextID, map[string]writing.Conversation{}, 1, moonshot, func(r map[string]writing.Run, n int, _ map[string]writing.Conversation, _ int) error {
		return save(r, n)
	})
}

func NewConversationHandler(runs map[string]writing.Run, nextID int, conversations map[string]writing.Conversation, nextConversationID int, moonshot model.Moonshot, saveAll func(map[string]writing.Run, int, map[string]writing.Conversation, int) error, opts ...HandlerOption) http.Handler {
	var options handlerOptions
	for _, opt := range opts {
		opt(&options)
	}

	var mu measuredMutex
	streams := map[string]*messageStream{}
	executions := map[string]*runExecution{}
	// Call while mu is held.
	isCurrent := func(a *acceptedMessage) bool {
		return a == nil || executions[a.RunID] == a.Execution
	}
	mux := http.NewServeMux()
	registerMembership(mux, options)
	registerMemoryRoutes(mux, options)
	registerPreferenceRoutes(mux, options)
	registerFeedbackRoutes(mux, options.feedbackRepo)
	registerWebRoutes(mux, options)
	if options.materialRepo == nil {
		options.materialRepo = materials.NewMemoryRepository()
	}
	processor := &materialProcessor{repo: options.materialRepo, ocr: options.ocrClient, membership: options.membership}
	processor.guard = func(owner, cid string, save func() error) error {
		mu.Lock()
		defer mu.Unlock()
		c, ok := conversations[cid]
		if !ok || c.OwnerID != owner {
			return materials.ErrReference
		}
		return save()
	}
	mux.HandleFunc("POST /api/materials/parse", func(w http.ResponseWriter, r *http.Request) {
		u := auth.CurrentUser(r.Context())
		// Text chunks carry pasted input and do not invoke file parsing.
		if r.URL.Query().Get("text_part") != "1" {
			if err := checkFiles(options.membership, u, 1); err != nil {
				quotaHTTP(w, err)
				return
			}
		}
		if r.URL.Query().Get("references") != "1" {
			processor.serve(w, r, u.ID, "", false)
			return
		}
		owner, cid := auth.UserID(r.Context()), r.URL.Query().Get("conversation_id")
		mu.Lock()
		c, ok := conversations[cid]
		mu.Unlock()
		if owner == "" {
			http.Error(w, "请先登录。", 401)
			return
		}
		if !ok || c.OwnerID != owner {
			http.Error(w, "对话不存在。", 404)
			return
		}
		processor.serve(w, r, owner, cid, true)
	})
	mux.HandleFunc("GET /api/materials/text/{id}", func(w http.ResponseWriter, r *http.Request) {
		owner, cid := auth.UserID(r.Context()), r.URL.Query().Get("conversation_id")
		mu.Lock()
		c, ok := conversations[cid]
		mu.Unlock()
		if owner == "" || !ok || c.OwnerID != owner {
			http.Error(w, "材料不存在。", 404)
			return
		}
		ref, err := options.materialRepo.GetMaterial(r.Context(), owner, cid, r.PathValue("id"))
		if err != nil {
			http.Error(w, "材料不存在。", 404)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, ref.Text)
	})
	hydrate := func(ctx context.Context, owner string, input writing.CreateRunInput) (writing.CreateRunInput, error) {
		if len(input.Materials)+len(input.MaterialIDs) > materials.MaxFiles {
			return input, fmt.Errorf("每次最多添加 5 个文件")
		}
		totalBytes := 0
		for _, f := range input.Materials {
			if f.Bytes < 0 || f.Bytes > materials.MaxFileBytes {
				return input, errMaterialTotal
			}
			totalBytes += f.Bytes
		}
		if totalBytes > materials.MaxTotalBytes {
			return input, errMaterialTotal
		}
		if len(input.MaterialIDs)+len(input.SourceIDs)+len(input.TopicIDs) == 0 {
			return input, nil
		}
		if owner == "" || input.ConversationID == "" {
			return input, materials.ErrReference
		}
		for _, id := range input.MaterialIDs {
			ref, e := options.materialRepo.GetMaterial(ctx, owner, input.ConversationID, id)
			if e != nil || ref.Format == "text_part" {
				return input, materials.ErrReference
			}
			totalBytes += ref.Bytes
			if totalBytes > materials.MaxTotalBytes {
				return input, errMaterialTotal
			}
			input.Materials = append(input.Materials, writing.Material{Name: ref.Name, Text: ref.Text, Bytes: ref.Bytes})
		}
		for _, id := range input.SourceIDs {
			ref, e := options.materialRepo.GetMaterial(ctx, owner, input.ConversationID, id)
			if e != nil {
				return input, materials.ErrReference
			}
			input.Source += ref.Text
		}
		for _, id := range input.TopicIDs {
			ref, e := options.materialRepo.GetMaterial(ctx, owner, input.ConversationID, id)
			if e != nil {
				return input, materials.ErrReference
			}
			input.Topic += ref.Text
		}
		return input, nil
	}
	mux.HandleFunc("GET /api/trends/baidu", baiduTrendsHandler())
	mux.HandleFunc("GET /api/trends/douyin", douyinTrendsHandler())
	mux.HandleFunc("GET /api/trends/weibo", weiboTrendsHandler())
	// Called only while mu is held. The auth wrapper requires an identity in production.
	ownsRun := func(r *http.Request, run writing.Run) bool {
		owner := auth.UserID(r.Context())
		if run.OwnerID != owner {
			return false
		}
		if run.ConversationID != "" {
			conversation, ok := conversations[run.ConversationID]
			return ok && conversation.OwnerID == owner
		}
		return true
	}

	// Writes remain serialized with mutations. No older snapshot can overtake a newer one.
	commit := func(changes store.Changes) error {
		started := time.Now()
		changes.LockWait = mu.wait
		var err error
		if options.applyChanges != nil {
			err = options.applyChanges(changes)
		} else if changes.Memory != nil {
			if options.saveWithMemory == nil {
				err = fmt.Errorf("memory transaction unavailable")
			} else {
				err = options.saveWithMemory(runs, nextID, conversations, nextConversationID, changes.MemoryOwner, *changes.Memory)
			}
		} else if saveAll != nil {
			err = saveAll(runs, nextID, conversations, nextConversationID)
		} else {
			err = fmt.Errorf("storage unavailable")
		}
		messages := 0
		for _, c := range changes.Conversations {
			messages += len(c.Messages)
		}
		log.Printf("保存 | 原因=%s | 等锁=%s | 事务=%s | 对话=%d 消息=%d 任务=%d 删除对话=%d 删除任务=%d | 错误=%v", changes.Reason, mu.wait, time.Since(started), len(changes.Conversations), messages, len(changes.Runs), len(changes.DeleteConversations), len(changes.DeleteRuns), err)
		return err
	}
	persist := func(reason, cid string, ids []string, messages ...string) error {
		changes, err := collectChanges(reason, cid, ids, messages, runs, conversations, nextID, nextConversationID)
		if err != nil {
			return err
		}
		return commit(changes)
	}
	currentTaskVersion := func(run writing.Run) bool {
		active, ok := writing.ActiveRun(conversations[run.ConversationID], runs)
		if !ok || active.ID == run.ID {
			return true
		}
		taskID := run.TaskID
		if taskID == "" {
			taskID = run.ID
		}
		activeTaskID := active.TaskID
		if activeTaskID == "" {
			activeTaskID = active.ID
		}
		return taskID != activeTaskID
	}
	appendMessage := func(id, role, content, kind, runID string, version int) string {
		conversation := conversations[id]
		messageID := fmt.Sprintf("%s-m%d", id, len(conversation.Messages)+1)
		// Appending leaves existing elements unchanged. A failed save can restore the old length.
		conversation.Messages = append(conversation.Messages, writing.Message{ID: messageID, Role: role, Content: content, Kind: kind, RunID: runID, OutlineVersion: version})
		conversation.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		conversations[id] = conversation
		return messageID
	}
	finishReply := func(conversationID, messageID string, run writing.Run) {
		if conversationID == "" {
			return
		}
		conversation := conversations[conversationID]
		if i, ok := messageAt(conversation, messageID); ok {
			message := &conversation.Messages[i]
			message.RunID = run.ID
			message.Content = run.Result
			message.Kind = "reply"
			if run.Status == "running" {
				message.Kind = "pending"
			}
			if run.Status == "failed" {
				message.Kind = "error"
				if execution := executions[run.ID]; execution != nil && execution.replyID == messageID {
					execution.stream.mu.Lock()
					partial := execution.stream.text.String()
					execution.stream.mu.Unlock()
					if strings.TrimSpace(partial) != "" {
						message.Kind, message.Content = "incomplete", partial
					}
				}
			}
			if run.Status == "awaiting_outline_approval" {
				message.Kind = "outline"
				message.Content = run.Outline
				message.OutlineVersion = run.OutlineVersion
			}
		}
		conversation.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if run.Intent != "chat" && (run.Status == "completed" || run.Status == "awaiting_outline_approval") {
			conversation.ActiveRunID = run.ID
		}
		conversations[conversationID] = conversation
	}
	conversationBusy := func(id string) bool {
		for _, message := range conversations[id].Messages {
			if message.Kind == "pending" {
				return true
			}
		}
		return false
	}
	beginAction := func(run writing.Run, content string) (writing.Run, error) {
		if run.ConversationID == "" {
			return run, nil
		}
		if conversationBusy(run.ConversationID) {
			return run, fmt.Errorf("当前对话仍在处理上一条消息，请稍后操作。")
		}
		before := conversations[run.ConversationID]
		userID := appendMessage(run.ConversationID, "user", content, "action", run.ID, run.OutlineVersion)
		updated := run
		updated.ReplyMessageID = appendMessage(run.ConversationID, "assistant", "正在处理…", "pending", run.ID, 0)
		runs[run.ID] = updated
		if err := persist("action_start", run.ConversationID, []string{run.ID}, userID, updated.ReplyMessageID); err != nil {
			conversations[run.ConversationID] = before
			runs[run.ID] = run
			return run, fmt.Errorf("消息保存失败，请重试。")
		}
		return updated, nil
	}
	failAction := func(run writing.Run, message string) {
		if run.ConversationID == "" {
			return
		}
		failed := run
		failed.Status = "failed"
		failed.Result = message
		finishReply(run.ConversationID, run.ReplyMessageID, failed)
		if err := persist("action_error", run.ConversationID, nil, run.ReplyMessageID); err != nil {
			log.Printf("保存操作失败状态: %v", err)
		}
	}
	registerDocumentEdits(mux, &mu, runs, conversations, &nextID, moonshot, conversationBusy, appendMessage, finishReply, persist, options.membership)
	mux.HandleFunc("GET /api/conversations", func(w http.ResponseWriter, r *http.Request) {
		query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		mu.Lock()
		snapshots := make([]writing.Conversation, 0, len(conversations))
		for _, conversation := range conversations {
			if conversation.OwnerID != auth.UserID(r.Context()) {
				continue
			}
			if query == "" {
				conversation.Messages = nil
			}
			snapshots = append(snapshots, writing.CloneConversation(conversation))
		}
		mu.Unlock()
		list := make([]writing.Conversation, 0, len(snapshots))
		for _, conversation := range snapshots {
			if query != "" {
				matched := strings.Contains(strings.ToLower(conversation.Title), query)
				for _, message := range conversation.Messages {
					if matched {
						break
					}
					matched = strings.Contains(strings.ToLower(message.Content), query)
				}
				if !matched {
					continue
				}
			}
			conversation.Messages = nil
			list = append(list, conversation)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].UpdatedAt == list[j].UpdatedAt {
				return list[i].ID > list[j].ID
			}
			return list[i].UpdatedAt > list[j].UpdatedAt
		})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("POST /api/conversations", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var defaults *writing.MemorySettings
		if options.preferences != nil {
			p, err := options.preferences.Preferences(auth.UserID(r.Context()))
			if err != nil {
				http.Error(w, "新对话默认设置读取失败，请重试。", 503)
				return
			}
			defaults = &writing.MemorySettings{Enabled: p.ContextEnabled, RecentTurns: p.RecentTurns}
		}
		id := fmt.Sprintf("c%d", nextConversationID)
		nextConversationID++
		now := time.Now().UTC().Format(time.RFC3339Nano)
		conversations[id] = writing.Conversation{Memory: defaults, ID: id, OwnerID: auth.UserID(r.Context()), Title: "新对话", CreatedAt: now, UpdatedAt: now, Messages: []writing.Message{}}
		if err := persist("conversation_create", id, nil); err != nil {
			delete(conversations, id)
			nextConversationID--
			http.Error(w, "对话保存失败，请重试。", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(conversations[id])
	})
	mux.HandleFunc("PATCH /api/conversations/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		id := r.PathValue("id")
		before, ok := conversations[id]
		if !ok || before.OwnerID != auth.UserID(r.Context()) {
			http.Error(w, "对话不存在", http.StatusNotFound)
			return
		}
		var input struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
			http.Error(w, "请填写新的对话名称。", http.StatusBadRequest)
			return
		}
		title := strings.TrimSpace(input.Title)
		if title == "" || utf8.RuneCountInString(title) > 80 || strings.ContainsAny(title, "\r\n") {
			http.Error(w, "对话名称须为1至80个字符，不能包含换行。", http.StatusUnprocessableEntity)
			return
		}
		updated := before
		updated.Title = title
		updated.TitleEdited = true
		updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		conversations[id] = updated
		if err := persist("conversation_rename", id, nil); err != nil {
			conversations[id] = before
			http.Error(w, "对话名称保存失败，请重试。", http.StatusInternalServerError)
			return
		}
		updated.Messages = nil
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(updated)
	})
	mux.HandleFunc("PATCH /api/conversations/{id}/memory", func(w http.ResponseWriter, r *http.Request) {
		var input writing.MemorySettings
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil || input.RecentTurns < 1 || input.RecentTurns > 12 {
			http.Error(w, "历史轮数须为1至12轮。", 422)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		id := r.PathValue("id")
		before, ok := conversations[id]
		if !ok || before.OwnerID != auth.UserID(r.Context()) {
			http.Error(w, "对话不存在", 404)
			return
		}
		if conversationBusy(id) {
			http.Error(w, "当前对话正在处理消息，请完成后修改记忆设置。", 409)
			return
		}
		updated := before
		updated.Memory = &input
		conversations[id] = updated
		if err := persist("conversation_memory_settings", id, nil); err != nil {
			conversations[id] = before
			http.Error(w, "记忆设置保存失败", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(input)
	})
	mux.HandleFunc("DELETE /api/conversations/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		id := r.PathValue("id")
		before, ok := conversations[id]
		owner := auth.UserID(r.Context())
		if !ok || before.OwnerID != owner {
			http.Error(w, "对话不存在", http.StatusNotFound)
			return
		}
		busy := conversationBusy(id)
		removedRuns := map[string]writing.Run{}
		for runID, run := range runs {
			if run.ConversationID != id || run.OwnerID != owner {
				continue
			}
			if run.Status == "running" {
				busy = true
			}
			removedRuns[runID] = run
		}
		if busy {
			http.Error(w, "这条对话仍在处理消息，请完成后再删除。", http.StatusConflict)
			return
		}
		delete(conversations, id)
		for runID := range removedRuns {
			delete(runs, runID)
		}
		changes := store.Changes{Reason: "conversation_delete", NextID: nextID, NextConversationID: nextConversationID, DeleteConversations: []string{id}}
		for runID := range removedRuns {
			changes.DeleteRuns = append(changes.DeleteRuns, runID)
		}
		if r.URL.Query().Get("delete_memories") == "true" && options.memories != nil {
			changes.MemoryOwner = owner
			changes.Memory = &memory.Change{Action: "forget_source", SourceConversationID: id}
		}
		if saveErr := commit(changes); saveErr != nil {
			conversations[id] = before
			for runID, run := range removedRuns {
				runs[runID] = run
			}
			http.Error(w, "对话删除保存失败，请重试。", http.StatusInternalServerError)
			return
		}
		if err := options.materialRepo.DeleteMaterials(r.Context(), owner, id); err != nil {
			log.Print("清理对话材料失败")
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /api/conversations/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conversation, ok := conversations[r.PathValue("id")]
		if !ok || conversation.OwnerID != auth.UserID(r.Context()) {
			mu.Unlock()
			http.Error(w, "对话不存在", 404)
			return
		}
		tasks := map[string]writing.Run{}
		streamReplies := map[string]string{}
		for _, message := range conversation.Messages {
			if run, ok := runs[message.RunID]; ok && run.ConversationID == conversation.ID && ownsRun(r, run) {
				if _, exists := tasks[run.ID]; !exists {
					tasks[run.ID] = publicRun(run)
				}
				if execution := executions[run.ID]; execution != nil && message.Kind == "pending" && execution.replyID == message.ID {
					streamReplies[run.ID] = message.ID
				}
			}
		}
		conversation = writing.CloneConversation(conversation)
		mu.Unlock()
		// Detail responses always expose an iterable history, even for empty snapshots.
		if conversation.Messages == nil {
			conversation.Messages = []writing.Message{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"conversation": conversation, "runs": tasks, "stream_replies": streamReplies})
	})

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "index.html")
	})
	mux.HandleFunc("GET /favicon.png", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "favicon.png")
	})
	mux.HandleFunc("GET /favicon.svg", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "favicon.svg")
	})
	mux.HandleFunc("GET /assets/landscape.png", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "assets/landscape.png")
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		// id := r.URL.Query().Get("id")
		fmt.Fprintf(w, "hi!")
	})

	mux.HandleFunc("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")

		mu.Lock()
		run, found := runs[id]
		found = found && ownsRun(r, run)
		if found {
			run = publicRun(run)
		}
		mu.Unlock()

		if !found {
			http.Error(w, "Run not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(run)
	})

	processRun := func(w http.ResponseWriter, r *http.Request) {
		accepted, _ := r.Context().Value(acceptedMessageKey{}).(*acceptedMessage)
		legacyMeter, _ := r.Context().Value(legacyMeterKey{}).(*outputMeter)
		legacyStarted := false
		defer func() {
			if !legacyStarted {
				legacyMeter.settle()
			}
		}()
		localModel := moonshot
		if accepted != nil {
			localModel = trackedModel(localModel, options.membership, auth.UserID(r.Context()), &accepted.Calls, accepted.Latency).WithExecution(r.Context(), accepted.delta)
		} else if legacyMeter != nil {
			localModel = trackedModel(localModel, options.membership, auth.UserID(r.Context()), nil, nil).WithExecution(context.WithoutCancel(r.Context()), nil)
		}
		var input writing.CreateRunInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "Invalid request body", http.StatusBadRequest)
			return
		}
		if len(input.Materials)+len(input.MaterialIDs) > materials.MaxFiles {
			http.Error(w, "每次最多添加 5 个文件。", 422)
			return
		}
		if err := checkFiles(options.membership, auth.CurrentUser(r.Context()), len(input.Materials)+len(input.MaterialIDs)); err != nil {
			quotaHTTP(w, err)
			return
		}
		var hydrateErr error
		input, hydrateErr = hydrate(r.Context(), auth.UserID(r.Context()), input)
		if hydrateErr != nil {
			http.Error(w, hydrateErr.Error(), materialReferenceStatus(hydrateErr))
			return
		}
		if len(input.Topic) > 12000 && (input.QuickKind == "" || input.QuickKind == "write") {
			// Keep the complete pasted input as source, with the request's
			// beginning and end available to the action resolver.
			runes := []rune(input.Topic)
			input.Source = input.Topic + "\n\n" + input.Source
			input.Topic = string(runes[:min(500, len(runes))]) + "\n[完整输入见原文]\n" + string(runes[max(0, len(runes)-500):])
		}
		if err := writing.ValidateMaterialSize(input.Source, input.Materials); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		quick, quickErr := quickTask(input)
		if quickErr != nil {
			http.Error(w, quickErr.Error(), 422)
			return
		}
		if quick != nil {
			input.Topic = quickLabel(input)
			input.NewTask = true
		}
		if strings.TrimSpace(input.Topic) == "" {
			http.Error(w, "请输入问题或写作要求。", 422)
			return
		}
		replyID := ""
		userMessageID := ""
		var promptContext model.PromptContext
		var active writing.Run
		hasActive := false
		if accepted != nil {
			userMessageID, replyID = accepted.UserID, accepted.ReplyID
			mu.Lock()
			before := conversations[input.ConversationID]
			if input.TargetRunID != "" || (!input.NewTask && before.MemorySettings().Enabled) {
				promptContext = writing.ContextFor(before, runs, true)
				active, hasActive = writing.ActiveRun(before, runs)
			}
			mu.Unlock()
			accepted.Latency.context(hasActive && active.Status == "completed" && active.Result != "")
			accepted.Latency.mark("context_ready")
		} else if input.ConversationID != "" {
			mu.Lock()
			before, ok := conversations[input.ConversationID]
			if !ok || before.OwnerID != auth.UserID(r.Context()) {
				mu.Unlock()
				http.Error(w, "对话不存在", 404)
				return
			}
			if conversationBusy(input.ConversationID) {
				mu.Unlock()
				http.Error(w, "当前对话仍在处理上一条消息，请稍后发送。", 409)
				return
			}
			if !input.NewTask && before.MemorySettings().Enabled {
				promptContext = writing.ContextFor(before, runs, true)
				active, hasActive = writing.ActiveRun(before, runs)
			}
			userMessageID = appendMessage(input.ConversationID, "user", input.Topic, "", "", 0)
			replyID = appendMessage(input.ConversationID, "assistant", "正在识别要求并准备任务…", "pending", "", 0)
			conversation := conversations[input.ConversationID]
			if len(before.Messages) == 0 && !before.TitleEdited {
				title := []rune(strings.TrimSpace(input.Topic))
				if len(title) > 24 {
					title = title[:24]
				}
				conversation.Title = string(title)
				conversations[input.ConversationID] = conversation
			}
			if err := persist("legacy_accept", input.ConversationID, nil, userMessageID, replyID); err != nil {
				conversations[input.ConversationID] = before
				mu.Unlock()
				http.Error(w, "消息保存失败，请重试。", 500)
				return
			}
			mu.Unlock()
		}
		reject := func(message string, status int) {
			if replyID != "" {
				mu.Lock()
				if !isCurrent(accepted) {
					mu.Unlock()
					return
				}
				conversation := conversations[input.ConversationID]
				conversation.Messages = append([]writing.Message(nil), conversation.Messages...)
				for i := range conversation.Messages {
					if conversation.Messages[i].ID == replyID {
						conversation.Messages[i].Content = message
						conversation.Messages[i].Kind = "error"
						if status == 422 {
							conversation.Messages[i].Kind = "clarification"
						}
						if accepted != nil {
							accepted.Stream.mu.Lock()
							partial := accepted.Stream.text.String()
							accepted.Stream.mu.Unlock()
							if strings.TrimSpace(partial) != "" {
								conversation.Messages[i].Kind = "incomplete"
								conversation.Messages[i].Content = partial
							}
						}
					}
				}
				conversations[input.ConversationID] = conversation
				if err := persist("reply_error", input.ConversationID, nil, replyID); err != nil {
					log.Printf("保存回复失败: %v", err)
				}
				mu.Unlock()
			}
			http.Error(w, message, status)
		}

		// Only the explicit current user request is eligible. Attachments and
		// generated text can never become personal memory through this path.
		if quick == nil && options.memories != nil && strings.TrimSpace(input.Source) == "" && len(input.Materials) == 0 && memory.CommandCandidate(input.Topic) {
			if input.ConversationID == "" || (options.saveWithMemory == nil && options.applyChanges == nil) {
				reject("请先新建对话，再发送长期记忆指令。", 422)
				return
			}
			entries, err := options.memories.ListMemories(auth.UserID(r.Context()))
			if err != nil {
				reject("长期记忆读取失败，请稍后重试。", 503)
				return
			}
			decision, err := localModel.ParseMemoryCommand(input.Topic, entries)
			if err != nil {
				reject(err.Error(), 422)
				return
			}
			if decision.Action != "none" {
				change := memory.Change{Action: "none", SourceConversationID: input.ConversationID, SourceMessageID: userMessageID}
				message := ""
				switch decision.Action {
				case "upsert":
					change.Action = "upsert"
					change.Input = memory.Input{Kind: decision.Kind, Scope: decision.Scope, Key: decision.Key, Value: decision.Value}
					message = "已记住：" + decision.Key + "——" + decision.Value + "。你可以在设置的长期记忆中查看、修改或删除。"
					if enabled, e := options.memories.MemoryEnabled(auth.UserID(r.Context())); e != nil {
						reject("长期记忆读取失败，请重试。", 503)
						return
					} else if !enabled {
						message += "当前已关闭长期记忆使用，开启后才会用于回复。"
					}
				case "forget":
					change.Action = "forget"
					change.IDs = decision.IDs
					message = fmt.Sprintf("已忘记所选的%d条长期记忆；后续回复不再检索使用这些条目。", len(decision.IDs))
				case "list":
					if len(entries) == 0 {
						message = "还没有保存长期记忆。你可以说“记住：我平时喜欢简洁、口语化的表达”，或在设置中手动添加。"
					} else {
						var b strings.Builder
						b.WriteString("已保存的长期记忆：\n")
						for _, e := range entries {
							fmt.Fprintf(&b, "• %s：%s\n", e.Key, e.Value)
						}
						message = b.String()
					}
				case "clarify":
					message = decision.Clarification
				}
				mu.Lock()
				if !isCurrent(accepted) {
					mu.Unlock()
					return
				}
				before := conversations[input.ConversationID]
				updated := before
				updated.Messages = append([]writing.Message(nil), before.Messages...)
				for i := range updated.Messages {
					if updated.Messages[i].ID == replyID {
						updated.Messages[i].Kind = "memory"
						updated.Messages[i].Content = message
					}
				}
				updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
				conversations[input.ConversationID] = updated
				var runIDs []string
				var previousRun writing.Run
				if accepted != nil {
					previousRun = runs[accepted.RunID]
					completed := previousRun
					completed.Status, completed.Phase, completed.Intent, completed.Result = "completed", "done", "chat", message
					runs[completed.ID] = completed
					runIDs = []string{completed.ID}
				}
				changes, collectErr := collectChanges("memory_command", input.ConversationID, runIDs, []string{replyID}, runs, conversations, nextID, nextConversationID)
				if collectErr != nil {
					err = collectErr
				} else {
					changes.MemoryOwner, changes.Memory = auth.UserID(r.Context()), &change
					err = commit(changes)
				}
				if err != nil {
					conversations[input.ConversationID] = before
					if accepted != nil {
						runs[accepted.RunID] = previousRun
					}
				} else if accepted != nil {
					accepted.committed = true
				}
				mu.Unlock()
				if err != nil {
					reject("长期记忆未能保存，原有记忆未变，请重试。", 500)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(201)
				json.NewEncoder(w).Encode(map[string]string{"memory_action": decision.Action, "conversation_id": input.ConversationID})
				return
			}
		}

		unified := quick
		var requestWebEnabled bool
		longMaterials := materialBytes(input.Source, input.Materials) > materialDirectBudget
		currentEvidence := model.UnderstandingEvidence{Source: input.Source}
		if longMaterials {
			currentEvidence = model.UnderstandingEvidence{CatalogOnly: true, Catalog: catalogFor(input.Source, input.Materials)}
		} else {
			for i, material := range input.Materials {
				currentEvidence.Materials = append(currentEvidence.Materials, model.UnderstandingMaterial{Number: i + 1, Text: material.Text})
			}
		}
		if accepted != nil {
			webAllowed := false
			if options.webRepo != nil && options.webClient != nil {
				var err error
				webAllowed, err = options.webRepo.WebEnabled(auth.UserID(r.Context()))
				if err != nil {
					reject("联网设置读取失败，请重试。", 503)
					return
				}
			}
			accepted.Latency.web(webAllowed)
			requestWebEnabled = webAllowed
			if input.TargetRunID != "" && hasActive && active.ID == input.TargetRunID {
				effective := active.Requirements() + "\n本轮修改：" + input.Topic
				unified = &model.Understanding{Action: "revise_draft", Intent: active.Intent, EffectiveRequest: effective}
			}
			// Explicit new writing with no active task, attachments or web
			// access can use the existing deterministic intent rule.
			if unified == nil && !webAllowed && !hasActive && strings.TrimSpace(input.Source) == "" && len(input.Materials) == 0 {
				intent, _ := intentrules.Resolve(input.Topic, func(string) (string, error) { return "unclear", nil })
				if intent == "create" {
					unified = &model.Understanding{Action: "new_task", Intent: "create", EffectiveRequest: input.Topic}
				}
			}
			// A self-contained short writing request needs no model routing call,
			// even when web access is enabled. Search-related wording stays on the
			// normal route so the model can decide whether retrieval is needed.
			if unified == nil && !hasActive && strings.TrimSpace(input.Source) == "" && len(input.Materials) == 0 && intentrules.ClearWriting(input.Topic) {
				unified = &model.Understanding{Action: "new_task", Intent: "create", EffectiveRequest: input.Topic}
			}
			if unified != nil {
				accepted.Latency.routing("local", "")
			}
			if unified == nil {
				accepted.Latency.routing("model", model.IntentModel())
				names := make([]string, 0, len(input.Materials))
				for _, material := range input.Materials {
					names = append(names, material.Name)
				}
				accepted.Stream.stage("understanding")
				started := time.Now()
				memoryQuery := input.Topic
				if hasActive {
					memoryQuery += " " + active.Topic
				}
				understandingModel, err := personalize(options, localModel, auth.UserID(r.Context()), memoryQuery, "chat")
				if err != nil {
					reject("长期记忆读取失败，请重试。", 503)
					return
				}
				understandingContext := promptContext
				if longMaterials {
					understandingContext.Materials = ""
					understandingContext.WebSources = ""
					understandingContext.Draft = ""
					understandingContext.Outline = ""
				}
				if !strings.Contains(input.Topic, "资料") && !strings.Contains(input.Topic, "材料") && !strings.Contains(input.Topic, "附件") && !strings.Contains(input.Topic, "来源") && !strings.Contains(input.Topic, "引用") {
					understandingContext.Materials = ""
					understandingContext.WebSources = ""
				}
				u, err := understandingModel.WithContext(understandingContext).Understand(input.Topic, strings.TrimSpace(input.Source) != "", names,
					hasActive && active.Outline != "", hasActive && active.Status == "completed" && active.Result != "", webAllowed, accepted.delta, currentEvidence)
				logStage(accepted.RunID, "消息理解", time.Since(started), accepted.Calls.Load())
				if err != nil {
					if errors.Is(err, model.ErrContextTooLarge) {
						reject("当前内容超出处理范围，请缩短原文或减少附件后重试。", 422)
						return
					}
					reject("消息理解失败，请重试。", 502)
					return
				}
				if u.Action == "clarify" || u.Intent == "unclear" {
					reject(u.Clarification, 422)
					return
				}
				if hasActive && (u.Action == "revise_draft" || u.Action == "revise_outline" || u.Action == "approve") {
					u.Intent = active.Intent
				}
				if u.Action == "chat" && u.NeedSearch && (strings.TrimSpace(input.Source) != "" || len(input.Materials) > 0) && !materialWebRequested(input.Topic) {
					// No unverified text was streamed for the search route. Answer from
					// the supplied evidence in a separate, non-search call.
					u.NeedSearch = false
					u.Queries = nil
					u.MaterialAnswer = true
				}
				unified = &u
			}
		}
		var followup model.TurnDecision
		if unified != nil {
			if accepted != nil && unified.NeedSearch {
				accepted.Latency.requestedSearch()
			}
			followup = model.TurnDecision{Action: unified.Action, EffectiveRequest: unified.EffectiveRequest}
			if followup.Action == "new_task" {
				promptContext = model.PromptContext{}
			}
		}
		if accepted == nil && hasActive && strings.TrimSpace(input.Source) == "" && len(input.Materials) == 0 {
			var err error
			followup, err = localModel.WithContext(promptContext).ResolveTurn(input.Topic, active.Outline != "", active.Status == "completed" && active.Result != "")
			if err != nil {
				reject(err.Error(), http.StatusBadGateway)
				return
			}
			if followup.Action == "clarify" {
				reject(followup.Clarification, 422)
				return
			}
			if followup.Action == "new_task" {
				promptContext = model.PromptContext{}
			}
		}
		if followup.Action == "" && strings.TrimSpace(input.Source) == "" && len(input.Materials) == 0 {
			switch strings.Trim(input.Topic, " \t\r\n。！？!?，,。") {
			case "整理一下", "帮我整理一下", "整理", "帮我整理":
				reject("请贴上要润色的原文，或上传要综合的材料。", http.StatusUnprocessableEntity)
				return
			}
		}
		var decision model.IntentDecision
		if unified != nil {
			decision = model.IntentDecision{Intent: unified.Intent, BaseMaterial: unified.BaseMaterial, ReferenceMaterials: unified.ReferenceMaterials, Clarification: unified.Clarification}
		}
		hasSource := strings.TrimSpace(input.Source) != ""
		names := make([]string, 0, len(input.Materials))
		for _, material := range input.Materials {
			names = append(names, material.Name)
		}
		rolesResolved := unified != nil
		classificationStarted := time.Now()
		classificationSource := "规则"
		classificationInput := input.Topic
		if followup.Action == "new_task" {
			classificationInput = followup.EffectiveRequest
		}
		resolveIntent := func() (string, error) {
			if unified != nil {
				classificationSource = "Kimi 消息理解"
				return unified.Intent, nil
			}
			if followup.Action == "chat" {
				return "chat", nil
			}
			if followup.Action == "revise_outline" || followup.Action == "revise_draft" || followup.Action == "approve" {
				return active.Intent, nil
			}
			return intentrules.Resolve(classificationInput, func(classificationInput string) (string, error) {
				classificationSource = "Kimi"
				var classifyErr error
				decision, classifyErr = localModel.Classify(classificationInput, hasSource, names)
				rolesResolved = classifyErr == nil
				return decision.Intent, classifyErr
			})
		}
		intent, err := resolveIntent()
		classificationElapsed := time.Since(classificationStarted).Round(time.Microsecond)
		if err != nil {
			log.Printf("提交失败 | 意图识别 | 来源=%s | 耗时=%s | %v", classificationSource, classificationElapsed, err)
			reject("意图识别服务暂时不可用", http.StatusBadGateway)
			return
		}
		if intent == "unclear" {
			log.Printf("提交待澄清 | 意图识别 | 来源=%s | 耗时=%s", classificationSource, classificationElapsed)
			question := strings.TrimSpace(decision.Clarification)
			if question == "" {
				question = "你想新写、改写、提取或综合材料，还是进行普通问答？"
			}
			reject(question, http.StatusUnprocessableEntity)
			return
		}
		if intent == "rewrite" && len(input.Materials) > 0 && !rolesResolved {
			started := time.Now()
			roles, rolesErr := localModel.ResolveRewriteMaterials(input.Topic, hasSource, names)
			writing.LogModelStage("提交", "解析改写附件角色", started, rolesErr)
			if rolesErr != nil {
				reject("附件角色识别服务暂时不可用", http.StatusBadGateway)
				return
			}
			decision.BaseMaterial = roles.BaseMaterial
			decision.ReferenceMaterials = roles.ReferenceMaterials
			decision.Clarification = roles.Clarification
		}
		if intent == "rewrite" && strings.TrimSpace(decision.Clarification) != "" {
			reject(decision.Clarification, http.StatusUnprocessableEntity)
			return
		}
		var references strings.Builder
		if intent == "rewrite" {
			if decision.BaseMaterial > 0 {
				input.Source = input.Materials[decision.BaseMaterial-1].Text
			}
			for _, number := range decision.ReferenceMaterials {
				material := input.Materials[number-1]
				fmt.Fprintf(&references, "[%d] %s\n%s\n\n", number, material.Name, material.Text)
			}
		}
		if intent == "rewrite" && strings.TrimSpace(input.Source) == "" && followup.Action != "revise_draft" {
			reject("请提供原文内容，或明确指定哪份附件作为底稿。", http.StatusUnprocessableEntity)
			return
		}
		var evidence []writing.EvidenceParagraph
		if intent == "synthesize" {
			materials := append([]writing.Material(nil), input.Materials...)
			if hasSource {
				// Append the independent source so uploaded file numbers stay unchanged.
				materials = append(materials, writing.Material{Name: "独立原文", Text: input.Source})
			}
			evidence = writing.CollectEvidence(materials)
		}
		if intent == "synthesize" && len(evidence) == 0 && followup.Action != "revise_draft" {
			reject("请粘贴要提取观点或综合的原文，或上传材料。", http.StatusUnprocessableEntity)
			return
		}
		if intent == "create" && (longMaterials || (quick != nil && hasSource)) && len(evidence) == 0 {
			files := append([]writing.Material(nil), input.Materials...)
			if input.Source != "" {
				files = append(files, writing.Material{Name: "独立原文", Text: input.Source})
			}
			evidence = writing.CollectEvidence(files)
		}

		personalizedModel := localModel
		var personalizeErr error
		// A validated ordinary chat already contains its reply. No second model
		// call or preference lookup is needed to copy that result.
		if unified == nil || unified.Action != "chat" || unified.NeedSearch || unified.MaterialAnswer {
			personalizedModel, personalizeErr = personalize(options, localModel, auth.UserID(r.Context()), input.Topic, intent)
		}
		if personalizeErr != nil {
			reject("长期记忆读取失败，请重试。", 503)
			return
		}
		webEnabled := requestWebEnabled
		if options.webRepo != nil && (accepted == nil || options.webClient == nil) {
			webEnabled, err = options.webRepo.WebEnabled(auth.UserID(r.Context()))
			if err != nil {
				reject("联网设置读取失败，请重试。", 503)
				return
			}
		}
		mu.Lock()
		if !isCurrent(accepted) {
			mu.Unlock()
			return
		}

		id := strconv.Itoa(nextID)
		if accepted != nil {
			id = accepted.RunID
		} else {
			nextID++
		}
		run := writing.Run{
			TaskID:                id,
			OriginalRequest:       classificationInput,
			EffectiveRequest:      classificationInput,
			ID:                    id,
			OwnerID:               auth.UserID(r.Context()),
			ConversationID:        input.ConversationID,
			ReplyMessageID:        replyID,
			Status:                "running",
			Result:                "",
			Topic:                 input.Topic,
			Intent:                intent,
			Source:                input.Source,
			Materials:             input.Materials,
			MaterialIDs:           input.MaterialIDs,
			HasMaterialReferences: len(input.MaterialIDs)+len(input.SourceIDs)+len(input.TopicIDs) > 0,
			Evidence:              evidence,
		}
		if accepted != nil {
			run.RequestHash = runs[id].RequestHash
			run.RequestInput = runs[id].RequestInput
			run.Phase = "preparing"
		}

		if intent == "create" {
			run.Genre, run.TargetWords, run.WritingMode = intentrules.CreateOptions(classificationInput)
			if quick != nil {
				run.Genre, _, _ = intentrules.CreateOptions(input.QuickOption)
				if input.QuickOption == "短视频口播" {
					run.Genre = "douyin"
				}
			}
			if followup.Action == "" || followup.Action == "new_task" {
				mode, err := intentrules.ResolveWritingMode(input.Topic, input.RequestedWritingMode, run.WritingMode)
				if err != nil {
					mu.Unlock()
					reject(err.Error(), 422)
					return
				}
				run.WritingMode = mode
			}
		}
		if followup.Action == "revise_outline" || followup.Action == "revise_draft" || followup.Action == "approve" {
			// Each edit is a new run/version. Prior requirements and documents stay
			// intact even if this generation fails or the process restarts.
			run.TaskID = active.TaskID
			if run.TaskID == "" {
				run.TaskID = active.ID
			}
			run.ParentRunID = active.ID
			run.Action = followup.Action
			run.OriginalRequest = active.OriginalRequest
			if run.OriginalRequest == "" {
				run.OriginalRequest = active.Topic
			}
			run.EffectiveRequest = followup.EffectiveRequest
			run.Outline = active.Outline
			run.OutlineVersion = active.OutlineVersion
			run.OutlineHistory = active.OutlineHistory
			run.Genre = active.Genre
			run.TargetWords = active.TargetWords
			run.WritingMode = active.WritingMode
			genre, words, _ := intentrules.CreateOptions(followup.EffectiveRequest)
			if genre != "article" {
				run.Genre = genre
			}
			if strings.Contains(followup.EffectiveRequest, "字") {
				run.TargetWords = words
			}
			run.DocumentVersion = active.DocumentVersion
			if run.DocumentVersion == 0 && active.Result != "" {
				run.DocumentVersion = 1
			}
			run.Materials = active.Materials
			run.MaterialIDs = active.MaterialIDs
			run.HasMaterialReferences = active.HasMaterialReferences
			run.Evidence = active.Evidence
			run.Research = webresearch.Clone(active.Research)
			if followup.Action == "revise_draft" {
				run.Source = active.Result
			}
		}
		// The accepted chat already has a durable pending reply. A plain chat has
		// no additional recovery state until its final result is committed.
		plainChat := accepted != nil && unified != nil && unified.Action == "chat" && !unified.NeedSearch && !unified.MaterialAnswer && run.Action == ""
		if plainChat {
			runs[id] = run
		} else {
			previousRun := runs[id]
			beforeCheckpoint := conversations[input.ConversationID]
			previousMessages := map[int]writing.Message{}
			for _, messageID := range []string{userMessageID, replyID} {
				if i, ok := messageAt(beforeCheckpoint, messageID); ok {
					previousMessages[i] = beforeCheckpoint.Messages[i]
				}
			}
			runs[id] = run
			if input.ConversationID != "" {
				conversation := conversations[input.ConversationID]
				if i, ok := messageAt(conversation, userMessageID); ok {
					conversation.Messages[i].RunID = id
				}
				conversations[input.ConversationID] = conversation
			}
			finishReply(run.ConversationID, replyID, run)
			if replyID != "" {
				if accepted != nil {
					accepted.Latency.mark("run_save_begin")
				}
				if err := persist("run_checkpoint", input.ConversationID, []string{id}, userMessageID, replyID); err != nil {
					if accepted != nil {
						runs[id] = previousRun
					} else {
						delete(runs, id)
					}
					if accepted == nil {
						nextID--
					}
					for i, message := range previousMessages {
						beforeCheckpoint.Messages[i] = message
					}
					conversations[input.ConversationID] = beforeCheckpoint
					mu.Unlock()
					reject("任务保存失败，请重试。", 500)
					return
				}
				if accepted != nil {
					accepted.Latency.mark("run_save_end")
				}
			}
		}
		mu.Unlock()
		log.Printf("任务 %s | 意图识别 | 来源=%s | 意图=%s | 耗时=%s | 成功", id, classificationSource, intent, classificationElapsed)

		work := func(task writing.Run, referenceText string) {
			checkpointFailed := false
			searchStarted := false
			searchInterrupted := false
			var researchQuotaErr error
			task.Research = webresearch.Clone(task.Research)
			if options.webRepo != nil && (task.Intent == "create" || task.Intent == "chat" || task.Action == "revise_outline" || task.Action == "revise_draft") {
				switch {
				case !webEnabled:
					if task.Research == nil {
						task.Research = &webresearch.Session{Status: "disabled", Message: "本轮关闭了联网搜索。"}
					}
				case options.webClient == nil || !options.webClient.Available():
					if task.Research == nil {
						task.Research = &webresearch.Session{Status: "unavailable", Message: "联网搜索服务尚未配置；本轮未检索网页。"}
					}
				default:
					planRequest := task.Requirements()
					if task.Action == "revise_outline" || task.Action == "revise_draft" {
						planRequest = task.Topic
					}
					var plan webresearch.Plan
					var planErr error
					planStarted := time.Now()
					if accepted != nil {
						accepted.Latency.mark("plan_begin")
					}
					if unified != nil && (quick == nil || intentrules.ClearWriting(task.Topic)) {
						plan = unified.Plan()
					} else {
						plan, planErr = personalizedModel.WithContext(promptContext).PlanResearch(planRequest, task.Intent)
					}
					if accepted != nil {
						accepted.Latency.mark("plan_end")
					}
					log.Printf("research_timing stage=plan elapsed=%s failed=%t", time.Since(planStarted), planErr != nil)
					if planErr != nil {
						if task.Research == nil {
							task.Research = &webresearch.Session{Status: "failed", Message: "检索规划失败；本轮未检索网页。"}
						}
					} else if plan.NeedSearch {
						var reservation store.Reservation
						if options.membership != nil {
							var err error
							reservation, err = reserveFixed(options.membership, auth.CurrentUser(r.Context()), store.ResearchQuota, 1, false)
							if err != nil {
								researchQuotaErr = err
								break
							}
						}
						if accepted != nil {
							accepted.Latency.mark("search_begin")
						}
						if accepted != nil {
							accepted.Stream.stage("searching")
							accepted.Stream.reportProgress(webresearch.Progress{Stage: "searching"})
						}
						// Publish actual search progress before waiting for network I/O.
						mu.Lock()
						if !isCurrent(accepted) {
							mu.Unlock()
							if options.membership != nil {
								_ = options.membership.Settle(reservation)
							}
							return
						}
						progress := task
						progress.Research = &webresearch.Session{Status: "searching", Queries: append([]string(nil), plan.Queries...), Message: "正在搜索并读取网页来源…"}
						previous := runs[task.ID]
						runs[task.ID] = progress
						if err := persist("search_start", "", []string{task.ID}); err != nil {
							runs[task.ID] = previous
							checkpointFailed = true
							log.Printf("保存检索开始状态失败: %v", err)
						}
						mu.Unlock()
						if checkpointFailed {
							if options.membership != nil {
								_ = options.membership.Settle(reservation)
							}
							break
						}
						searchStarted = true
						searchParent := context.WithoutCancel(r.Context())
						if accepted != nil {
							searchParent = r.Context()
						}
						searchCtx, cancel := context.WithTimeout(searchParent, 45*time.Second)
						started := time.Now()
						result := options.webClient.Research(searchCtx, planRequest, plan, func(progress webresearch.Progress) {
							if accepted != nil {
								mu.Lock()
								if isCurrent(accepted) {
									accepted.Stream.reportProgress(progress)
								}
								mu.Unlock()
							}
						})
						if options.membership != nil {
							n := 0
							if result.Status == "complete" && webresearch.ContextText(&result) != "" {
								n = 1
							}
							if err := finishFixed(options.membership, reservation, n); err != nil {
								researchQuotaErr = err
							}
							_ = options.membership.RecordCost(task.OwnerID, reservation.Operation, "search", result.SearchCount, nil)
						}
						searchInterrupted = result.Status == "cancelled"
						if accepted != nil {
							accepted.Latency.search(result.SearchCount)
							accepted.Latency.mark("search_end")
						}
						if accepted != nil {
							logStage(task.ID, "联网检索", time.Since(started), accepted.Calls.Load())
						}
						cancel()
						task.Research = webresearch.Merge(task.Research, &result)
					}
				}
			}
			if task.Research != nil && searchStarted && !checkpointFailed {
				mu.Lock()
				if !isCurrent(accepted) {
					mu.Unlock()
					return
				}
				progress := task
				progress.Research = webresearch.Clone(task.Research)
				previous := runs[task.ID]
				runs[task.ID] = progress
				if err := persist("search_result", "", []string{task.ID}); err != nil {
					runs[task.ID] = previous
					task.Research = previous.Research
					checkpointFailed = true
					log.Printf("保存检索进度失败: %v", err)
				}
				mu.Unlock()
			}
			generationTask := task
			generationReferences := referenceText
			var preparationErr error
			largeTask := materialBytes(task.Source, task.Materials) > materialDirectBudget
			if largeTask && task.Intent != "chat" {
				if task.Intent == "rewrite" || task.Action == "revise_draft" {
					// Rewrite the complete source in order. Only supporting
					// references are condensed for each source segment.
					generationTask.Evidence = nil
					generationTask.Materials = nil
					if len(referenceText) > materialDirectBudget {
						parts := writing.CollectEvidence([]writing.Material{{Name: "补充参考资料", Text: referenceText}})
						var reduced []writing.EvidenceParagraph
						reduced, preparationErr = summarizeMaterials(personalizedModel, task.Requirements(), parts)
						generationReferences = materialLines(reduced)
					}
				} else {
					request := input.Topic
					if quick != nil {
						request = task.Requirements()
					}
					generationTask, preparationErr = prepareMaterialTask(personalizedModel, task, request)
				}
			}
			runContext := promptContext
			if task.Intent != "chat" && task.ConversationID != "" {
				runContext = generationTask.PromptContext(promptContext)
				if largeTask && (task.Intent == "rewrite" || task.Action == "revise_draft") {
					runContext.Materials = ""
					runContext.Draft = ""
				}
			} else {
				if sources := webresearch.ContextText(task.Research); sources != "" {
					runContext.WebSources = sources
				}
			}
			runner := personalizedModel.WithContext(runContext)
			if accepted != nil {
				accepted.Stream.stage("generating")
			}
			generationStarted := time.Now()
			var generated writing.Run
			if researchQuotaErr != nil {
				generated = task
				generated.Status, generated.Result = "failed", "联网研究未执行，请查看订阅额度。"
				var q *store.QuotaError
				if errors.As(researchQuotaErr, &q) {
					generated.QuotaIssue = &writing.QuotaIssue{Resource: q.Resource, Reason: q.Reason, ResetAt: q.ResetAt, Action: q.Action}
				}
			} else if searchInterrupted {
				generated = task
				generated.Status, generated.Result = "failed", "检索已停止或超时，请重试。"
			} else if checkpointFailed {
				generated = task
				generated.Status, generated.Result = "failed", "检索状态保存失败，请重试。"
			} else if preparationErr != nil {
				generated = task
				generated.Status = "failed"
				generated.Result = "材料分批处理未完成，请重试。"
			} else if unified != nil && unified.MaterialAnswer && longMaterials {
				generated = task
				parts := taskEvidence(task)
				selected := selectQuestionEvidence(input.Topic, parts)
				var err error
				if len(selected) == 0 {
					selected, err = summarizeMaterials(personalizedModel, input.Topic, parts)
				}
				if err == nil {
					generated.Result, err = runner.AnswerMaterialEvidence(input.Topic, materialLines(selected))
				}
				if err != nil {
					generated.Status = "failed"
					generated.Result = "材料回答未完成，请重试。"
				} else {
					generated.Status = "completed"
				}
			} else if unified != nil && unified.MaterialAnswer {
				generated = task
				answer, err := runner.AnswerMaterials(input.Topic, currentEvidence)
				if err != nil {
					generated.Status = "failed"
					generated.Result = "材料回答失败，请重试。"
				} else {
					generated.Status = "completed"
					generated.Result = answer
				}
			} else if unified != nil && unified.Action == "chat" && !unified.NeedSearch {
				generated = task
				generated.Status = "completed"
				generated.Result = unified.Reply
			} else if unified != nil && unified.Action == "chat" && unified.NeedSearch && !webEnabled {
				generated = task
				generated.Status = "completed"
				generated.Result = "当前未开启联网检索，无法确认最新信息。请在设置中开启联网后重试。"
			} else if unified != nil && unified.Action == "chat" && unified.NeedSearch && webresearch.ContextText(task.Research) == "" {
				generated = task
				generated.Status = "completed"
				generated.Result = "本次未取得可引用的网页原文，无法确认最新信息。请稍后重试或提供资料。"
			} else if largeTask && (task.Intent == "rewrite" || task.Action == "revise_draft") && len(task.Source) > materialDirectBudget {
				generated = task
				var err error
				generated.Result, err = runner.RewriteLong(task.Requirements()+"\n本轮要求："+task.Topic, task.Source, generationReferences)
				if err != nil {
					generated.Status = "failed"
					generated.Result = "全文改写未完成，请重试。"
				} else {
					generated.Status = "completed"
					generated.DocumentVersion++
					if len(task.Evidence) > 0 {
						generated.CitationWarnings = writing.CheckCitations(generated.Result, task.Evidence)
					}
					generated.CitationWarnings = append(generated.CitationWarnings, webresearch.ApplyCitations(generated.Research, generated.Result)...)
				}
			} else {
				generated = writing.GenerateInitial(generationTask, generationReferences, runner)
				// Keep the original materials and citations in the stored version.
				generated.Materials = task.Materials
				generated.Evidence = task.Evidence
				generated.Source = task.Source
				if generated.Intent == "synthesize" && generated.Status == "completed" && largeTask {
					generated.CitationWarnings = writing.CheckCitations(generated.Result, task.Evidence)
				}
			}
			if accepted == nil {
				legacyMeter.finish(&generated, nil)
			}
			if task.Research != nil {
				log.Printf("research_timing stage=generation elapsed=%s failed=%t", time.Since(generationStarted), generated.Status == "failed")
			}
			if accepted != nil {
				generated.Phase = "done"
				if generated.Status == "failed" {
					generated.Phase = "failed"
				}
				logStage(task.ID, "生成", time.Since(generationStarted), accepted.Calls.Load())
				// The worker commits the result and releases this execution in
				// one critical section after processRun returns.
				accepted.generated, accepted.base = &generated, &task
				return
			}
			mu.Lock()
			if !isCurrent(accepted) {
				mu.Unlock()
				return
			}
			previousActive := conversations[task.ConversationID].ActiveRunID
			runs[task.ID] = generated
			finishReply(task.ConversationID, task.ReplyMessageID, generated)
			if accepted != nil {
				accepted.Latency.mark("work_save_begin")
			}
			if err := persist("legacy_result", task.ConversationID, []string{task.ID}, task.ReplyMessageID); err != nil {
				log.Printf("保存任务失败: %v", err)
				generated = task
				generated.Status, generated.Phase, generated.Result = "failed", "failed", "回复保存失败，请重试。"
				runs[task.ID] = generated
				finishReply(task.ConversationID, task.ReplyMessageID, generated)
				c := conversations[task.ConversationID]
				c.ActiveRunID = previousActive
				conversations[task.ConversationID] = c
				if err := persist("legacy_result_error", task.ConversationID, []string{task.ID}, task.ReplyMessageID); err != nil {
					log.Printf("保存失败状态失败: %v", err)
				}
			}
			if accepted != nil {
				accepted.Latency.mark("work_save_end")
			}
			mu.Unlock()
		}
		if accepted != nil {
			work(run, references.String())
		} else {
			legacyStarted = true
			go func() { defer legacyMeter.settle(); work(run, references.String()) }()
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(run)
		// fmt.Fprintln(w, input.Topic)
	}

	// Requests with a client message ID use the durable asynchronous protocol.
	// Older API clients without an ID retain their existing response contract.
	mux.HandleFunc("POST /api/runs", func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "请求内容过大或读取失败。", 413)
			return
		}
		var input writing.CreateRunInput
		if json.Unmarshal(body, &input) != nil {
			http.Error(w, "请求格式无效。", 400)
			return
		}
		if input.RequestedWritingMode != "" && input.RequestedWritingMode != "direct" && input.RequestedWritingMode != "outline" {
			http.Error(w, "写作方式无效，请选择自动、直接写完或先看提纲。", 422)
			return
		}
		if (input.TargetRunID == "") != (input.TargetDocumentVersion == 0) || input.TargetDocumentVersion < 0 ||
			(input.TargetRunID != "" && input.NewTask) ||
			(input.TargetRunID != "" && input.ClientMessageID == "") {
			http.Error(w, "请提供有效的稿件和版本。", 422)
			return
		}
		if input.TargetRunID != "" && (strings.TrimSpace(input.Source) != "" || len(input.Materials)+len(input.MaterialIDs)+len(input.SourceIDs)+len(input.TopicIDs) > 0) {
			http.Error(w, "指定稿件修改时请先移除新增原文和附件。", 422)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if err := checkFiles(options.membership, auth.CurrentUser(r.Context()), len(input.Materials)+len(input.MaterialIDs)); err != nil {
			quotaHTTP(w, err)
			return
		}
		if input.ClientMessageID == "" {
			meter, err := newOutputMeter(options.membership, auth.CurrentUser(r.Context()))
			if err != nil {
				quotaHTTP(w, err)
				return
			}
			processRun(w, r.WithContext(context.WithValue(r.Context(), legacyMeterKey{}, meter)))
			return
		}
		owner := auth.UserID(r.Context())
		if owner == "" {
			http.Error(w, "请先登录。", 401)
			return
		}
		if !clientIDPattern.MatchString(input.ClientMessageID) || input.ConversationID == "" || (input.QuickKind == "" && strings.TrimSpace(input.Topic) == "" && len(input.TopicIDs) == 0) {
			http.Error(w, "消息标识、对话或内容无效。", 422)
			return
		}
		if len(input.Materials)+len(input.MaterialIDs) > materials.MaxFiles {
			http.Error(w, "每次最多添加 5 个文件。", 422)
			return
		}
		if err := writing.ValidateMaterialSize(input.Source, input.Materials); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		// The run ID is assigned while holding mu below.
		hash := requestHash(input)
		resolved, resolveErr := hydrate(r.Context(), owner, input)
		if resolveErr != nil {
			http.Error(w, resolveErr.Error(), materialReferenceStatus(resolveErr))
			return
		}
		if _, err := quickTask(resolved); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		resolved.Topic = quickLabel(resolved)
		if strings.TrimSpace(resolved.Topic) == "" {
			http.Error(w, "请输入问题或写作要求。", 422)
			return
		}
		inputBytes := len(resolved.Topic) + len(resolved.Source)
		for _, material := range resolved.Materials {
			inputBytes += len(material.Text)
		}
		lockStarted := time.Now()
		mu.Lock()
		lockWait := time.Since(lockStarted)
		before, ok := conversations[input.ConversationID]
		if !ok || before.OwnerID != owner {
			mu.Unlock()
			http.Error(w, "对话不存在。", 404)
			return
		}
		for _, message := range before.Messages {
			if message.Role != "user" || message.ClientID != input.ClientMessageID {
				continue
			}
			run, exists := runs[message.RunID]
			if !exists || run.RequestHash != hash {
				mu.Unlock()
				http.Error(w, "此消息标识已用于不同内容，请重新发送。", 409)
				return
			}
			response := acceptedResponse(before, message, run)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(response)
			return
		}
		if conversationBusy(input.ConversationID) {
			mu.Unlock()
			http.Error(w, "当前对话仍在处理上一条消息，请稍后发送。", 409)
			return
		}
		if input.TargetRunID != "" {
			active, ok := writing.ActiveRun(before, runs)
			version := active.DocumentVersion
			if version == 0 {
				version = 1
			}
			if !ok || active.ID != input.TargetRunID || active.Status != "completed" || active.Result == "" || version != input.TargetDocumentVersion {
				mu.Unlock()
				http.Error(w, "当前稿件或版本已变化，请重新选择。", 409)
				return
			}
		}
		meter, meterErr := newOutputMeter(options.membership, auth.CurrentUser(r.Context()))
		if meterErr != nil {
			mu.Unlock()
			quotaHTTP(w, meterErr)
			return
		}
		id := strconv.Itoa(nextID)
		latency := newRunLatency(started, input.ClientMessageID, id, inputBytes, len(input.Materials)+len(input.MaterialIDs))
		latency.points["accept_lock_wait"] = lockWait.Microseconds()
		latency.mark("accept_lock_acquired")
		nextID++
		userID := appendMessage(input.ConversationID, "user", resolved.Topic, "", id, 0)
		replyID := appendMessage(input.ConversationID, "assistant", "正在接收消息…", "pending", id, 0)
		c := conversations[input.ConversationID]
		var user writing.Message
		for i := range c.Messages {
			if c.Messages[i].ID == userID {
				c.Messages[i].ClientID = input.ClientMessageID
				user = c.Messages[i]
			}
		}
		if len(before.Messages) == 0 && !before.TitleEdited {
			title := []rune(strings.TrimSpace(resolved.Topic))
			if len(title) > 24 {
				title = title[:24]
			}
			c.Title = string(title)
		}
		conversations[c.ID] = c
		run := writing.Run{ID: id, TaskID: id, OwnerID: owner, ConversationID: c.ID, ReplyMessageID: replyID,
			Topic: resolved.Topic, Status: "running", Phase: "accepted", RequestHash: hash, Materials: resolved.Materials, MaterialIDs: input.MaterialIDs, Source: resolved.Source}
		original := input
		original.ClientMessageID = ""
		run.RequestInput = &original
		runs[id] = run
		latency.mark("accept_save_begin")
		keepIDs := append(append(append([]string{}, input.MaterialIDs...), input.SourceIDs...), input.TopicIDs...)
		_, sqliteMaterials := options.materialRepo.(*store.SQLite)
		atomicMaterials := sqliteMaterials && options.applyChanges != nil
		changes, saveErr := collectChanges("accept", c.ID, []string{id}, []string{userID, replyID}, runs, conversations, nextID, nextConversationID)
		if saveErr == nil {
			if atomicMaterials {
				changes.MaterialOwner, changes.MaterialConversation, changes.KeepMaterialIDs = owner, c.ID, keepIDs
			}
			saveErr = commit(changes)
		}
		if saveErr != nil {
			meter.settle()
			delete(runs, id)
			nextID--
			conversations[c.ID] = before
			mu.Unlock()
			http.Error(w, "消息保存失败，请重试。", 500)
			return
		}
		if !atomicMaterials {
			for _, refID := range keepIDs {
				if err := options.materialRepo.KeepMaterial(context.WithoutCancel(r.Context()), owner, c.ID, refID); err != nil {
					log.Print("材料引用保留失败")
				}
			}
		}
		latency.mark("accept_save_end")
		stream := newMessageStream()
		stream.meter = meter
		stream.latency = latency
		streams[id] = stream
		execution := newRunExecution(r.Context(), replyID, stream, nil)
		if meter != nil {
			meter.cancel = execution.cancel
		}
		execution.input = &input
		executions[id] = execution
		response := acceptedResponse(c, user, run)
		mu.Unlock()
		logStage(id, "接收至保存", time.Since(started), 0)
		a := &acceptedMessage{UserID: userID, ReplyID: replyID, RunID: id, Stream: stream, Execution: execution, Started: started, Latency: latency}
		worker := r.Clone(acceptedContext(execution.ctx, a))
		worker.Body = io.NopCloser(bytes.NewReader(body))
		go func() {
			defer execution.cancel()
			defer meter.settle()
			rec := &discardResponse{header: make(http.Header)}
			processRun(rec, worker)
			a.first.Do(func() {
				mu.Lock()
				result := runs[id].Result
				mu.Unlock()
				if result != "" {
					logStage(id, "首段回复可发送", time.Since(started), a.Calls.Load())
				}
			})
			mu.Lock()
			if !isCurrent(a) {
				mu.Unlock()
				return
			}
			if a.generated != nil {
				meter.finish(a.generated, stream)
			}
			previousActive := conversations[input.ConversationID].ActiveRunID
			if a.generated != nil {
				runs[id] = *a.generated
				finishReply(input.ConversationID, replyID, *a.generated)
			}
			result := runs[id]
			failed := rec.status >= 400 || result.Status == "failed"
			if rec.status >= 400 {
				result.Status = "failed"
				result.Phase = "failed"
				c := conversations[input.ConversationID]
				for _, m := range c.Messages {
					if m.ID == replyID {
						if m.Kind == "incomplete" {
							result.Result = "回复未完成，请重新提交。"
						} else {
							result.Result = m.Content
						}
						break
					}
				}
				runs[id] = result
			} else if result.Phase == "accepted" {
				// Explicit memory commands can finish without a writing run.
				result.Status = "completed"
				result.Intent = "chat"
				result.Phase = "done"
				for _, m := range conversations[input.ConversationID].Messages {
					if m.ID == replyID {
						result.Result = m.Content
						break
					}
				}
				runs[id] = result
			}
			latency.mark("final_save_begin")
			if err := func() error {
				if a.committed {
					return nil
				}
				return persist("result", input.ConversationID, []string{id}, replyID)
			}(); err != nil {
				failed = true
				if a.base != nil {
					result = *a.base
				}
				result.Status = "failed"
				result.Phase = "failed"
				result.Result = "回复保存失败，请重试。"
				runs[id] = result
				finishReply(input.ConversationID, replyID, result)
				c := conversations[input.ConversationID]
				if c.ActiveRunID == id {
					c.ActiveRunID = previousActive
					conversations[c.ID] = c
				}
				if err := persist("result_error", input.ConversationID, []string{id}, replyID); err != nil {
					log.Printf("保存失败状态失败: %v", err)
				}
				log.Printf("任务 %s | 保存最终状态失败", id)
			}
			latency.mark("final_save_end")
			category := result.Intent
			if failed {
				category = "failed"
			}
			delete(streams, id)
			delete(executions, id)
			meter.settle()
			mu.Unlock()
			stream.end(failed)
			latency.finish(category, a.Calls.Load())
			logStage(id, "完整回复完成", time.Since(started), a.Calls.Load())
		}()
		latency.mark("response_202")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(response)
	})
	mux.HandleFunc("GET /api/conversations/{id}/messages/{client_id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		c, ok := conversations[r.PathValue("id")]
		if !ok || c.OwnerID != auth.UserID(r.Context()) {
			mu.Unlock()
			http.Error(w, "对话不存在。", 404)
			return
		}
		for _, m := range c.Messages {
			if m.Role == "user" && m.ClientID == r.PathValue("client_id") {
				if run, ok := runs[m.RunID]; ok {
					response := acceptedResponse(c, m, run)
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(response)
					return
				}
			}
		}
		mu.Unlock()
		http.Error(w, "尚未找到此消息。", 404)
	})
	mux.HandleFunc("GET /api/runs/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		run, ok := runs[r.PathValue("id")]
		if !ok || !ownsRun(r, run) {
			mu.Unlock()
			http.Error(w, "任务不存在。", 404)
			return
		}
		stream := streams[run.ID]
		if replyID := r.URL.Query().Get("reply_message_id"); replyID != "" {
			execution := executions[run.ID]
			if execution == nil || execution.replyID != replyID {
				var kind string
				for _, message := range conversations[run.ConversationID].Messages {
					if message.ID == replyID && message.RunID == run.ID && message.Role == "assistant" {
						kind = message.Kind
						break
					}
				}
				if kind == "" {
					mu.Unlock()
					http.Error(w, "回复不存在。", http.StatusNotFound)
					return
				}
				stream = newMessageStream()
				if kind == "cancelled" {
					stream.ended, stream.phase = true, "cancelled"
				} else {
					stream.end(kind == "error" || kind == "incomplete")
				}
			}
		}
		mu.Unlock()
		if stream == nil {
			stream = newMessageStream()
			stream.end(run.Status == "failed")
		}
		stream.serve(w, r)
	})
	mux.HandleFunc("POST /api/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ReplyID string `json:"reply_message_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil || !messageIDPattern.MatchString(input.ReplyID) {
			http.Error(w, "请提供有效的回复标识。", http.StatusBadRequest)
			return
		}
		id := r.PathValue("id")
		mu.Lock()
		run, ok := runs[id]
		if !ok || !ownsRun(r, run) || run.ConversationID == "" {
			mu.Unlock()
			http.Error(w, "任务不存在。", http.StatusNotFound)
			return
		}
		before := conversations[run.ConversationID]
		index := -1
		for i, m := range before.Messages {
			if m.ID == input.ReplyID && m.RunID == id && m.Role == "assistant" {
				index = i
				break
			}
		}
		if index < 0 {
			mu.Unlock()
			http.Error(w, "回复不存在。", http.StatusNotFound)
			return
		}
		respond := func() {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"run_id": id, "reply_message_id": input.ReplyID, "status": "cancelled"})
		}
		if before.Messages[index].Kind == "cancelled" {
			mu.Unlock()
			respond()
			return
		}
		execution := executions[id]
		if execution == nil || execution.replyID != input.ReplyID || before.Messages[index].Kind != "pending" {
			mu.Unlock()
			http.Error(w, "这条回复已结束或状态已变化，请刷新查看。", http.StatusConflict)
			return
		}
		// Freeze the text while committing the terminal state. No model exit is
		// awaited while holding the handler lock.
		stream := execution.stream
		stream.mu.Lock()
		updated := before
		updated.Messages = append([]writing.Message(nil), before.Messages...)
		updated.Messages[index].Kind = "cancelled"
		updated.Messages[index].Content = stream.text.String()
		updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		conversations[run.ConversationID] = updated
		if execution.prior != nil {
			runs[id] = *execution.prior
		} else {
			cancelled := run
			cancelled.Status, cancelled.Phase, cancelled.Result = "cancelled", "cancelled", ""
			if execution.input != nil {
				retry := *execution.input
				retry.ClientMessageID = ""
				cancelled.RetryInput = &retry
			}
			runs[id] = cancelled
		}
		// Once stopping has won the lock, the upstream must never resume,
		// even if the terminal snapshot cannot be saved.
		execution.cancel()
		if err := persist("cancel", run.ConversationID, []string{id}, input.ReplyID); err != nil {
			failed := updated
			failed.Messages = append([]writing.Message(nil), updated.Messages...)
			failed.Messages[index].Kind = "error"
			if strings.TrimSpace(failed.Messages[index].Content) != "" {
				failed.Messages[index].Kind = "incomplete"
			} else {
				failed.Messages[index].Content = "停止状态保存失败，请刷新查看。"
			}
			conversations[run.ConversationID] = failed
			if execution.prior != nil {
				runs[id] = *execution.prior
			} else {
				run.Status, run.Phase, run.Result = "failed", "failed", "停止状态保存失败，请刷新查看。"
				runs[id] = run
			}
			if retryErr := persist("cancel_error", run.ConversationID, []string{id}, input.ReplyID); retryErr != nil {
				log.Printf("保存停止失败状态失败: %v", retryErr)
			}
			stream.ended, stream.phase = true, "failed"
			stream.signal()
			stream.mu.Unlock()
			delete(executions, id)
			delete(streams, id)
			mu.Unlock()
			log.Printf("保存停止状态失败: %v", err)
			http.Error(w, "未确认停止状态，请刷新查看。", http.StatusInternalServerError)
			return
		}
		stream.ended, stream.phase = true, "cancelled"
		stream.signal()
		stream.mu.Unlock()
		delete(executions, id)
		delete(streams, id)
		mu.Unlock()
		respond()
	})

	mux.HandleFunc("POST /api/runs/{id}/outline-revisions", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input struct {
			Version  *int   `json:"outline_version"`
			Feedback string `json:"feedback"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Version == nil || strings.TrimSpace(input.Feedback) == "" {
			http.Error(w, "请填写提纲修改意见。", http.StatusBadRequest)
			return
		}
		mu.Lock()
		run, found := runs[id]
		if !found || !ownsRun(r, run) {
			mu.Unlock()
			http.Error(w, "找不到任务", http.StatusNotFound)
			return
		}
		if run.Status != "awaiting_outline_approval" || run.OutlineVersion != *input.Version || !currentTaskVersion(run) {
			mu.Unlock()
			http.Error(w, "提纲状态或版本已变更，请刷新页面。", http.StatusConflict)
			return
		}
		meter, meterErr := newOutputMeter(options.membership, auth.CurrentUser(r.Context()))
		if meterErr != nil {
			mu.Unlock()
			quotaHTTP(w, meterErr)
			return
		}
		defer meter.settle()
		personalizedModel, personalizeErr := personalize(options, moonshot, auth.UserID(r.Context()), input.Feedback, "create")
		if personalizeErr != nil {
			mu.Unlock()
			http.Error(w, "长期记忆读取失败，请重试。", 503)
			return
		}
		personalizedModel = trackedModel(personalizedModel, options.membership, auth.UserID(r.Context()), nil, nil)
		actionContext := writing.ContextFor(conversations[run.ConversationID], runs, false)
		actionContext = run.PromptContext(actionContext)
		actionModel := personalizedModel.WithContext(actionContext)
		var actionErr error
		run, actionErr = beginAction(run, input.Feedback)
		mu.Unlock()
		if actionErr != nil {
			http.Error(w, actionErr.Error(), 409)
			return
		}
		started := time.Now()
		decision, err := actionModel.ResolveTurn(input.Feedback, true, false)
		if err != nil || decision.Action != "revise_outline" {
			mu.Lock()
			failAction(run, "无法确定提纲修改要求，请补充具体修改意见。")
			mu.Unlock()
			http.Error(w, "无法确定提纲修改要求，请补充具体修改意见。", 422)
			return
		}
		updatedContext := actionContext
		updatedContext.EffectiveRequest = decision.EffectiveRequest
		_, words, _ := intentrules.CreateOptions(decision.EffectiveRequest)
		if !strings.Contains(decision.EffectiveRequest, "字") {
			words = run.TargetWords
		}
		revision, err := personalizedModel.WithContext(updatedContext).ReviseOutline(decision.EffectiveRequest, run.Outline, input.Feedback, run.Genre, words)
		writing.LogModelStage(id, "生成修订提纲", started, err)
		if err != nil {
			mu.Lock()
			failAction(run, "提纲修订失败，当前版本仍可使用。")
			mu.Unlock()
			http.Error(w, "提纲修订失败，当前版本仍可使用。", http.StatusBadGateway)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		current := runs[id]
		if current.Status != "awaiting_outline_approval" || current.OutlineVersion != *input.Version {
			failAction(run, "提纲状态或版本已变更，请刷新页面。")
			http.Error(w, "提纲状态或版本已变更，请刷新页面。", http.StatusConflict)
			return
		}
		if strings.Join(strings.Fields(revision.Outline), " ") == strings.Join(strings.Fields(current.Outline), " ") {
			failAction(run, "提纲没有实质改动，请补充具体修改意见。")
			http.Error(w, "提纲没有实质改动，请补充具体修改意见。", http.StatusUnprocessableEntity)
			return
		}
		updated := current
		if updated.OriginalRequest == "" {
			updated.OriginalRequest = current.Topic
		}
		updated.EffectiveRequest = decision.EffectiveRequest
		updated.TargetWords = words
		history := append([]writing.OutlineHistoryEntry(nil), current.OutlineHistory...)
		if len(history) == 0 && current.PreviousOutline != "" {
			history = append(history, writing.OutlineHistoryEntry{Version: current.OutlineVersion - 1, Text: current.PreviousOutline})
		}
		updated.OutlineHistory = append(history, writing.OutlineHistoryEntry{Version: current.OutlineVersion, Text: current.Outline})
		updated.PreviousOutline = current.Outline
		updated.Outline = revision.Outline
		if meter != nil {
			updated.Outline, updated.QuotaTruncated, err = meter.replacement(updated.Outline)
			if err != nil {
				failAction(run, "额度结算失败，请重试。")
				quotaHTTP(w, err)
				return
			}
		}
		updated.OutlineChanges = revision.Changes
		updated.OutlineVersion++
		updated.Research = webresearch.Clone(current.Research)
		updated.CitationWarnings = webresearch.ApplyCitations(updated.Research, updated.Outline)
		runs[id] = updated
		finishReply(updated.ConversationID, updated.ReplyMessageID, updated)
		if err := persist("outline_result", updated.ConversationID, []string{id}, updated.ReplyMessageID); err != nil {
			runs[id] = current
			failAction(run, "保存修订失败，当前版本仍可使用。")
			log.Printf("保存提纲修订失败: %v", err)
			http.Error(w, "保存修订失败，请重试。", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})

	startDraft := func(w http.ResponseWriter, r *http.Request, expectedStatus string) {
		id := r.PathValue("id")
		var input struct {
			Version *int `json:"outline_version"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Version == nil {
			http.Error(w, "请提供要确认的提纲版本。", http.StatusBadRequest)
			return
		}
		mu.Lock()
		run, found := runs[id]

		if !found || !ownsRun(r, run) {
			mu.Unlock()
			http.Error(w, "找不到任务", http.StatusNotFound)
			return
		}

		if run.Intent != "create" || run.Status != expectedStatus || run.OutlineVersion != *input.Version || strings.TrimSpace(run.Outline) == "" || !currentTaskVersion(run) {
			mu.Unlock()
			http.Error(w, "任务状态或提纲版本已变更，请刷新页面。", http.StatusConflict)
			return
		}
		meter, meterErr := newOutputMeter(options.membership, auth.CurrentUser(r.Context()))
		if meterErr != nil {
			mu.Unlock()
			quotaHTTP(w, meterErr)
			return
		}

		personalizedModel, personalizeErr := personalize(options, moonshot, auth.UserID(r.Context()), run.Requirements(), "create")
		if personalizeErr != nil {
			meter.settle()
			mu.Unlock()
			http.Error(w, "长期记忆读取失败，请重试。", 503)
			return
		}
		personalizedModel = trackedModel(personalizedModel, options.membership, auth.UserID(r.Context()), nil, nil)
		approved := run
		var actionErr error
		approved, actionErr = beginAction(run, fmt.Sprintf("确认提纲 V%d，生成正文", run.OutlineVersion))
		if actionErr != nil {
			meter.settle()
			mu.Unlock()
			http.Error(w, actionErr.Error(), 409)
			return
		}
		approved.Status = "running"
		approved.Phase = "generating"
		approved.Result = ""
		approved.QuotaTruncated = false
		approved.QuotaIssue = nil
		runs[id] = approved

		if err := persist("draft_start", approved.ConversationID, []string{id}, approved.ReplyMessageID); err != nil {
			meter.settle()
			runs[id] = run
			failAction(approved, "无法保存正文生成状态，请重试。")
			mu.Unlock()
			log.Printf("保存正文生成状态失败: %v", err)
			http.Error(w, "无法保存正文生成状态，请重试。", http.StatusInternalServerError)
			return
		}
		draftContext := writing.ContextFor(conversations[run.ConversationID], runs, false)
		stream := newMessageStream()
		stream.meter = meter
		stream.stage("generating")
		streams[id] = stream
		execution := newRunExecution(r.Context(), approved.ReplyMessageID, stream, &run)
		if meter != nil {
			meter.cancel = execution.cancel
		}
		executions[id] = execution
		draftModel := personalizedModel.WithContext(approved.PromptContext(draftContext)).WithExecution(execution.ctx, stream.appendText)
		mu.Unlock()
		go func(task writing.Run) {
			defer execution.cancel()
			defer meter.settle()
			task.Research = webresearch.Clone(task.Research)
			generated := writing.GenerateDraft(task, draftModel)
			mu.Lock()
			if executions[task.ID] != execution {
				mu.Unlock()
				return
			}
			meter.finish(&generated, stream)
			generated.Phase = "done"
			if generated.Status == "failed" {
				generated.Phase = "failed"
			}
			previousActive := conversations[task.ConversationID].ActiveRunID
			runs[task.ID] = generated
			finishReply(task.ConversationID, task.ReplyMessageID, generated)
			if err := persist("draft_result", task.ConversationID, []string{task.ID}, task.ReplyMessageID); err != nil {
				log.Printf("保存任务失败: %v", err)
				generated = task
				generated.Status, generated.Phase, generated.Result = "failed", "failed", "正文保存失败，请重试。"
				runs[task.ID] = generated
				finishReply(task.ConversationID, task.ReplyMessageID, generated)
				c := conversations[task.ConversationID]
				c.ActiveRunID = previousActive
				conversations[task.ConversationID] = c
				if err := persist("draft_result_error", task.ConversationID, []string{task.ID}, task.ReplyMessageID); err != nil {
					log.Printf("保存失败状态失败: %v", err)
				}
			}
			if streams[task.ID] == stream {
				delete(streams, task.ID)
			}
			delete(executions, task.ID)
			meter.settle()
			mu.Unlock()
			stream.end(generated.Status == "failed")
		}(approved)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]string{"run_id": id, "reply_message_id": approved.ReplyMessageID})
	}
	mux.HandleFunc("POST /api/runs/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		startDraft(w, r, "awaiting_outline_approval")
	})
	mux.HandleFunc("POST /api/runs/{id}/retry-draft", func(w http.ResponseWriter, r *http.Request) {
		startDraft(w, r, "failed")
	})

	return membershipGuard(mux, options.membership)
}
