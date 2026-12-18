package model

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSuggestSelectionStructuredResponse(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	var prompt, response string
	client := &http.Client{Transport: textTestTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Messages []ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		prompt = input.Messages[len(input.Messages)-1].Content
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": response}}}})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	m := Moonshot{}.WithHTTPClient(client)
	response = `{"replacement":"新段 [1.1]"}`
	for _, action := range []string{"polish", "shorten", "expand", "rephrase"} {
		text, err := m.SuggestSelection(action, "前", "原段 [1.1]", "后", "[1.1] 原始材料")
		if err != nil || text != "新段 [1.1]" || !strings.Contains(prompt, "原始材料") {
			t.Fatalf("%s: %q %v", action, text, err)
		}
	}
	response = "无法解析"
	if _, err := m.SuggestSelection("polish", "", "原段", "", ""); err == nil {
		t.Fatal("accepted invalid JSON")
	}
	if _, err := m.SuggestSelection("unknown", "", "原段", "", ""); err == nil {
		t.Fatal("accepted unknown action")
	}
}
