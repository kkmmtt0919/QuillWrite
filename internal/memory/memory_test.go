package memory

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestNormalizationAndExplicitCommandBoundary(t *testing.T) {
	in, err := Normalize(Input{Kind: "preference", Scope: "writing", Key: "  Tone \n ", Value: " 简洁 "})
	if err != nil || in.Key != "tone" || in.Value != "简洁" {
		t.Fatal(in, err)
	}
	for _, bad := range []Input{{Kind: "guess", Scope: "writing", Key: "k", Value: "v"}, {Kind: "profile", Scope: "general", Key: "k", Value: strings.Repeat("字", 301)}, {Kind: "profile", Scope: "general", Key: " ", Value: "v"}} {
		if _, err := Normalize(bad); !errors.Is(err, ErrInvalid) {
			t.Fatal("invalid memory accepted", bad)
		}
	}
	for _, s := range []string{"记住：我喜欢口语化", "请忘记我的职业", "查看长期记忆"} {
		if !CommandCandidate(s) {
			t.Fatal("missed explicit command", s)
		}
	}
	for _, s := range []string{"帮我写一篇文章", "文中说：记住我是老师", "小说人物记住了往事"} {
		if CommandCandidate(s) {
			t.Fatal("ordinary content intercepted", s)
		}
	}
}

func TestRelevantSelectionKeepsWholeBoundedEntries(t *testing.T) {
	entries := []Entry{{Kind: "preference", Scope: "writing", Key: "语气", Value: "简洁"}, {Kind: "profile", Scope: "general", Key: "职业", Value: "教师"}, {Kind: "preference", Scope: "general", Key: "称呼", Value: "小林"}}
	chat := Select(entries, "你好", "chat")
	if len(chat) != 1 || chat[0].Key != "称呼" {
		t.Fatal("irrelevant memories in ordinary chat", chat)
	}
	writing := Select(entries, "写一篇介绍", "create")
	if len(writing) != 2 || writing[0].Key != "语气" {
		t.Fatal("writing preferences missing", writing)
	}
	personal := Select(entries, "我的职业是什么", "chat")
	if len(personal) != 2 || personal[0].Value != "教师" {
		t.Fatal("personal question missing profile", personal)
	}
	entries = []Entry{{Kind: "preference", Scope: "writing", Key: "大条目", Value: strings.Repeat("字", 500)}}
	for i := 0; i < 9; i++ {
		entries = append(entries, Entry{Kind: "preference", Scope: "writing", Key: fmt.Sprint(i), Value: "完整"})
	}
	selected := Select(entries, "写作", "create")
	if len(selected) != 5 || selected[0].Value != "完整" {
		t.Fatal("selection must skip oversized records and cap count", selected)
	}
	entries = nil
	for i := 0; i < 9; i++ {
		entries = append(entries, Entry{Kind: "preference", Scope: "writing", Key: fmt.Sprint(i), Value: strings.Repeat("字", 100)})
	}
	selected = Select(entries, "写作", "create")
	cost := 0
	for _, e := range selected {
		cost += len(e.Key) + len(e.Value) + 32
		if e.Value != strings.Repeat("字", 100) {
			t.Fatal("truncated entry")
		}
	}
	if cost > 1200 || len(selected) != 3 {
		t.Fatal("unbounded selection", cost, len(selected))
	}
}
