package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/memory"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func TestLongTermMemoryCommandsSettingsAndCrossConversationUse(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	requests := make(chan []model.ChatMessage, 100)
	decision := model.MemoryDecision{Action: "upsert", Kind: "preference", Scope: "writing", Key: "语气", Value: "口语化"}
	http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
		var data struct {
			Messages []model.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			return nil, err
		}
		requests <- data.Messages
		system := data.Messages[0].Content
		content := "生成正文"
		switch {
		case strings.Contains(system, "长期记忆指令解析器"):
			b, _ := json.Marshal(decision)
			content = string(b)
		case strings.Contains(system, "意图分类器"):
			content = `{"intent":"chat","base_material":0,"reference_materials":[]}`
		case strings.Contains(system, "续轮解析器"):
			content = `{"action":"chat"}`
		}
		payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
	})
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	runs := map[string]writing.Run{"seed": {ID: "seed", TaskID: "seed", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "completed", Topic: "旧稿", Result: "已有稿件"}}
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "seed", Messages: []writing.Message{}}, "c2": {ID: "c2", OwnerID: "alice", Messages: []writing.Message{}}, "b1": {ID: "b1", OwnerID: "bob", Messages: []writing.Message{}}}
	failMemorySave := false
	h := NewConversationHandler(runs, 1, conversations, 4, model.Moonshot{}, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int) error {
		return db.Save(store.RunSnapshot{Runs: r, NextID: n, Conversations: c, NextConversationID: nc})
	}, WithLongTermMemory(db, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int, owner string, change memory.Change) error {
		if failMemorySave {
			return errors.New("simulated save failure")
		}
		return db.SaveWithMemory(store.RunSnapshot{Runs: r, NextID: n, Conversations: c, NextConversationID: nc}, owner, change)
	}))
	request := func(owner, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	must := func(owner, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := request(owner, method, path, body)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	postCommand := func(topic string, status int) {
		t.Helper()
		body, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c1", Topic: topic})
		must("alice", "POST", "/api/runs", string(body), status)
	}
	list := func(owner string) []memory.Entry {
		t.Helper()
		w := must(owner, "GET", "/api/user-memory", "", 200)
		var data struct {
			Entries []memory.Entry `json:"entries"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data.Entries
	}
	postRun := func(owner, conversation, topic, source string) []model.ChatMessage {
		t.Helper()
		for len(requests) > 0 {
			<-requests
		}
		body, _ := json.Marshal(writing.CreateRunInput{ConversationID: conversation, Topic: topic, Source: source, NewTask: true})
		w := must(owner, "POST", "/api/runs", string(body), 201)
		var run writing.Run
		json.Unmarshal(w.Body.Bytes(), &run)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			w = must(owner, "GET", "/api/runs/"+run.ID, "", 200)
			json.Unmarshal(w.Body.Bytes(), &run)
			if run.Status != "running" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if run.Status != "completed" {
			t.Fatal("run failed", run)
		}
		var last []model.ChatMessage
		for len(requests) > 0 {
			last = <-requests
		}
		return last
	}
	postCommand("记住：我平时喜欢口语化", 201)
	entries := list("alice")
	if len(entries) != 1 || entries[0].SourceConversationID != "c1" || !entries[0].SourceAvailable {
		t.Fatal("explicit command not saved with source", entries)
	}
	id := entries[0].ID
	var detail struct {
		Conversation writing.Conversation `json:"conversation"`
	}
	json.Unmarshal(must("alice", "GET", "/api/conversations/c1", "", 200).Body.Bytes(), &detail)
	if detail.Conversation.ActiveRunID != "seed" || len(detail.Conversation.Messages) != 2 || detail.Conversation.Messages[1].Kind != "memory" {
		t.Fatal("memory command changed writing task", detail)
	}
	if ctx := writing.ContextFor(detail.Conversation, runs, false); len(ctx.History) != 0 {
		t.Fatal("memory command leaked into recent history")
	}
	decision.Value = "简洁"
	postCommand("记住：我现在更喜欢简洁", 201)
	entries = list("alice")
	if len(entries) != 1 || entries[0].ID != id || entries[0].Value != "简洁" {
		t.Fatal("update duplicated preference", entries)
	}
	if len(list("bob")) != 0 {
		t.Fatal("other account saw memory")
	}
	must("bob", "PATCH", "/api/user-memory/"+id, `{"kind":"profile","scope":"general","key":"称呼","value":"盗改"}`, 404)
	must("bob", "DELETE", "/api/user-memory/"+id, "", 404)
	must("alice", "POST", "/api/user-memory", `{"kind":"guess","scope":"general","key":"职业","value":"教师"}`, 422)
	must("alice", "PATCH", "/api/user-memory/settings", `{}`, 400)
	before := len(requests)
	postCommand("查看长期记忆", 201)
	if len(requests) != before {
		t.Fatal("list should not call provider")
	}
	// New conversations use defaults, without bringing the source chat along.
	generated := postRun("alice", "c2", "写一篇200字的小红书文案，这次请正式详细一点", "")
	if len(generated) != 2 || !strings.Contains(generated[0].Content, `"value":"简洁"`) || !strings.Contains(generated[1].Content, "正式详细一点") || strings.Contains(generated[0].Content, "已有稿件") {
		t.Fatal("cross-chat retrieval/priority failed", generated)
	}
	must("alice", "PATCH", "/api/user-memory/settings", `{"enabled":false}`, 204)
	generated = postRun("alice", "c2", "写一篇200字的小红书文案", "")
	if strings.Contains(generated[0].Content, "用户明确保存的长期记忆") || len(list("alice")) != 1 {
		t.Fatal("off should retain records but stop injection")
	}
	generated = postRun("bob", "b1", "写一篇200字的小红书文案", "")
	if strings.Contains(generated[0].Content, "用户明确保存的长期记忆") {
		t.Fatal("cross-owner prompt leakage")
	}
	must("alice", "PATCH", "/api/user-memory/settings", `{"enabled":true}`, 204)
	// Quoted/attached writing text never enters the explicit memory parser.
	generated = postRun("alice", "c2", "记住：这是待改写材料", "小说人物自述：我是教师。")
	if strings.Contains(generated[0].Content, "长期记忆指令解析器") || len(list("alice")) != 1 {
		t.Fatal("material parsed as personal memory")
	}
	// An ambiguous temporary command continues normally and saves no new record.
	decision = model.MemoryDecision{Action: "none"}
	postRun("alice", "c2", "记住这篇300字", "")
	if len(list("alice")) != 1 {
		t.Fatal("temporary task saved")
	}
	decision = model.MemoryDecision{Action: "forget", IDs: []string{"foreign"}}
	postCommand("忘记语气", 422)
	if len(list("alice")) != 1 {
		t.Fatal("forged deletion changed data")
	}
	failMemorySave = true
	decision = model.MemoryDecision{Action: "upsert", Kind: "profile", Scope: "general", Key: "职业", Value: "教师"}
	postCommand("记住：我是教师", 500)
	failMemorySave = false
	if len(list("alice")) != 1 {
		t.Fatal("failed acknowledgement left hidden write")
	}
	decision = model.MemoryDecision{Action: "forget", IDs: []string{id}}
	postCommand("忘记我的语气偏好", 201)
	if len(list("alice")) != 0 {
		t.Fatal("forget not persisted")
	}
	generated = postRun("alice", "c2", "写一篇200字的小红书文案", "")
	if strings.Contains(generated[0].Content, `"value":"简洁"`) {
		t.Fatal("forgotten memory reinjected")
	}
	decision = model.MemoryDecision{Action: "upsert", Kind: "preference", Scope: "writing", Key: "语气", Value: "克制"}
	postCommand("记住：我喜欢克制的表达", 201)
	must("alice", "DELETE", "/api/conversations/c1", "", 204)
	entries = list("alice")
	if len(entries) != 1 || entries[0].SourceAvailable {
		t.Fatal("default chat deletion should retain memory", entries)
	}
	// A second source can be removed together with its memory, atomically.
	body, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c2", Topic: "记住：我喜欢自然的表达"})
	must("alice", "POST", "/api/runs", string(body), 201)
	failMemorySave = true
	must("alice", "DELETE", "/api/conversations/c2?delete_memories=true", "", 500)
	failMemorySave = false
	must("alice", "GET", "/api/conversations/c2", "", 200)
	if len(list("alice")) != 1 {
		t.Fatal("failed source deletion lost memory")
	}
	must("alice", "DELETE", "/api/conversations/c2?delete_memories=true", "", 204)
	if len(list("alice")) != 0 {
		t.Fatal("optional source cleanup failed")
	}
}
