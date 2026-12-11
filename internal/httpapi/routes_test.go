package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

type voiceTestTransport func(*http.Request) (*http.Response, error)

func (f voiceTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Exercise the real route and model adapter without a network call or real key.
func TestVoiceClassificationKeepsOriginalInput(t *testing.T) {
	for _, tc := range []struct {
		topic, classification, intent string
	}{
		{"帮我润瑟一下这篇文章", "", "rewrite"},
		{"综和这些资料", "", "synthesize"},
		{"帮我修改小说里叫润瑟的人物", "帮我修改小说里叫润瑟的人物", "unclear"},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			t.Setenv("MOONSHOT_API_KEY", "test-only")
			requests := make(chan string, 3)
			previous := http.DefaultTransport
			http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				requests <- string(body)
				content := "测试正文 [1.1]"
				if strings.Contains(string(body), "改写附件角色解析器") {
					content = `{"base_material":0,"reference_materials":[],"clarification":""}`
				}
				if strings.Contains(string(body), "意图分类器") {
					content = `{"intent":"` + tc.intent + `","base_material":0,"reference_materials":[],"clarification":"请明确修改目标"}`
				}
				payload, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
			})
			defer func() { http.DefaultTransport = previous }()
			saved := make(chan writing.Run, 1)
			handler := NewHandler(make(map[string]writing.Run), 1, model.Moonshot{}, func(runs map[string]writing.Run, _ int) error {
				saved <- runs["1"]
				return nil
			})
			input := `{"topic":"` + tc.topic + `","source":"原文里叫润瑟的人物","materials":[{"name":"综和与润瑟.txt","text":"润瑟的原始材料。"}]}`
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(input)))
			if tc.intent == "unclear" {
				if response.Code != 422 {
					t.Fatalf("status %d: %s", response.Code, response.Body)
				}
			} else {
				if response.Code != 201 {
					t.Fatalf("status %d: %s", response.Code, response.Body)
				}
				var run writing.Run
				if err := json.Unmarshal(response.Body.Bytes(), &run); err != nil {
					t.Fatal(err)
				}
				if run.Topic != tc.topic || run.Intent != tc.intent {
					t.Fatalf("response run: %+v", run)
				}
				select {
				case run = <-saved:
					if run.Topic != tc.topic || run.Source != "原文里叫润瑟的人物" || run.Materials[0].Name != "综和与润瑟.txt" || run.Materials[0].Text != "润瑟的原始材料。" || run.Status != "completed" {
						t.Fatalf("saved run changed original input or failed: %+v", run)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("generation did not finish")
				}
			}
			close(requests)
			calls := 0
			for body := range requests {
				calls++
				var request struct {
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err := json.Unmarshal([]byte(body), &request); err != nil {
					t.Fatal(err)
				}
				message := request.Messages[1].Content
				if strings.Contains(request.Messages[0].Content, "意图分类器") {
					var classification struct {
						Request   string   `json:"request"`
						Materials []string `json:"materials"`
					}
					if err := json.Unmarshal([]byte(message), &classification); err != nil {
						t.Fatal(err)
					}
					if classification.Request != tc.classification || classification.Materials[0] != "[1] 综和与润瑟.txt" {
						t.Fatalf("classification copy: %s", message)
					}
				} else if strings.Contains(request.Messages[0].Content, "改写附件角色解析器") {
					if !strings.Contains(message, tc.topic) {
						t.Fatalf("role parsing lost original topic: %s", message)
					}
				} else if !strings.Contains(message, tc.topic) {
					t.Fatalf("generation lost original topic: %s", message)
				}
			}
			wantCalls := 1
			if tc.intent == "rewrite" {
				wantCalls = 2 // Role parsing plus generation; main intent still uses rules.
			}
			if tc.classification != "" && tc.intent != "unclear" {
				wantCalls = 2
			}
			if calls != wantCalls {
				t.Fatalf("model calls=%d, want %d", calls, wantCalls)
			}
		})
	}
}
