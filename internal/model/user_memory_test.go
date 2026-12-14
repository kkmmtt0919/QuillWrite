package model

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"writing-workbench/internal/memory"
)

func TestMemoryCommandBoundaryAndOwnedIDs(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	reply := `{"action":"upsert","kind":"preference","scope":"writing","key":"语气","value":"简洁"}`
	calls := 0
	http.DefaultTransport = contextTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var data struct {
			Messages []ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(data)
		if len(data.Messages) != 2 || strings.Contains(string(raw), "历史机密") || strings.Contains(string(raw), "附件机密") {
			t.Fatal("parser received history/material", string(raw))
		}
		payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
	})
	m := Moonshot{}.WithContext(PromptContext{Draft: "附件机密", History: []ChatMessage{{Role: "user", Content: "历史机密"}}})
	entries := []memory.Entry{{ID: "own", Kind: "preference", Scope: "writing", Key: "语气", Value: "正式"}}
	if d, err := m.ParseMemoryCommand("查看长期记忆", entries); err != nil || d.Action != "list" {
		t.Fatal(d, err)
	}
	if d, err := m.ParseMemoryCommand("忘记所有长期记忆", entries); err != nil || len(d.IDs) != 1 || d.IDs[0] != "own" {
		t.Fatal(d, err)
	}
	if calls != 0 {
		t.Fatal("local commands called model")
	}
	if d, err := m.ParseMemoryCommand("记住：平时喜欢简洁", entries); err != nil || d.Value != "简洁" {
		t.Fatal(d, err)
	}
	reply = `{"action":"forget","ids":["foreign"]}`
	if _, err := m.ParseMemoryCommand("忘记语气", entries); err == nil {
		t.Fatal("forged id accepted")
	}
	reply = `{"action":"none"}`
	if d, err := m.ParseMemoryCommand("记住这篇300字", entries); err != nil || d.Action != "none" {
		t.Fatal(d, err)
	}
	reply = `not json`
	if _, err := m.ParseMemoryCommand("记住我喜欢什么", entries); err == nil {
		t.Fatal("malformed response accepted")
	}
}

func TestPersonalizationIsBoundedDataAndDoesNotOverrideCurrentRequest(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	calls := 0
	http.DefaultTransport = contextTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var data struct {
			Messages []ChatMessage `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&data)
		system := data.Messages[0].Content
		if !strings.Contains(system, `"value":"简洁，口语化"`) || !strings.Contains(system, "本轮明确要求 > 当前任务有效要求 > 长期记忆默认偏好") || strings.Contains(system, "source-secret") || data.Messages[len(data.Messages)-1].Content != "这次写正式详细一点" {
			t.Fatal("bad personalization prompt", data.Messages)
		}
		tokens := 0
		for _, m := range data.Messages {
			tokens += EstimateTokens(m.Content) + 8
		}
		if tokens > MaxInputTokens {
			t.Fatal("budget exceeded")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"回复"}}]}`))}, nil
	})
	m := Moonshot{}.WithMemories([]memory.Entry{{Kind: "preference", Scope: "writing", Key: "语气", Value: "简洁，口语化", SourceMessageID: "source-secret"}})
	if _, err := m.Chat("这次写正式详细一点"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.WithContext(PromptContext{Draft: strings.Repeat("字", MaxInputTokens)}).Chat("改稿"); err != ErrContextTooLarge {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("oversized prompt reached provider")
	}
}
