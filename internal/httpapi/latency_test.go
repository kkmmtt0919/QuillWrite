package httpapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

type latencyLog struct{ lines chan string }

func (l latencyLog) Write(p []byte) (int, error) { l.lines <- string(p); return len(p), nil }

// Delays are injected at known boundaries. The release barrier proves that a
// visible delta reaches the subscriber before the model is allowed to finish.
func TestLatencyTimelineWithControlledStream(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-key")
	logs := latencyLog{make(chan string, 100)}
	previous := log.Writer()
	log.SetOutput(logs)
	defer log.SetOutput(previous)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	delay := func(d time.Duration) { timer := time.NewTimer(d); <-timer.C }
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		delay(20 * time.Millisecond)
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			delay(20 * time.Millisecond)
			streamChunk(writer, `{"action":"chat",`)
			delay(30 * time.Millisecond)
			streamChunk(writer, `"intent":"chat","need_search":false}`+"\n")
			delay(40 * time.Millisecond)
			streamChunk(writer, "你好🙂")
			<-release
			fmt.Fprint(writer, "data: [DONE]\n\n")
		}()
		return &http.Response{StatusCode: 200, Body: reader, Header: make(http.Header)}, nil
	})}
	var completedSaves atomic.Int64
	save := func(r map[string]writing.Run, _ int, _ map[string]writing.Conversation, _ int) error {
		for _, run := range r {
			if run.Status == "completed" && completedSaves.Add(1) == 2 {
				delay(60 * time.Millisecond)
			}
		}
		return nil
	}
	h := NewConversationHandler(map[string]writing.Run{}, 1, map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}, 2, model.Moonshot{}.WithHTTPClient(client), save)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"})))
	}))
	defer server.Close()
	clientHTTP := &http.Client{Timeout: 5 * time.Second}
	res, err := clientHTTP.Post(server.URL+"/api/runs", "application/json", strings.NewReader(`{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"什么叫倒叙"}`))
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]string
	err = json.NewDecoder(res.Body).Decode(&receipt)
	res.Body.Close()
	if err != nil || res.StatusCode != 202 {
		t.Fatalf("receipt %d %v", res.StatusCode, err)
	}
	res, err = clientHTTP.Get(server.URL + "/api/runs/" + receipt["run_id"] + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	scanner := bufio.NewScanner(res.Body)
	var received bytes.Buffer
	for scanner.Scan() {
		fmt.Fprintln(&received, scanner.Text())
		if strings.Contains(scanner.Text(), "你好🙂") {
			break
		}
	}
	if !strings.Contains(received.String(), "你好🙂") {
		t.Fatal("no body before release")
	}
	releaseOnce.Do(func() { close(release) })
	for scanner.Scan() {
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case line := <-logs.lines:
			_, raw, ok := strings.Cut(line, "run_latency ")
			if !ok {
				continue
			}
			var data struct {
				Points map[string]int64 `json:"points_us"`
				Events []latencyEvent   `json:"model_events"`
				Calls  int              `json:"model_calls"`
			}
			if err = json.Unmarshal([]byte(raw), &data); err != nil {
				t.Fatal(err)
			}
			if data.Calls != 1 {
				t.Fatalf("calls %d", data.Calls)
			}
			var previous int64 = -1
			for _, e := range data.Events {
				if e.AtUS < previous {
					t.Fatal("events out of order")
				}
				previous = e.AtUS
			}
			if len(data.Events) != 6 {
				t.Fatalf("unexpected events %+v", data.Events)
			}
			if data.Events[2].Event != "model_first_content" || data.Events[3].Event != "header_validated" || data.Events[4].Event != "model_first_body" || data.Events[5].Event != "model_end" {
				t.Fatalf("unexpected events %+v", data.Events)
			}
			if data.Points["first_body_flush"] == 0 || data.Points["final_save_end"] < data.Points["final_save_begin"] {
				t.Fatalf("missing points %+v", data.Points)
			}
			t.Logf("模拟计时 %s", raw)
			return
		case <-deadline:
			t.Fatal("missing latency summary")
		}
	}
}
