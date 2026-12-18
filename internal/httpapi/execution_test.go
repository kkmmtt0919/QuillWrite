package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

type controlledGeneration struct {
	ctx     context.Context
	release chan struct{}
	done    chan struct{}
	once    sync.Once
}

func TestCancelStopsSearch(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	searchStarted, searchStopped := make(chan struct{}), make(chan struct{})
	var searchStartedOnce, searchStoppedOnce sync.Once
	modelClient := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		var body strings.Builder
		streamChunk(&body, `{"action":"chat","intent":"chat","need_search":true,"recent":true,"queries":["最近事件"]}`+"\n")
		fmt.Fprint(&body, "data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body.String()))}, nil
	})}
	web := webresearch.NewClient("")
	web.DeepSeekAPIKey = "test-only"
	web.HTTP = &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		searchStartedOnce.Do(func() { close(searchStarted) })
		<-r.Context().Done()
		searchStoppedOnce.Do(func() { close(searchStopped) })
		return nil, r.Context().Err()
	})}
	h := NewConversationHandler(map[string]writing.Run{}, 1, map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}, 2,
		model.Moonshot{}.WithHTTPClient(modelClient), func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil }, WithWebResearch(web, flowWebSettings{}))
	request := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("/api/runs", `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"最近事件有什么新进展"}`)
	var receipt map[string]string
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil {
		t.Fatalf("start %d %s", w.Code, w.Body)
	}
	select {
	case <-searchStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("search did not start")
	}
	w = request("/api/runs/"+receipt["run_id"]+"/cancel", fmt.Sprintf(`{"reply_message_id":%q}`, receipt["reply_message_id"]))
	if w.Code != 200 {
		t.Fatalf("cancel %d %s", w.Code, w.Body)
	}
	select {
	case <-searchStopped:
	case <-time.After(3 * time.Second):
		t.Fatal("search was not cancelled")
	}
}

func TestInterruptedChatKeepsPartialWithoutRetry(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	var calls atomic.Int64
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		var body strings.Builder
		streamChunk(&body, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
		streamChunk(&body, "只写了一部分")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body.String()))}, nil
	})}
	runs := map[string]writing.Run{}
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	h := NewConversationHandler(runs, 1, conversations, 2, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := request("POST", "/api/runs", `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"你好"}`)
	if w.Code != 202 {
		t.Fatalf("start %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var data struct {
			Conversation writing.Conversation   `json:"conversation"`
			Runs         map[string]writing.Run `json:"runs"`
		}
		json.Unmarshal(request("GET", "/api/conversations/c1", "").Body.Bytes(), &data)
		if len(data.Conversation.Messages) == 2 && data.Conversation.Messages[1].Kind == "incomplete" && data.Runs["1"].Status == "failed" {
			if data.Conversation.Messages[1].Content != "只写了一部分" || data.Runs["1"].Status != "failed" || calls.Load() != 1 {
				t.Fatalf("unexpected partial: %+v %+v calls=%d", data.Conversation, data.Runs, calls.Load())
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("interrupted chat was not marked incomplete")
}

func (g *controlledGeneration) finish() { g.once.Do(func() { close(g.release) }) }

type executionFixture struct {
	t          *testing.T
	server     *httptest.Server
	requests   chan *controlledGeneration
	failSave   atomic.Bool
	pauseFirst atomic.Bool
}

func newExecutionFixture(t *testing.T, outline bool) *executionFixture {
	t.Helper()
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	f := &executionFixture{t: t, requests: make(chan *controlledGeneration, 8)}
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		g := &controlledGeneration{ctx: r.Context(), release: make(chan struct{}), done: make(chan struct{})}
		rd, wr := io.Pipe()
		f.requests <- g
		go func() {
			defer close(g.done)
			defer wr.Close()
			if f.pauseFirst.Load() {
				<-g.release
			}
			streamChunk(wr, "已写的部分")
			<-g.release // Deliberately allow a late upstream response after cancellation.
			streamChunk(wr, "，完整结束")
			fmt.Fprint(wr, "data: [DONE]\n\n")
		}()
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: rd}, nil
	})}
	runs := map[string]writing.Run{}
	c := writing.Conversation{ID: "c1", OwnerID: "alice"}
	if outline {
		runs["1"] = writing.Run{ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "awaiting_outline_approval", Outline: "原提纲", OutlineVersion: 2, Topic: "写文章", ReplyMessageID: "c1-m1"}
		c.ActiveRunID = "1"
		c.Messages = []writing.Message{{ID: "c1-m1", Role: "assistant", Kind: "outline", RunID: "1", Content: "原提纲", OutlineVersion: 2}}
	}
	next := 1
	if outline {
		next = 2
	}
	h := NewConversationHandler(runs, next, map[string]writing.Conversation{"c1": c}, 2, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error {
			if f.failSave.Load() {
				return errors.New("test save failure")
			}
			return nil
		})
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := r.Header.Get("X-Test-User")
		if user == "" {
			user = "alice"
		}
		h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: user})))
	}))
	t.Cleanup(f.server.Close)
	return f
}

func TestCancelBeforeFirstText(t *testing.T) {
	f := newExecutionFixture(t, false)
	f.pauseFirst.Store(true)
	first := f.start("/api/runs", `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"写一份小红书文案"}`)
	g := f.generation()
	if code := f.cancel(first, "alice"); code != 200 {
		t.Fatalf("cancel: %d", code)
	}
	c, runs := f.read()
	last := c.Messages[len(c.Messages)-1]
	if last.Kind != "cancelled" || last.Content != "" || runs[first["run_id"]].Status != "cancelled" {
		t.Fatalf("bad early cancellation: %+v %+v", last, runs)
	}
	g.finish()
	select {
	case <-g.done:
	case <-time.After(3 * time.Second):
		t.Fatal("late upstream did not finish")
	}
}

func TestCancelAndCompletionChooseOneTerminalState(t *testing.T) {
	f := newExecutionFixture(t, false)
	for i := 0; i < 5; i++ {
		body := fmt.Sprintf(`{"conversation_id":"c1","client_message_id":"race-test-message-%02d","topic":"写一份小红书文案","new_task":true}`, i)
		receipt := f.start("/api/runs", body)
		g := f.generation()
		f.firstDelta(receipt)
		go g.finish()
		code := f.cancel(receipt, "alice")
		if code != 200 && code != 409 {
			t.Fatalf("race response %d", code)
		}
		kind := "reply"
		if code == 200 {
			kind = "cancelled"
		}
		f.waitMessage(receipt["reply_message_id"], kind)
		_, runs := f.read()
		status := "completed"
		if code == 200 {
			status = "cancelled"
		}
		if runs[receipt["run_id"]].Status != status {
			t.Fatalf("race status %+v", runs[receipt["run_id"]])
		}
	}
}

func (f *executionFixture) request(method, path, body, user string) (int, []byte) {
	f.t.Helper()
	req, err := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", user)
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	return res.StatusCode, b
}

func (f *executionFixture) start(path, body string) map[string]string {
	f.t.Helper()
	code, b := f.request("POST", path, body, "")
	if code != 202 {
		f.t.Fatalf("start %d %s", code, b)
	}
	var receipt map[string]string
	if err := json.Unmarshal(b, &receipt); err != nil || receipt["reply_message_id"] == "" {
		f.t.Fatalf("receipt %s %v", b, err)
	}
	return receipt
}

func (f *executionFixture) generation() *controlledGeneration {
	f.t.Helper()
	select {
	case g := <-f.requests:
		f.t.Cleanup(g.finish)
		return g
	case <-time.After(5 * time.Second):
		f.t.Fatal("model did not start")
		return nil
	}
}

func (f *executionFixture) firstDelta(receipt map[string]string) {
	f.t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(f.server.URL + "/api/runs/" + receipt["run_id"] + "/events?reply_message_id=" + receipt["reply_message_id"])
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	scan := bufio.NewScanner(res.Body)
	for scan.Scan() {
		if strings.Contains(scan.Text(), "已写的部分") {
			return
		}
	}
	f.t.Fatalf("missing delta: %v", scan.Err())
}

func (f *executionFixture) cancel(receipt map[string]string, user string) int {
	body, _ := json.Marshal(map[string]string{"reply_message_id": receipt["reply_message_id"]})
	code, _ := f.request("POST", "/api/runs/"+receipt["run_id"]+"/cancel", string(body), user)
	return code
}

func (f *executionFixture) read() (writing.Conversation, map[string]writing.Run) {
	f.t.Helper()
	code, b := f.request("GET", "/api/conversations/c1", "", "")
	var data struct {
		Conversation writing.Conversation   `json:"conversation"`
		Runs         map[string]writing.Run `json:"runs"`
	}
	if code != 200 || json.Unmarshal(b, &data) != nil {
		f.t.Fatalf("read %d %s", code, b)
	}
	return data.Conversation, data.Runs
}

func (f *executionFixture) waitMessage(id, kind string) {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, _ := f.read()
		for _, m := range c.Messages {
			if m.ID == id && m.Kind == kind {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	f.t.Fatalf("message %s did not become %s", id, kind)
}

func TestCancelKeepsPartialAndDoesNotStopNextExecution(t *testing.T) {
	f := newExecutionFixture(t, true)
	first := f.start("/api/runs/1/approve", `{"outline_version":2}`)
	g1 := f.generation()
	f.firstDelta(first)
	select {
	case <-g1.ctx.Done():
		t.Fatal("disconnect cancelled generation")
	default:
	}
	if code := f.cancel(first, "bob"); code != 404 {
		t.Fatalf("cross account: %d", code)
	}
	if code, _ := f.request("POST", "/api/runs/1/cancel", `{}`, ""); code != 400 {
		t.Fatalf("missing ID: %d", code)
	}
	if code := f.cancel(first, "alice"); code != 200 {
		t.Fatalf("cancel: %d", code)
	}
	select {
	case <-g1.ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("upstream not cancelled")
	}
	c, runs := f.read()
	if runs["1"].Status != "awaiting_outline_approval" || runs["1"].OutlineVersion != 2 || c.ActiveRunID != "1" {
		t.Fatalf("outline lost: %+v %+v", c, runs["1"])
	}
	last := c.Messages[len(c.Messages)-1]
	if last.Kind != "cancelled" || last.Content != "已写的部分" {
		t.Fatalf("partial lost: %+v", last)
	}
	second := f.start("/api/runs/1/approve", `{"outline_version":2}`)
	g2 := f.generation()
	f.firstDelta(second)
	if code := f.cancel(first, "alice"); code != 200 {
		t.Fatalf("repeat: %d", code)
	}
	select {
	case <-g2.ctx.Done():
		t.Fatal("old reply stopped new execution")
	default:
	}
	g1.finish()
	g2.finish()
	f.waitMessage(second["reply_message_id"], "reply")
	if code := f.cancel(second, "alice"); code != 409 {
		t.Fatalf("completed cancel: %d", code)
	}
	_, runs = f.read()
	if runs["1"].Status != "completed" || runs["1"].Result != "已写的部分，完整结束" || runs["1"].DocumentVersion != 1 {
		t.Fatalf("bad final: %+v", runs["1"])
	}
}

func TestCancelSaveFailureAndImmediateNextMessage(t *testing.T) {
	f := newExecutionFixture(t, false)
	first := f.start("/api/runs", `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"写一份小红书文案"}`)
	g1 := f.generation()
	f.firstDelta(first)
	f.failSave.Store(true)
	if code := f.cancel(first, "alice"); code != 500 {
		t.Fatalf("save failure: %d", code)
	}
	select {
	case <-g1.ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("upstream was not stopped after a failed save")
	}
	f.failSave.Store(false)
	if code := f.cancel(first, "alice"); code != 409 {
		t.Fatalf("failed stop should be terminal: %d", code)
	}
	second := f.start("/api/runs", `{"conversation_id":"c1","client_message_id":"fedcba9876543210","topic":"写一份小红书文案"}`)
	g2 := f.generation()
	g1.finish()
	g2.finish()
	f.waitMessage(second["reply_message_id"], "reply")
	c, runs := f.read()
	if runs[first["run_id"]].Status != "failed" || runs[second["run_id"]].Status != "completed" {
		t.Fatalf("bad states: %+v", runs)
	}
	for _, m := range c.Messages {
		if m.ID == first["reply_message_id"] && (m.Kind != "incomplete" || m.Content != "已写的部分") {
			t.Fatalf("late overwrite: %+v", m)
		}
	}
}

func TestDraftSaveFailurePreservesVersionForRetry(t *testing.T) {
	f := newExecutionFixture(t, true)
	first := f.start("/api/runs/1/approve", `{"outline_version":2}`)
	g1 := f.generation()
	f.firstDelta(first)
	f.failSave.Store(true)
	g1.finish()
	f.waitMessage(first["reply_message_id"], "incomplete")
	_, runs := f.read()
	if runs["1"].Status != "failed" || runs["1"].DocumentVersion != 0 || runs["1"].OutlineVersion != 2 {
		t.Fatalf("failed save promoted a version: %+v", runs["1"])
	}
	f.failSave.Store(false)
	second := f.start("/api/runs/1/retry-draft", `{"outline_version":2}`)
	g2 := f.generation()
	g2.finish()
	f.waitMessage(second["reply_message_id"], "reply")
	_, runs = f.read()
	if runs["1"].Status != "completed" || runs["1"].DocumentVersion != 1 {
		t.Fatalf("retry version incorrect: %+v", runs["1"])
	}
}
