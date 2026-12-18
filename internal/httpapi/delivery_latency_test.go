package httpapi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

// The live test is opt-in. It uses only synthetic questions and caps model
// requests at 15. The default test exercises the same probe with a fake model.
type limitedModelTransport struct {
	transport http.RoundTripper
	calls     atomic.Int64
}

func (t *limitedModelTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.calls.Add(1) > 15 {
		return nil, fmt.Errorf("model request limit reached")
	}
	return t.transport.RoundTrip(r)
}

type chatSample struct {
	first, total time.Duration
	calls        int64
	fallback     bool
	ok           bool
}

func measureChatDelivery(t *testing.T, transport http.RoundTripper, samples int) map[string][]chatSample {
	t.Helper()
	limited := &limitedModelTransport{transport: transport}
	conversations := map[string]writing.Conversation{}
	for i := 0; i < samples*2; i++ {
		id := fmt.Sprintf("c%d", i+1)
		conversations[id] = writing.Conversation{ID: id, OwnerID: "probe"}
	}
	var traceMu sync.Mutex
	var traceStart time.Time
	var traceLabel string
	moonshot := model.Moonshot{}.WithHTTPClient(&http.Client{Transport: limited, Timeout: 120 * time.Second}).WithTrace(func(event string, call int64, size int) {
		traceMu.Lock()
		defer traceMu.Unlock()
		t.Logf("probe=%s event=%s call=%d elapsed_ms=%.1f size=%d", traceLabel, event, call, float64(time.Since(traceStart).Microseconds())/1000, size)
	})
	h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, samples*2+1,
		moonshot,
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "probe"})))
	}))
	defer server.Close()
	client := &http.Client{Timeout: 150 * time.Second}
	readRun := func(id string) (writing.Run, bool) {
		res, err := client.Get(server.URL + "/api/runs/" + id)
		if err != nil {
			return writing.Run{}, false
		}
		defer res.Body.Close()
		var run writing.Run
		if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&run) != nil {
			return writing.Run{}, false
		}
		return run, true
	}
	results := map[string][]chatSample{"legacy": {}, "stream": {}}
	for i := 0; i < samples; i++ {
		for j, mode := range []string{"legacy", "stream"} {
			cid := fmt.Sprintf("c%d", i*2+j+1)
			input := map[string]string{"conversation_id": cid, "topic": "什么叫倒叙？举一个例子。"}
			if mode == "stream" {
				input["client_message_id"] = fmt.Sprintf("latency-probe-%04d", i)
			}
			body, _ := json.Marshal(input)
			start, before := time.Now(), limited.calls.Load()
			traceMu.Lock()
			traceStart, traceLabel = start, fmt.Sprintf("%s-%d", mode, i+1)
			traceMu.Unlock()
			sample := chatSample{}
			res, err := client.Post(server.URL+"/api/runs", "application/json", strings.NewReader(string(body)))
			if err == nil {
				var receipt struct {
					ID    string `json:"id"`
					RunID string `json:"run_id"`
				}
				_ = json.NewDecoder(res.Body).Decode(&receipt)
				res.Body.Close()
				id := receipt.ID
				if mode == "stream" {
					id = receipt.RunID
				}
				if id != "" && (res.StatusCode == 201 || res.StatusCode == 202) {
					if mode == "stream" {
						if stream, err := client.Get(server.URL + "/api/runs/" + id + "/events"); err == nil {
							scanner := bufio.NewScanner(stream.Body)
							event := ""
							for scanner.Scan() {
								line := scanner.Text()
								if strings.HasPrefix(line, "event: ") {
									event = strings.TrimPrefix(line, "event: ")
								}
								if event == "delta" && strings.HasPrefix(line, "data: ") && sample.first == 0 {
									var text string
									if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &text) == nil && strings.TrimSpace(text) != "" {
										sample.first = time.Since(start)
									}
								}
							}
							stream.Body.Close()
						}
					}
					deadline := time.Now().Add(150 * time.Second)
					for time.Now().Before(deadline) {
						run, ok := readRun(id)
						if !ok {
							break
						}
						if run.Status == "completed" {
							sample.ok = run.Intent == "chat" && strings.TrimSpace(run.Result) != ""
							if sample.first == 0 {
								sample.first = time.Since(start)
								sample.fallback = true
							}
							break
						}
						if run.Status == "failed" || run.Status == "cancelled" {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
				}
			}
			sample.total, sample.calls = time.Since(start), limited.calls.Load()-before
			results[mode] = append(results[mode], sample)
			t.Logf("mode=%s sample=%d first_ms=%.1f total_ms=%.1f calls=%d fallback=%t success=%t",
				mode, i+1, float64(sample.first.Microseconds())/1000, float64(sample.total.Microseconds())/1000,
				sample.calls, sample.fallback, sample.ok)
		}
	}
	for _, mode := range []string{"legacy", "stream"} {
		var first, total []time.Duration
		failures := 0
		for _, sample := range results[mode] {
			if !sample.ok {
				failures++
				continue
			}
			first, total = append(first, sample.first), append(total, sample.total)
		}
		sort.Slice(first, func(i, j int) bool { return first[i] < first[j] })
		sort.Slice(total, func(i, j int) bool { return total[i] < total[j] })
		if len(first) > 0 {
			t.Logf("mode=%s samples=%d failures=%d first_median=%s total_median=%s", mode, samples, failures, first[len(first)/2], total[len(total)/2])
		} else {
			t.Logf("mode=%s samples=%d failures=%d", mode, samples, failures)
		}
	}
	return results
}

func TestLiveChatDeliveryLatency(t *testing.T) {
	if os.Getenv("QUILLWRITE_LIVE_LATENCY") != "1" {
		t.Skip("requires explicit approval for up to 15 model requests")
	}
	// Resolve the project's existing .env from the same directory as the app.
	t.Chdir("../..")
	results := measureChatDelivery(t, http.DefaultTransport, 5)
	for mode, samples := range results {
		for _, sample := range samples {
			if !sample.ok {
				t.Errorf("%s has failed samples; see per-sample results", mode)
				break
			}
		}
	}
}

func TestChatDeliveryLatencyProbe(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	fake := streamTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Stream   bool                `json:"stream"`
			Messages []model.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		var body strings.Builder
		if input.Stream {
			streamChunk(&body, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
			streamChunk(&body, "示例回答")
			body.WriteString("data: [DONE]\n\n")
		} else {
			content := "示例回答"
			if strings.Contains(input.Messages[0].Content, "意图分类器") {
				content = `{"intent":"chat","base_material":0,"reference_materials":[],"clarification":""}`
			}
			data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
			body.Write(data)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body.String()))}, nil
	})
	results := measureChatDelivery(t, fake, 1)
	if !results["legacy"][0].ok || results["legacy"][0].calls != 2 || !results["stream"][0].ok || results["stream"][0].calls != 1 {
		t.Fatal("unexpected simulated latency probe results", results)
	}
}
