package writing

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"writing-workbench/internal/model"
	"writing-workbench/internal/webresearch"
)

type outlineTransport func(*http.Request) (*http.Response, error)

func (f outlineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOutlineAndDraftKeepCitedWebSources(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	responses := []string{"第一节 [W2]，第二节 [W1]。", "正文使用 [W1]。"}
	client := &http.Client{Transport: outlineTransport(func(_ *http.Request) (*http.Response, error) {
		if len(responses) == 0 {
			t.Fatal("unexpected model call")
		}
		text := responses[0]
		responses = responses[1:]
		body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": text}}}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body))), Header: make(http.Header)}, nil
	})}
	excerpt := strings.Repeat("已读取的原文内容。", 30)
	run := Run{ID: "1", Intent: "create", WritingMode: "outline", Topic: "行业研究报告",
		Research: &webresearch.Session{Sources: []webresearch.Source{
			{ID: "W1", ReadStatus: "read", Excerpt: excerpt},
			{ID: "W2", ReadStatus: "read", Excerpt: excerpt},
			{ReadStatus: "read", Excerpt: excerpt},
			{ID: "W3", ReadStatus: "unread"},
		}}}
	m := model.Moonshot{}.WithHTTPClient(client)
	run = GenerateInitial(run, "", m)
	if run.Status != "awaiting_outline_approval" || !run.Research.Sources[0].Used || !run.Research.Sources[1].Used || run.Research.Sources[2].Used || run.Research.Sources[3].Used {
		t.Fatalf("outline source association failed: %+v", run.Research.Sources)
	}
	run = GenerateDraft(run, m)
	if run.Status != "completed" || !run.Research.Sources[0].Used || !run.Research.Sources[1].Used {
		t.Fatalf("draft lost outline sources: %+v", run.Research.Sources)
	}
}

func TestLightModelOnlyForDirectDraft(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	t.Setenv("QUILLWRITE_LIGHT_MODEL", "kimi-k3.1-pro-highspeed")
	var models []string
	client := &http.Client{Transport: outlineTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		models = append(models, input.Model)
		body := `{"choices":[{"message":{"content":"正文"}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	m := model.Moonshot{}.WithHTTPClient(client)
	GenerateDraft(Run{Intent: "create", WritingMode: "direct", TargetWords: 300}, m)
	GenerateDraft(Run{Intent: "create", WritingMode: "outline", Outline: "提纲"}, m)
	if len(models) != 2 || models[0] != "kimi-k3.1-pro-highspeed" || models[1] != "kimi-k3.1-pro" {
		t.Fatalf("unexpected model selection: %v", models)
	}
}
