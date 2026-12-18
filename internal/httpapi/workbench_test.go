package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestTargetedDocumentRevision(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	var calls atomic.Int64
	requests := make(chan string, 4)
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		requests <- string(body)
		var out strings.Builder
		streamChunk(&out, "缩短后的正文")
		out.WriteString("data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(out.String()))}, nil
	})}
	runs := map[string]writing.Run{"1": {
		ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1",
		Intent: "create", Status: "completed", Result: "保留的原稿", Topic: "写通知",
		OriginalRequest: "写通知", DocumentVersion: 2, WritingMode: "direct",
	}}
	conversations := map[string]writing.Conversation{"c1": {
		ID: "c1", OwnerID: "alice", ActiveRunID: "1",
		Memory: &writing.MemorySettings{Enabled: false},
	}}
	h := NewConversationHandler(runs, 2, conversations, 2, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	request := func(method, path, body, owner string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		body, owner string
		status      int
	}{
		{`{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"改短","requested_writing_mode":"invalid"}`, "alice", 422},
		{`{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"改短","target_run_id":"1","target_document_version":1}`, "alice", 409},
		{`{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"改短","target_run_id":"2","target_document_version":2}`, "alice", 409},
		{`{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"改短","target_run_id":"1","target_document_version":2}`, "bob", 404},
		{`{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"改短","target_run_id":"1","target_document_version":2,"source":"另一份原文"}`, "alice", 422},
	} {
		w := request("POST", "/api/runs", tc.body, tc.owner)
		if w.Code != tc.status {
			t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body)
		}
	}
	w := request("POST", "/api/runs", `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"改短","target_run_id":"1","target_document_version":2}`, "alice")
	if w.Code != 202 {
		t.Fatalf("accept: %d %s", w.Code, w.Body)
	}
	var receipt map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w = request("GET", "/api/runs/"+receipt["run_id"], "", "alice")
		var run writing.Run
		if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
			t.Fatal(err)
		}
		if run.Status == "completed" {
			if run.ParentRunID != "1" || run.DocumentVersion != 3 || run.Result != "缩短后的正文" || run.Action != "revise_draft" || run.RequestInput == nil {
				t.Fatalf("unexpected revision: %+v", run)
			}
			if calls.Load() != 1 {
				t.Fatalf("model calls: %d", calls.Load())
			}
			if body := <-requests; !strings.Contains(body, "保留的原稿") || !strings.Contains(body, "改短") {
				t.Fatal("original draft or instruction missing from model request")
			}
			return
		}
		if run.Status == "failed" {
			t.Fatalf("revision failed: %+v", run)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("revision did not finish")
}

func TestWorkbenchLandscapeRoute(t *testing.T) {
	t.Chdir("../..")
	h := NewHandler(map[string]writing.Run{}, 1, model.Moonshot{}, func(map[string]writing.Run, int) error { return nil })
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/assets/landscape.png", 200}, {"/assets/", 404}, {"/assets/other.png", 404},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.status {
			t.Fatalf("%s: %d", tc.path, w.Code)
		}
		if tc.status == 200 && (!strings.HasPrefix(w.Header().Get("Content-Type"), "image/png") || w.Body.Len() < 100) {
			t.Fatal("landscape is not a PNG")
		}
	}
}

func TestNewWritingModeFlows(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	for _, tc := range []struct {
		name, topic, requested, status, mode string
		calls                                int64
	}{
		{"leave", "明天请假，帮我写个请假条。", "", "completed", "direct", 1},
		{"direct", "直接给我 800 字正文，不要提纲。", "", "completed", "direct", 1},
		{"outline", "写 200 字，先列提纲。", "", "awaiting_outline_approval", "outline", 1},
		{"long", "写一篇401字的散文", "", "awaiting_outline_approval", "outline", 1},
		{"option", "写一篇文章", "direct", "completed", "direct", 1},
		{"conflict", "写一篇文章，先列提纲", "direct", "failed", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				var body strings.Builder
				streamChunk(&body, "测试输出")
				body.WriteString("data: [DONE]\n\n")
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body.String()))}, nil
			})}
			h := NewConversationHandler(map[string]writing.Run{}, 1, map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}, 2,
				model.Moonshot{}.WithHTTPClient(client), func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
			req := func(method, path, body string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, path, strings.NewReader(body))
				r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			input, _ := json.Marshal(map[string]any{"conversation_id": "c1", "client_message_id": "0123456789abcdef", "topic": tc.topic, "requested_writing_mode": tc.requested})
			w := req("POST", "/api/runs", string(input))
			var receipt map[string]string
			if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil {
				t.Fatalf("accept %d %s", w.Code, w.Body)
			}
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				w = req("GET", "/api/runs/"+receipt["run_id"], "")
				var run writing.Run
				if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
					t.Fatal(err)
				}
				if run.Status == "completed" || run.Status == "awaiting_outline_approval" || run.Status == "failed" {
					if run.Status != tc.status || run.WritingMode != tc.mode || calls.Load() != tc.calls {
						t.Fatalf("status=%s mode=%s calls=%d, want %s %s %d", run.Status, run.WritingMode, calls.Load(), tc.status, tc.mode, tc.calls)
					}
					return
				}
				time.Sleep(time.Millisecond)
			}
			t.Fatal("writing did not finish")
		})
	}
}
