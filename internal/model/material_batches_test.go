package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRewriteLongPreservesOrderAndStreams(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test")
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			if enabled {
				t.Setenv("QUILLWRITE_TEXT_STREAMS", "rewrite")
			} else {
				t.Setenv("QUILLWRITE_TEXT_STREAMS", "none")
			}
			calls := 0
			client := &http.Client{Transport: textTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				var body struct {
					Messages []ChatMessage `json:"messages"`
					Stream   bool          `json:"stream"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					return nil, err
				}
				if body.Stream != enabled {
					return nil, fmt.Errorf("unexpected stream mode")
				}
				_, source, ok := strings.Cut(body.Messages[len(body.Messages)-1].Content, "原文：\n")
				if !ok {
					return nil, fmt.Errorf("missing source")
				}
				if strings.Contains(source, "[") != strings.Contains(source, "]") {
					return nil, fmt.Errorf("split citation")
				}
				encoded, _ := json.Marshal(source)
				response := `{"choices":[{"message":{"content":` + string(encoded) + `}}]}`
				if enabled {
					response = `data: {"choices":[{"delta":{"content":` + string(encoded) + `}}]}` + "\n\ndata: [DONE]\n\n"
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response))}, nil
			})}
			var visible strings.Builder
			m := Moonshot{}.WithHTTPClient(client).WithExecution(context.Background(), func(s string) { visible.WriteString(s) })
			source := "首段\n" + strings.Repeat("a", 7997-len("首段\n")) + "[1.2]" + strings.Repeat("中", 4000) + "\n尾段"
			result, err := m.RewriteLong("润色", source, "")
			if err != nil || calls < 2 || !strings.Contains(result, "首段") || !strings.Contains(result, "[1.2]") || !strings.HasSuffix(result, "尾段") || strings.Count(result, "中") != 4000 {
				t.Fatalf("calls=%d error=%v", calls, err)
			}
			if enabled && visible.String() != result || !enabled && visible.Len() != 0 {
				t.Fatal("stream differs from result")
			}
		})
	}
}
