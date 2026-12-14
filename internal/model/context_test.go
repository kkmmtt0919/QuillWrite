package model

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type contextTransport func(*http.Request) (*http.Response, error)

func (f contextTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestContextRequestBudgetAndEffectiveRequirements(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	calls := 0
	http.DefaultTransport = contextTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var data struct {
			Messages []ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		system := data.Messages[0].Content
		if !strings.Contains(system, `"original_request":"500字"`) || !strings.Contains(system, `"effective_request":"300字，口语化"`) || !strings.Contains(system, "已经替代") || !strings.Contains(system, "完整稿件") {
			t.Fatal("missing authoritative state", system)
		}
		if len(data.Messages) != 4 || data.Messages[1].Content != "之前的问题" || data.Messages[3].Content != "现在的问题" {
			t.Fatal("wrong message order", data.Messages)
		}
		tokens := 0
		for _, m := range data.Messages {
			tokens += EstimateTokens(m.Content) + 8
		}
		if tokens > MaxInputTokens {
			t.Fatal("input budget exceeded")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"回复"}}]}`)), Header: http.Header{}}, nil
	})
	m := Moonshot{}.WithContext(PromptContext{OriginalRequest: "500字", EffectiveRequest: "300字，口语化", Draft: "完整稿件", History: []ChatMessage{{Role: "user", Content: "之前的问题"}, {Role: "assistant", Content: "之前的回答"}}})
	if _, err := m.Chat("现在的问题"); err != nil {
		t.Fatal(err)
	}
	m = m.WithContext(PromptContext{Draft: strings.Repeat("字", MaxInputTokens)})
	if _, err := m.Chat("缩短"); err == nil || !strings.Contains(err.Error(), "没有被截断") {
		t.Fatal("oversized document must fail explicitly", err)
	}
	if calls != 1 {
		t.Fatal("oversized context reached provider")
	}
}
