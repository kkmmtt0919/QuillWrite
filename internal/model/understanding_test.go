package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func understandingStream(parts ...string) string {
	var b bytes.Buffer
	for _, part := range parts {
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": part}}}})
		fmt.Fprintf(&b, "data: %s\n\n", data)
	}
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

func TestUnderstandingStreamsOnlyValidatedChat(t *testing.T) {
	var visible strings.Builder
	u, err := readUnderstanding(strings.NewReader(understandingStream(
		`{"action":"ch`, `at","intent":"chat","need_search":false}`+"\n你好，", "今天辛苦了。")),
		false, false, true, 0, func(s string) { visible.WriteString(s) })
	if err != nil || u.Reply != "你好，今天辛苦了。" || visible.String() != u.Reply {
		t.Fatalf("%+v %v %q", u, err, visible.String())
	}
	visible.Reset()
	u, err = readUnderstanding(strings.NewReader(understandingStream(
		`{"action":"chat","intent":"chat","need_search":true,"queries":["事件"]}`+"\n未经检索的答案")),
		false, false, true, 0, func(s string) { visible.WriteString(s) })
	if err != nil || !u.NeedSearch || visible.Len() != 0 || u.Reply != "" {
		t.Fatalf("search leaked: %+v %v", u, err)
	}
	_, err = readUnderstanding(strings.NewReader(understandingStream(
		`{"action":"chat","intent":"create","need_search":false}`+"\n错误")),
		false, false, true, 0, func(s string) { visible.WriteString(s) })
	if err == nil || visible.Len() != 0 {
		t.Fatal("invalid routing leaked")
	}
}

func TestUnderstandingRejectsAmbiguousChatHeaders(t *testing.T) {
	for _, header := range []string{
		`{"action":"chat","intent":"chat"}`,
		`{"action":"chat","intent":"chat","need_search":null}`,
		`{"action":"chat","intent":"chat","need_search":"false"}`,
		`{"action":"chat","intent":"create","need_search":false}`,
	} {
		var visible strings.Builder
		_, err := readUnderstanding(strings.NewReader(understandingStream(header[:len(header)/2], header[len(header)/2:]+"\n不可泄漏")), false, false, true, 0, func(s string) { visible.WriteString(s) })
		if err == nil || visible.Len() != 0 {
			t.Fatalf("accepted invalid header %s", header)
		}
	}
	var visible strings.Builder
	_, err := readUnderstanding(strings.NewReader(`data: {"choices":[{"delta":{"content":"{\\\"action\\\":\\\"chat\\\""}}]}`+"\n\ndata: [DONE]\n\n"), false, false, true, 0, func(s string) { visible.WriteString(s) })
	if err == nil || visible.Len() != 0 {
		t.Fatal("truncated header leaked")
	}
}
