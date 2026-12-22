package model

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestIntentModelSelection(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	t.Setenv("QUILLWRITE_INTENT_MODEL", "routing-test")
	client := &http.Client{Transport: textTestTransport(func(r *http.Request) (*http.Response, error) {
		var payload struct {
			Model  string `json:"model"`
			Effort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model != "routing-test" || payload.Effort != "low" {
			t.Fatalf("unexpected routing payload: %+v, %v", payload, err)
		}
		body := `data: {"choices":[{"delta":{"content":"{\"action\":\"new_task\",\"intent\":\"create\",\"need_search\":false,\"effective_request\":\"写短文\"}\n"}}]}` + "\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	if _, err := (Moonshot{}).WithHTTPClient(client).Understand("写短文", false, nil, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUILLWRITE_INTENT_MODEL", "")
	if IntentModel() != "kimi-k3.1-pro" {
		t.Fatal("unexpected default intent model")
	}
}

// This opt-in probe sends six synthetic requests to the configured provider.
func TestLiveIntentRoutingLatency(t *testing.T) {
	if os.Getenv("QUILLWRITE_LIVE_INTENT_BENCH") != "1" {
		t.Skip("opt in to six paid synthetic routing requests")
	}
	t.Chdir("../..")
	for _, name := range []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed"} {
		t.Setenv("QUILLWRITE_INTENT_MODEL", name)
		for _, prompt := range []string{"写一篇穿搭科普短文", "写一份新能源汽车行业的详细研究报告", "写一篇3000字的校园阅读论文"} {
			start := time.Now()
			var first, header time.Duration
			m := Moonshot{}.WithTrace(func(event string, _ int64, _ int) {
				switch event {
				case "model_first_content":
					first = time.Since(start)
				case "header_validated":
					header = time.Since(start)
				}
			})
			u, err := m.Understand(prompt, false, nil, false, false, false, nil)
			t.Logf("model=%s sample=%s first_content=%s header_validated=%s total=%s action=%s intent=%s error=%v",
				name, fmt.Sprintf("%q", prompt), first.Round(time.Millisecond), header.Round(time.Millisecond), time.Since(start).Round(time.Millisecond), u.Action, u.Intent, err)
			if err != nil || u.Action != "new_task" || u.Intent != "create" {
				t.Errorf("%s failed to route %q: %v", name, prompt, err)
			}
		}
	}
}
