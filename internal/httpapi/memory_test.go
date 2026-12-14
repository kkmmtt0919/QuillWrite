package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func TestMemoryEditsPersistAndIsolate(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	requests := make(chan []model.ChatMessage, 40)
	failNext := false
	http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
		var data struct {
			Messages []model.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			return nil, err
		}
		requests <- data.Messages
		system := data.Messages[0].Content
		input := data.Messages[len(data.Messages)-1].Content
		content := "回答"
		if strings.Contains(system, "续轮解析器") {
			action, requirements := "chat", ""
			if strings.Contains(input, "300字") {
				action, requirements = "revise_draft", "写一篇面向新生的300字校园介绍，语气正式"
			}
			if strings.Contains(input, "轻松") {
				action, requirements = "revise_draft", "写一篇面向新生的300字校园介绍，语气轻松"
			}
			if strings.Contains(input, "加个案例") {
				action, requirements = "revise_draft", "写一篇面向新生的300字校园介绍，语气轻松，加个案例"
			}
			payload, _ := json.Marshal(model.TurnDecision{Action: action, EffectiveRequest: requirements})
			content = string(payload)
		} else if strings.Contains(system, "完整新版正文") {
			if failNext {
				failNext = false
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
			}
			content = "新版校园介绍"
		}
		payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
	})
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	runs := map[string]writing.Run{"1": {ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1", Status: "completed", Intent: "create", Topic: "写一篇面向新生的500字校园介绍，语气正式", OriginalRequest: "写一篇面向新生的500字校园介绍，语气正式", EffectiveRequest: "写一篇面向新生的500字校园介绍，语气正式", TargetWords: 500, Result: "原稿的第二段完整内容", Outline: "校园提纲", DocumentVersion: 1}}
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "1", Messages: []writing.Message{{ID: "m1", Role: "user", Content: runs["1"].Topic, RunID: "1"}, {ID: "m2", Role: "assistant", Kind: "reply", RunID: "1", Content: runs["1"].Result}}}, "c2": {ID: "c2", OwnerID: "bob", Messages: []writing.Message{}}}
	makeHandler := func(next int) http.Handler {
		return NewConversationHandler(runs, next, conversations, 3, model.Moonshot{}, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int) error {
			return db.Save(store.RunSnapshot{Runs: r, NextID: n, Conversations: c, NextConversationID: nc})
		})
	}
	h := makeHandler(2)
	request := func(owner, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	read := func() struct {
		Conversation writing.Conversation   `json:"conversation"`
		Runs         map[string]writing.Run `json:"runs"`
	} {
		var data struct {
			Conversation writing.Conversation   `json:"conversation"`
			Runs         map[string]writing.Run `json:"runs"`
		}
		w := request("alice", "GET", "/api/conversations/c1", "")
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	post := func(topic string, newTask bool) writing.Run {
		body, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c1", Topic: topic, NewTask: newTask})
		w := request("alice", "POST", "/api/runs", string(body))
		if w.Code != 201 {
			t.Fatalf("post %s: %d %s", topic, w.Code, w.Body)
		}
		var run writing.Run
		json.Unmarshal(w.Body.Bytes(), &run)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			data := read()
			run = data.Runs[run.ID]
			if run.Status != "running" {
				return run
			}
			time.Sleep(time.Millisecond * 5)
		}
		t.Fatal("generation timed out")
		return run
	}
	first := post("改成300字", false)
	if first.EffectiveRequest != "写一篇面向新生的300字校园介绍，语气正式" || first.TargetWords != 300 || first.ParentRunID != "1" || first.DocumentVersion != 2 {
		t.Fatal("constraints/version lost", first)
	}
	<-requests
	generation := <-requests
	if !strings.Contains(generation[0].Content, "原稿的第二段完整内容") || !strings.Contains(generation[0].Content, `"effective_request":"写一篇面向新生的300字校园介绍，语气正式"`) {
		t.Fatal("model did not receive current full draft/effective requirements")
	}
	// Reload through SQLite and reconstruct the handler, as on restart.
	snapshot, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	runs = snapshot.Runs
	conversations = snapshot.Conversations
	h = makeHandler(snapshot.NextID)
	second := post("语气再轻松一点", false)
	if second.TargetWords != 300 || !strings.Contains(second.EffectiveRequest, "300字") || second.DocumentVersion != 3 || second.TaskID != "1" {
		t.Fatal("restart lost accumulated constraints", second)
	}
	<-requests
	generation = <-requests
	if !strings.Contains(generation[0].Content, "新版校园介绍") || !strings.Contains(generation[0].Content, "语气轻松") {
		t.Fatal("wrong revised context")
	}
	failNext = true
	failed := post("加个案例", false)
	<-requests
	<-requests
	if failed.Status != "failed" || read().Conversation.ActiveRunID != second.ID || read().Runs[second.ID].Result != "新版校园介绍" {
		t.Fatal("failed edit replaced usable draft")
	}
	if w := request("bob", "PATCH", "/api/conversations/c1/memory", `{"enabled":false,"recent_turns":2}`); w.Code != 404 {
		t.Fatal("foreign settings accessible")
	}
	if w := request("alice", "PATCH", "/api/conversations/c1/memory", `{"enabled":false,"recent_turns":0}`); w.Code != 422 {
		t.Fatal("invalid rounds accepted")
	}
	if w := request("alice", "PATCH", "/api/conversations/c1/memory", `{"enabled":false,"recent_turns":2}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	post("你好", false)
	isolated := <-requests
	if len(isolated) != 2 || strings.Contains(isolated[0].Content, "校园") {
		t.Fatal("disabled memory leaked context")
	}
	if w := request("alice", "PATCH", "/api/conversations/c1/memory", `{"enabled":true,"recent_turns":2}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	post("你好", true)
	isolated = <-requests
	if len(isolated) != 2 || strings.Contains(isolated[0].Content, "校园") {
		t.Fatal("new task leaked old task")
	}
	w := request("bob", "POST", "/api/runs", `{"conversation_id":"c2","topic":"你好"}`)
	if w.Code != 201 {
		t.Fatal(w.Body)
	}
	select {
	case isolated = <-requests:
		if len(isolated) != 2 || strings.Contains(isolated[0].Content, "校园") {
			t.Fatal("cross-user memory leak")
		}
	case <-time.After(time.Second):
		t.Fatal("no response")
	}
	// Wait for the asynchronous foreign chat to finish before restoring transport.
	for i := 0; i < 100; i++ {
		w = request("bob", "GET", "/api/conversations/c2", "")
		if !strings.Contains(w.Body.String(), `"kind":"pending"`) {
			break
		}
		time.Sleep(time.Millisecond * 5)
	}
}

func TestNaturalOutlineRevisionAndApproval(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
		var data struct {
			Messages []model.ChatMessage `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&data)
		system := data.Messages[0].Content
		input := data.Messages[len(data.Messages)-1].Content
		content := "确认后的正文"
		if strings.Contains(system, "续轮解析器") {
			action := "revise_outline"
			if strings.Contains(input, "确认") {
				action = "approve"
			}
			b, _ := json.Marshal(model.TurnDecision{Action: action, EffectiveRequest: "写一篇面向新生的300字校园介绍，增加食堂案例"})
			content = string(b)
		} else if strings.Contains(system, "修改提纲") {
			content = `{"outline":"提纲V2：包含食堂案例","changes":"增加案例"}`
		} else if !strings.Contains(input, "300字") || !strings.Contains(input, "食堂案例") {
			t.Error("draft lost revised requirements or outline", input)
		}
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})
	runs := map[string]writing.Run{"1": {ID: "1", TaskID: "1", ConversationID: "c1", Intent: "create", Status: "awaiting_outline_approval", Topic: "800字校园介绍", OriginalRequest: "800字校园介绍", EffectiveRequest: "800字校园介绍", Outline: "提纲V1", OutlineVersion: 1, TargetWords: 800}}
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", ActiveRunID: "1", Messages: []writing.Message{{ID: "m1", Role: "user", RunID: "1", Content: "800字校园介绍"}, {ID: "m2", Role: "assistant", RunID: "1", Kind: "outline", Content: "提纲V1"}}}}
	h := NewConversationHandler(runs, 2, conversations, 2, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	post := func(topic string) writing.Run {
		b, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c1", Topic: topic})
		w := request("POST", "/api/runs", string(b))
		if w.Code != 201 {
			t.Fatal(w.Code, w.Body)
		}
		var run writing.Run
		json.Unmarshal(w.Body.Bytes(), &run)
		for i := 0; i < 100; i++ {
			w = request("GET", "/api/runs/"+run.ID, "")
			json.Unmarshal(w.Body.Bytes(), &run)
			if run.Status != "running" {
				return run
			}
			time.Sleep(time.Millisecond * 5)
		}
		t.Fatal("timed out")
		return run
	}
	revised := post("改成300字，增加食堂案例")
	if revised.Status != "awaiting_outline_approval" || revised.OutlineVersion != 2 || revised.PreviousOutline != "提纲V1" || revised.TargetWords != 300 {
		t.Fatal("outline revision lost state", revised)
	}
	if w := request("POST", "/api/runs/1/approve", `{"outline_version":1}`); w.Code != 409 {
		t.Fatal("superseded outline was approved", w.Code)
	}
	draft := post("确认这版，生成正文")
	if draft.Status != "completed" || draft.Result != "确认后的正文" || draft.TargetWords != 300 || draft.ParentRunID != revised.ID || draft.DocumentVersion != 1 {
		t.Fatal("natural confirmation failed", draft)
	}
}
