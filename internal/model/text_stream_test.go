package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type textTestTransport func(*http.Request) (*http.Response, error)

func (f textTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPublicTextMethodsAndPrivateOutlineRevision(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	t.Setenv("QUILLWRITE_TEXT_STREAMS", "all")
	var stream bool
	client := &http.Client{Transport: textTestTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Stream bool `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		stream = input.Stream
		body := `data: {"choices":[{"delta":{"content":"第一段 "}}]}` + "\n\n" +
			`data: {"choices":[{"delta":{"content":"第二段","reasoning_content":"内部"}}]}` + "\n\ndata: [DONE]\n\n"
		if !stream {
			body = `{"choices":[{"message":{"content":"{\"outline\":\"新版提纲\",\"changes\":\"修改\"}"}}]}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var visible strings.Builder
	m := Moonshot{}.WithHTTPClient(client).WithExecution(context.Background(), func(s string) { visible.WriteString(s) })
	cases := []struct {
		name string
		call func() (string, error)
	}{
		{"chat", func() (string, error) { return m.Chat("问题") }},
		{"rewrite", func() (string, error) { return m.Rewrite("润色", "原文", "参考") }},
		{"revision", func() (string, error) { return m.ReviseDraft("要求", "修改", "article", 800) }},
		{"synthesis", func() (string, error) { return m.Synthesize("总结", "材料") }},
		{"outline", func() (string, error) { return m.GenerateOutline("写作", "article", 800) }},
		{"draft", func() (string, error) { return m.DraftFromOutline("写作", "提纲", "article", 800) }},
		{"materials", func() (string, error) { return m.AnswerMaterials("问题", UnderstandingEvidence{}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			visible.Reset()
			result, err := tc.call()
			if err != nil || !stream || result != "第一段 第二段" || visible.String() != result {
				t.Fatalf("result=%q visible=%q stream=%v err=%v", result, visible.String(), stream, err)
			}
		})
	}
	visible.Reset()
	revision, err := m.ReviseOutline("写作", "提纲", "修改", "article", 800)
	if err != nil || stream || visible.Len() != 0 || revision.Outline != "新版提纲" {
		t.Fatalf("private revision=%+v stream=%v visible=%q err=%v", revision, stream, visible.String(), err)
	}
	t.Setenv("QUILLWRITE_TEXT_STREAMS", "draft")
	_, err = m.Chat("问题")
	if err != nil || stream || visible.Len() != 0 {
		t.Fatalf("disabled chat streamed: stream=%v visible=%q err=%v", stream, visible.String(), err)
	}
	result, err := m.DraftFromOutline("写作", "提纲", "article", 800)
	if err != nil || !stream || visible.String() != result {
		t.Fatalf("enabled draft did not stream: %q %q %v", result, visible.String(), err)
	}
}

func TestTextStreamOnlyPublishesContent(t *testing.T) {
	stream := `data: {"choices":[{"delta":{"reasoning_content":"私有推理"}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"content":"  你好 ","reasoning_content":"隐藏"}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"content":"🙂\n"}}]}` + "\n\n" + "data: [DONE]\n\n"
	var visible bytes.Buffer
	result, err := readTextStream(strings.NewReader(stream), func(s string) { visible.WriteString(s) })
	if err != nil || result != "你好 🙂" || visible.String() != result {
		t.Fatalf("result=%q visible=%q err=%v", result, visible.String(), err)
	}
}

func TestTextStreamRejectsIncompleteAndErrors(t *testing.T) {
	for _, tail := range []string{"", `data: {"error":{"message":"failed"}}` + "\n", `data: {"choices":[{"delta":{},"finish_reason":"length"}]}` + "\n\n data: [DONE]\n", "data: invalid\n"} {
		stream := `data: {"choices":[{"delta":{"content":"部分"}}]}` + "\n\n" + tail
		if _, err := readTextStream(strings.NewReader(stream), nil); err == nil {
			t.Fatalf("accepted incomplete stream %s", fmt.Sprintf("%q", tail))
		}
	}
}
