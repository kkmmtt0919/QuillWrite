package httpapi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/intent"
	"writing-workbench/internal/model"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

func probeLightWriting(t *testing.T, topic string, transport http.RoundTripper) {
	t.Helper()
	var calls, searches atomic.Int64
	// Subscribe before the synthetic model can finish and remove its live stream.
	subscribed := make(chan struct{})
	client := &http.Client{Timeout: 120 * time.Second, Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		select {
		case <-subscribed:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		return transport.RoundTrip(r)
	})}
	web := webresearch.NewClient("")
	web.HTTP = &http.Client{Transport: streamTransport(func(*http.Request) (*http.Response, error) {
		searches.Add(1)
		return nil, fmt.Errorf("unexpected search")
	})}
	h := NewConversationHandler(map[string]writing.Run{}, 1,
		map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "probe"}}, 2,
		model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil },
		WithWebResearch(web, flowWebSettings{}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "probe"})))
	}))
	defer server.Close()
	body, _ := json.Marshal(map[string]string{"conversation_id": "c1", "client_message_id": "light-probe-0123456789", "topic": topic})
	start := time.Now()
	res, err := http.Post(server.URL+"/api/runs", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	var receipt map[string]string
	err = json.NewDecoder(res.Body).Decode(&receipt)
	res.Body.Close()
	if err != nil || res.StatusCode != 202 {
		t.Fatalf("receipt status=%d err=%v", res.StatusCode, err)
	}
	stream, err := http.Get(server.URL + "/api/runs/" + receipt["run_id"] + "/events")
	close(subscribed)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != 200 {
		data, _ := io.ReadAll(stream.Body)
		t.Fatalf("stream status=%d body=%s", stream.StatusCode, data)
	}
	var first time.Duration
	sawFirst := false
	event := ""
	var received strings.Builder
	scanner := bufio.NewScanner(stream.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if received.Len() < 500 {
			received.WriteString(line)
			received.WriteByte('\n')
		}
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		} else if event == "delta" && strings.HasPrefix(line, "data: ") && !sawFirst {
			var text string
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &text) == nil && strings.TrimSpace(text) != "" {
				first = time.Since(start)
				sawFirst = true
			}
		}
	}
	if scanner.Err() != nil || !sawFirst || calls.Load() != 1 || searches.Load() != 0 {
		t.Fatalf("first=%s calls=%d searches=%d error=%v stream=%q", first, calls.Load(), searches.Load(), scanner.Err(), received.String())
	}
	result, err := http.Get(server.URL + "/api/runs/" + receipt["run_id"])
	if err != nil {
		t.Fatal(err)
	}
	var run writing.Run
	err = json.NewDecoder(result.Body).Decode(&run)
	result.Body.Close()
	_, _, mode := intent.CreateOptions(topic)
	want := "completed"
	if mode == "outline" {
		want = "awaiting_outline_approval"
	}
	if err != nil || run.Status != want {
		t.Fatalf("status=%s want=%s error=%v", run.Status, want, err)
	}
	t.Logf("topic=%q first_visible_delta=%s total=%s model_calls=%d searches=%d",
		topic, first.Round(time.Millisecond), time.Since(start).Round(time.Millisecond), calls.Load(), searches.Load())
}

func TestWritingPathsWithWebEnabled(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	fake := streamTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Stream   bool                `json:"stream"`
			Messages []model.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		if !input.Stream || strings.Contains(input.Messages[0].Content, "理解本轮消息并决定操作") {
			t.Error("light writing unexpectedly used routing model")
		}
		var body strings.Builder
		streamChunk(&body, "第一段正文。")
		fmt.Fprint(&body, "data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body.String()))}, nil
	})
	for _, topic := range []string{"写一篇穿搭科普短文", "简单介绍一下三明治穿衣法", "写一段适合朋友圈的文字", "写一篇300字的文章", "写一份详细的行业研究报告", "写一篇3000字的论文", "先给我列个提纲", "直接写完，不要提纲"} {
		t.Run(topic, func(t *testing.T) { probeLightWriting(t, topic, fake) })
	}
}

func TestLiveLightWritingDelivery(t *testing.T) {
	if os.Getenv("QUILLWRITE_LIVE_LIGHT_BENCH") != "1" {
		t.Skip("opt in to one paid synthetic draft request")
	}
	t.Chdir("../..")
	probeLightWriting(t, "写一篇300字的穿搭科普短文", http.DefaultTransport)
}
