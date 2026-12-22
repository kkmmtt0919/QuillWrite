package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestMaterialFileCountBeforeModelCalls(t *testing.T) {
	for _, input := range []writing.CreateRunInput{
		{Topic: "综合材料", Materials: make([]writing.Material, 6)},
	} {
		t.Run(input.Topic, func(t *testing.T) {
			t.Setenv("MOONSHOT_API_KEY", "test-only")
			previous := http.DefaultTransport
			http.DefaultTransport = voiceTestTransport(func(*http.Request) (*http.Response, error) {
				t.Error("oversize request reached model")
				return nil, fmt.Errorf("unexpected model call")
			})
			defer func() { http.DefaultTransport = previous }()
			runs := make(map[string]writing.Run)
			handler := NewHandler(runs, 1, model.Moonshot{}, func(map[string]writing.Run, int) error { t.Error("oversize request was saved"); return nil })
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(string(body))))
			if response.Code != 422 || len(runs) != 0 || !strings.Contains(response.Body.String(), "5 个文件") {
				t.Fatalf("status=%d, runs=%d, response=%s", response.Code, len(runs), response.Body)
			}
		})
	}
}

func TestMaterialLimitAcceptedSynthesis(t *testing.T) {
	for _, size := range []int{1199, 1200, 1201, 5000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Setenv("MOONSHOT_API_KEY", "test-only")
			input := writing.CreateRunInput{Topic: "综合两份报告", Materials: []writing.Material{
				{Name: "短文.txt", Text: strings.Repeat("短", 299)},
				{Name: "长文.txt", Text: strings.Repeat("长", size-299)},
			}}
			expected := writing.CollectEvidence(input.Materials)
			lastID := expected[len(expected)-1].ID
			requestMessages := make(chan string, 100)
			previous := http.DefaultTransport
			http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
				var payload struct {
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					return nil, err
				}
				requestMessages <- payload.Messages[1].Content
				content := "依据[1.1]和[" + lastID + "]以及未知[9.9]。"
				if strings.Contains(payload.Messages[0].Content, "你在为后续写作整理材料") {
					content = "本批摘要"
				}
				reply, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(reply)))}, nil
			})
			defer func() { http.DefaultTransport = previous }()
			saved := make(chan writing.Run, 1)
			handler := NewHandler(make(map[string]writing.Run), 1, model.Moonshot{}, func(runs map[string]writing.Run, _ int) error { saved <- runs["1"]; return nil })
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(string(body))))
			if response.Code != 201 {
				t.Fatalf("status=%d: %s", response.Code, response.Body)
			}
			select {
			case run := <-saved:
				if run.Status != "completed" || run.Topic != input.Topic || len(run.Evidence) != len(expected) || run.Materials[1].Text != input.Materials[1].Text || run.Evidence[0].MaterialKind != "short" || run.Evidence[1].MaterialKind != "long" || len(run.CitationWarnings) != 1 || run.CitationWarnings[0] != "找不到引用 [9.9]" {
					t.Fatalf("unexpected saved run: %+v", run)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("generation did not finish")
			}
			var messages []string
			for len(requestMessages) > 0 {
				messages = append(messages, <-requestMessages)
			}
			message := strings.Join(messages, "\n")
			for _, part := range expected {
				if !strings.Contains(message, fmt.Sprintf("[%s] %s\n%s\n\n", part.ID, part.Name, part.Text)) {
					t.Fatalf("model missing evidence %s", part.ID)
				}
			}
			if size < 5000 && len(messages) != 1 || size == 5000 && len(messages) < 2 {
				t.Fatal("unexpected model call count", len(messages))
			}
		})
	}
}
