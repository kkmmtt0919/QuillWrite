package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestConversationLifecycle(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	previous := http.DefaultTransport
	requests := make(chan string, 100)
	http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
		var request struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			return nil, err
		}
		requests <- request.Messages[len(request.Messages)-1].Content
		content := "仅回答当前消息"
		system := request.Messages[0].Content
		if strings.Contains(system, "续轮解析器") {
			content = `{"action":"chat","effective_request":"","clarification":""}`
			if strings.Contains(request.Messages[len(request.Messages)-1].Content, "增加实例") {
				content = `{"action":"revise_outline","effective_request":"写一篇800字的文章，增加实例","clarification":""}`
			}
		}
		if strings.Contains(system, "输出提纲") {
			content = "提纲V1"
		}
		if strings.Contains(system, "修改提纲") {
			content = `{"outline":"提纲V2增加实例","changes":"增加实例"}`
		}
		if strings.Contains(system, "只输出正文") {
			content = "已确认提纲的正文"
		}
		if request.Stream {
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": content}}}})
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))}, nil
		}
		payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
	})
	defer func() { http.DefaultTransport = previous }()
	runs := map[string]writing.Run{}
	conversations := map[string]writing.Conversation{}
	var saved []byte
	handler := NewConversationHandler(runs, 1, conversations, 1, model.Moonshot{}, func(r map[string]writing.Run, n int, c map[string]writing.Conversation, nc int) error {
		var err error
		saved, err = json.Marshal(map[string]any{"runs": r, "next_id": n, "conversations": c, "next_conversation_id": nc})
		return err
	})
	request := func(method, url, body string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, url, strings.NewReader(body)))
		return response
	}
	create := func() string {
		t.Helper()
		response := request("POST", "/api/conversations", "")
		if response.Code != 201 {
			t.Fatal(response.Body)
		}
		var c writing.Conversation
		json.Unmarshal(response.Body.Bytes(), &c)
		return c.ID
	}
	read := func(id string) (writing.Conversation, map[string]writing.Run) {
		t.Helper()
		response := request("GET", "/api/conversations/"+id, "")
		if response.Code != 200 {
			t.Fatal(response.Body)
		}
		var data struct {
			Conversation writing.Conversation   `json:"conversation"`
			Runs         map[string]writing.Run `json:"runs"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data.Conversation, data.Runs
	}
	wait := func(id string, count int) (writing.Conversation, map[string]writing.Run) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			c, r := read(id)
			pending := false
			for _, m := range c.Messages {
				if m.Kind == "pending" {
					pending = true
				}
			}
			if len(c.Messages) == count && !pending {
				return c, r
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("conversation did not finish")
		return writing.Conversation{}, nil
	}
	first, second := create(), create()
	post := func(id, topic string) string {
		t.Helper()
		body, _ := json.Marshal(writing.CreateRunInput{ConversationID: id, Topic: topic})
		response := request("POST", "/api/runs", string(body))
		if response.Code != 201 {
			t.Fatalf("post %s: %d %s", topic, response.Code, response.Body)
		}
		var run writing.Run
		json.Unmarshal(response.Body.Bytes(), &run)
		return run.ID
	}
	post(first, "你好")
	wait(first, 2)
	post(first, "谢谢")
	c, _ := wait(first, 4)
	if c.Messages[0].Content != "你好" || c.Messages[2].Content != "谢谢" {
		t.Fatalf("order=%+v", c.Messages)
	}
	if <-requests != "你好" || <-requests != "谢谢" {
		t.Fatal("model did not receive the latest user message")
	}
	other, _ := read(second)
	if len(other.Messages) != 0 {
		t.Fatal("conversation contents mixed")
	}
	response := request("POST", "/api/runs", `{"conversation_id":"`+first+`","topic":"帮我润色一下"}`)
	if response.Code != 422 {
		t.Fatal(response.Body)
	}
	c, _ = wait(first, 6)
	if c.Messages[5].Kind != "clarification" {
		t.Fatalf("missing clarification: %+v", c.Messages)
	}
	id := post(first, "写一篇800字的文章")
	c, tasks := wait(first, 8)
	if tasks[id].Status != "awaiting_outline_approval" {
		t.Fatalf("task=%+v", tasks[id])
	}
	post(first, "你好")
	wait(first, 10)
	response = request("POST", "/api/runs/"+id+"/outline-revisions", `{"outline_version":1,"feedback":"增加实例"}`)
	if response.Code != 201 {
		t.Fatalf("revision %d: %s", response.Code, response.Body)
	}
	c, tasks = wait(first, 12)
	if tasks[id].OutlineVersion != 2 || c.Messages[7].Content != "提纲V1" || c.Messages[11].OutlineVersion != 2 {
		t.Fatalf("version history=%+v", c.Messages)
	}
	response = request("POST", "/api/runs/"+id+"/approve", `{"outline_version":2}`)
	if response.Code != 202 {
		t.Fatalf("approve: %d %s", response.Code, response.Body)
	}
	c, tasks = wait(first, 14)
	if tasks[id].Status != "completed" || c.Messages[13].Content != "已确认提纲的正文" {
		t.Fatalf("completed=%+v", c.Messages)
	}
	if response := request("POST", "/api/runs/"+id+"/approve", `{"outline_version":1}`); response.Code != 409 {
		t.Fatal("stale confirmation accepted")
	}
	if len(saved) == 0 {
		t.Fatal("conversation not saved")
	}
	if response := request("GET", "/api/conversations", ""); response.Code != 200 || !strings.Contains(response.Body.String(), first) {
		t.Fatal("list unavailable")
	}
}

func TestConversationSaveFailureAndBusy(t *testing.T) {
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", Messages: []writing.Message{{ID: "m1", Kind: "pending"}}}}
	handler := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 2, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error {
		return errors.New("disk full")
	})
	request := func(path, body string) int {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest("POST", path, strings.NewReader(body)))
		return response.Code
	}
	if request("/api/conversations", "") != 500 || len(conversations) != 1 {
		t.Fatal("failed creation left a conversation")
	}
	if request("/api/runs", `{"conversation_id":"c1","topic":"你好"}`) != 409 {
		t.Fatal("busy conversation accepted message")
	}
	if request("/api/runs", `{"conversation_id":"missing","topic":"你好"}`) != 404 {
		t.Fatal("missing conversation accepted")
	}
	conversations["c1"] = writing.Conversation{ID: "c1", Messages: []writing.Message{}}
	if request("/api/runs", `{"conversation_id":"c1","topic":"你好"}`) != 500 || len(conversations["c1"].Messages) != 0 {
		t.Fatal("failed message save was not rolled back")
	}
}

func TestConversationTaskSaveFailure(t *testing.T) {
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", Title: "新对话", Messages: []writing.Message{}}}
	runs := map[string]writing.Run{}
	saves := 0
	handler := NewConversationHandler(runs, 1, conversations, 2, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error {
		saves++
		if saves == 2 {
			return errors.New("disk full")
		}
		return nil
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("POST", "/api/runs", strings.NewReader(`{"conversation_id":"c1","topic":"你好"}`)))
	if response.Code != 500 || len(runs) != 0 {
		t.Fatalf("status=%d runs=%+v", response.Code, runs)
	}
	for _, message := range conversations["c1"].Messages {
		if message.RunID != "" || message.Kind == "pending" {
			t.Fatalf("dangling task reference: %+v", message)
		}
	}
}
