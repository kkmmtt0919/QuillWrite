package main

import "testing"

func TestDetectIntent(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"帮我处理一下", "unclear"},
		{"帮我整理一下", "synthesize"},
		{"帮我润色一下", "rewrite"},
		{"帮我写一篇新文章", "create"},
		{"整理一下这篇稿子的措辞，让它更通顺", "rewrite"},
		{"把这段改得更口语一点", "rewrite"},
		{"把这段调成聊天的语气", "unclear"},
		// 你来补：新写、润色、整理多篇报告。
	}

	for _, tc := range cases {
		if got := detectIntent(tc.input); got != tc.want {
			t.Errorf("输入 %q：得到 %q，期望 %q", tc.input, got, tc.want)
		}
	}
}

func TestResolveIntent(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"帮我处理一下", "unclear"},
		{"帮我整理一下", "synthesize"},
		{"帮我润色一下", "rewrite"},
		{"帮我写一篇新文章", "create"},
		{"整理一下这篇稿子的措辞，让它更通顺", "rewrite"},
		{"把这段改得更口语一点", "rewrite"},
		{"把这段调成聊天的语气", "rewrite"},
		{"写一篇关于 Go 并发的文章", "create"},
		// 你来补：新写、润色、整理多篇报告。
	}

	for _, tc := range cases {
		got, err := resolveIntent(tc.input, mockModelIntent)
		if err != nil || got != tc.want {
			t.Errorf("输入 %q：得到 %q，期望 %q，错误 %v", tc.input, got, tc.want, err)
		}
	}
}
func TestResolveIntentSkipsFallback(t *testing.T) {
    fallback := func(_ string) (string, error) {
        t.Fatal("规则已识别，不应该调用候补")
        return "", nil
    }

    got, err := resolveIntent("写一篇关于 Go 并发的文章", fallback)
    if got != "create" || err != nil {
        t.Errorf("得到 %q，期望 create，错误 %v", got, err)
    }
}
