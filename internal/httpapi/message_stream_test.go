package httpapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

type streamTransport func(*http.Request) (*http.Response, error)

func (f streamTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func streamChunk(w io.Writer, text string) {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": text}}}})
	fmt.Fprintf(w, "data: %s\n\n", b)
}

type flowWebSettings struct{}

func (flowWebSettings) WebEnabled(string) (bool, error)   { return true, nil }
func (flowWebSettings) SaveWebEnabled(string, bool) error { return nil }

func TestAsyncConversationPreservesDraftAndSearchesBeforeAnswer(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-key")
	var modelCalls, searchCalls atomic.Int64
	var sawDraft, sawSource atomic.Bool
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		modelCalls.Add(1)
		var input struct {
			Messages []model.ChatMessage `json:"messages"`
			Stream   bool                `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		all := ""
		for _, m := range input.Messages {
			all += m.Content
		}
		request := input.Messages[len(input.Messages)-1].Content
		if strings.Contains(all, "原稿第二段") {
			sawDraft.Store(true)
		}
		if strings.Contains(all, "[W1]") && strings.Contains(all, "已读取原文摘录") {
			sawSource.Store(true)
		}
		var out bytes.Buffer
		if input.Stream && strings.Contains(input.Messages[0].Content, "理解本轮消息并决定操作") {
			switch {
			case strings.Contains(request, "最近事件有什么新进展"):
				streamChunk(&out, `{"action":"chat","intent":"chat","need_search":true,"recent":true,"queries":["最近事件有什么新进展"]}`+"\n")
			case strings.Contains(request, "再短一点"), strings.Contains(request, "改成300字"):
				streamChunk(&out, `{"action":"revise_draft","intent":"create","effective_request":"保留主题，改为300字","need_search":false}`+"\n")
			default:
				streamChunk(&out, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
				streamChunk(&out, "第二段可以更具体。")
			}
			fmt.Fprint(&out, "data: [DONE]\n\n")
		} else if input.Stream {
			answer := "修改后的正文"
			if strings.Contains(all, "[W1]") {
				answer = "事件已有进展 [W1]"
			}
			streamChunk(&out, answer)
			fmt.Fprint(&out, "data: [DONE]\n\n")
		} else {
			answer := "修改后的正文"
			if strings.Contains(all, "[W1]") {
				answer = "事件已有进展 [W1]"
			}
			json.NewEncoder(&out).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}}})
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(&out), Header: make(http.Header)}, nil
	})}
	web := webresearch.NewClient("")
	web.DeepSeekAPIKey = "test"
	web.HTTP = &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		searchCalls.Add(1)
		data := map[string]any{"results": []any{map[string]any{"title": "事件新进展", "url": "https://example.com/news",
			"content": strings.Repeat("事件新进展的原文报道包含具体经过和时间。", 12), "rerank_score": 3, "authority": 3, "date": time.Now().UTC().Format(time.RFC3339)}}}
		b, _ := json.Marshal(data)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b)), Header: make(http.Header)}, nil
	})}
	draft := writing.Run{ID: "old", TaskID: "old", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "completed", Result: "原稿第一段。原稿第二段。", Topic: "写文章"}
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice", ActiveRunID: "old", Messages: []writing.Message{{ID: "c1-m1", Role: "user", Content: "写文章", RunID: "old"}, {ID: "c1-m2", Role: "assistant", Kind: "reply", Content: draft.Result, RunID: "old"}}}}
	h := NewConversationHandler(map[string]writing.Run{"old": draft}, 1, conversations, 2, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil }, WithWebResearch(web, flowWebSettings{}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		owner := r.Header.Get("X-Test-Owner")
		if owner == "" {
			owner = "alice"
		}
		h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner})))
	}))
	defer server.Close()
	send := func(id, topic string) writing.Run {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"conversation_id": "c1", "client_message_id": id, "topic": topic})
		res, err := http.Post(server.URL+"/api/runs", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		var receipt map[string]string
		json.NewDecoder(res.Body).Decode(&receipt)
		res.Body.Close()
		if res.StatusCode != 202 {
			t.Fatalf("send status %d", res.StatusCode)
		}
		events, err := http.Get(server.URL + "/api/runs/" + receipt["run_id"] + "/events")
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, events.Body)
		events.Body.Close()
		res, err = http.Get(server.URL + "/api/runs/" + receipt["run_id"])
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var run writing.Run
		if err = json.NewDecoder(res.Body).Decode(&run); err != nil {
			t.Fatal(err)
		}
		return run
	}
	chat := send("1111111111111111", "刚才第二段有什么问题")
	if chat.Intent != "chat" || !sawDraft.Load() {
		t.Fatalf("draft context missing: %+v", chat)
	}
	muGet := func() writing.Conversation {
		res, err := http.Get(server.URL + "/api/conversations/c1")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var data struct {
			Conversation writing.Conversation `json:"conversation"`
		}
		json.NewDecoder(res.Body).Decode(&data)
		return data.Conversation
	}
	if muGet().ActiveRunID != "old" {
		t.Fatal("chat replaced draft")
	}
	edit := send("2222222222222222", "再短一点")
	if edit.Action != "revise_draft" || edit.ParentRunID != "old" {
		t.Fatalf("bad revision %+v", edit)
	}
	edit2 := send("3333333333333333", "改成300字")
	if edit2.ParentRunID != edit.ID {
		t.Fatalf("wrong revision parent %+v", edit2)
	}
	search := send("4444444444444444", "最近事件有什么新进展")
	if search.Result != "事件已有进展 [W1]" || !sawSource.Load() || searchCalls.Load() != 1 {
		t.Fatalf("search not grounded: %+v", search)
	}
	if modelCalls.Load() != 7 {
		t.Fatalf("model calls=%d", modelCalls.Load())
	}
	req, _ := http.NewRequest("GET", server.URL+"/api/conversations/c1/messages/1111111111111111", nil)
	req.Header.Set("X-Test-Owner", "bob")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatal("cross-account lookup allowed")
	}
}

func TestAcceptedMessageDoesNotWaitForModelAndDeduplicates(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-key")
	release := make(chan struct{})
	continueReply := make(chan struct{})
	var calls atomic.Int64
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			<-release
			streamChunk(writer, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
			streamChunk(writer, "你好，")
			<-continueReply
			streamChunk(writer, "今天辛苦了。")
			fmt.Fprint(writer, "data: [DONE]\n\n")
		}()
		return &http.Response{StatusCode: 200, Body: reader, Header: make(http.Header)}, nil
	})}
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	runs := map[string]writing.Run{}
	h := NewConversationHandler(runs, 1, conversations, 2, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"})))
	}))
	defer server.Close()
	defer func() {
		select {
		case <-continueReply:
		default:
			close(continueReply)
		}
	}()
	body := `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"你好，今天有点累"}`
	post := func(payload string) (int, map[string]string) {
		t.Helper()
		res, err := http.Post(server.URL+"/api/runs", "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var v map[string]string
		_ = json.NewDecoder(res.Body).Decode(&v)
		return res.StatusCode, v
	}
	started := time.Now()
	status, first := post(body)
	if status != 202 || time.Since(started) > time.Second || first["run_id"] == "" || first["message_id"] == "" {
		close(release)
		t.Fatalf("acceptance waited or failed: %d %+v", status, first)
	}
	status, second := post(body)
	if status != 200 || first["run_id"] != second["run_id"] {
		close(release)
		t.Fatal("duplicate created")
	}
	status, _ = post(strings.Replace(body, "今天有点累", "改了内容", 1))
	if status != 409 {
		close(release)
		t.Fatal("reused ID accepted different input")
	}
	res, err := (&http.Client{Timeout: 5 * time.Second}).Get(server.URL + "/api/runs/" + first["run_id"] + "/events")
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	defer res.Body.Close()
	time.Sleep(250 * time.Millisecond)
	close(release)
	var received bytes.Buffer
	scanner := bufio.NewScanner(res.Body)
	firstDelta := false
	for scanner.Scan() {
		line := scanner.Text()
		fmt.Fprintln(&received, line)
		if strings.Contains(line, "你好，") {
			firstDelta = true
			break
		}
	}
	close(continueReply)
	for scanner.Scan() {
		fmt.Fprintln(&received, scanner.Text())
	}
	data, err := received.Bytes(), scanner.Err()
	if !firstDelta {
		t.Fatal("first delta was not delivered before completion")
	}
	if err != nil || !bytes.Contains(data, []byte("今天辛苦了")) || bytes.Contains(data, []byte("need_search")) {
		t.Fatalf("invalid public stream: %s %v", data, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("model calls=%d", calls.Load())
	}
	get, err := http.Get(server.URL + "/api/conversations/c1")
	if err != nil {
		t.Fatal(err)
	}
	defer get.Body.Close()
	var snapshot struct {
		Conversation writing.Conversation   `json:"conversation"`
		Runs         map[string]writing.Run `json:"runs"`
	}
	if err = json.NewDecoder(get.Body).Decode(&snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Conversation.Messages) != 2 || snapshot.Runs[first["run_id"]].Result != "你好，今天辛苦了。" {
		t.Fatalf("bad saved state: %+v", snapshot)
	}
}
