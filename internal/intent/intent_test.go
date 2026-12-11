package intent

import (
	"strings"
	"testing"
)

func TestDetectIntent(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"帮我处理一下", "unclear"},
		{"帮我整理一下", "unclear"},
		{"把两份报告整理成一篇文章", "synthesize"},
		{"综合上传的材料", "synthesize"},
		{"把这段话精简一下", "rewrite"},
		{"去掉原文的最后一句", "rewrite"},
		{"请撰写一份会议通知", "create"},
		{"手写笔有哪些品牌", "unclear"},
		{"润色原文，再写一篇评论", "unclear"},
		{"你结合我给你的两个材料，基于文件一的措词去润色，但是需要加入和融合文件二的信息", "unclear"},
		{"帮我润瑟这段原文", "unclear"},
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
		{"帮我整理一下", "unclear"},
		{"帮我润色一下", "rewrite"},
		{"帮我写一篇新文章", "create"},
		{"整理一下这篇稿子的措辞，让它更通顺", "rewrite"},
		{"把这段改得更口语一点", "rewrite"},
		{"把这段调成聊天的语气", "rewrite"},
		{"写一篇关于 Go 并发的文章", "create"},
		// 你来补：新写、润色、整理多篇报告。
	}

	for _, tc := range cases {
		got, err := Resolve(tc.input, mockModelIntent)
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

	got, err := Resolve("写一篇关于 Go 并发的文章", fallback)
	if got != "create" || err != nil {
		t.Errorf("得到 %q，期望 create，错误 %v", got, err)
	}
}

func mockModelIntent(input string) (string, error) {
	if strings.Contains(input, "聊天的语气") {
		return "rewrite", nil
	}
	return "unclear", nil
}

func TestFourIntentRouting(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		fallback    bool
	}{
		{"你好", "chat", false},
		{"  谢谢你！ ", "chat", false},
		{"如何润色这篇文章", "chat", true},
		{"缩写和总结有什么区别", "chat", true},
		{"怎么提取文章的观点", "chat", true},
		{"润色这段原文", "rewrite", false},
		{"缩写这段原文", "rewrite", false},
		{"扩写这段原文", "rewrite", false},
		{"提取这篇文章的核心观点", "synthesize", false},
		{"提炼文件一的要点", "synthesize", false},
		{"总结这段原文", "synthesize", false},
		{"归纳上传材料的重点", "synthesize", false},
		{"综合两份报告", "synthesize", false},
		{"润色原文，再提取观点", "unclear", true},
		{"帮我处理一下", "unclear", true},
	} {
		t.Run(tc.input, func(t *testing.T) {
			calls := 0
			got, err := Resolve(tc.input, func(input string) (string, error) {
				calls++
				if input != tc.input {
					t.Errorf("changed input: %q", input)
				}
				return tc.want, nil
			})
			wantCalls := 0
			if tc.fallback {
				wantCalls = 1
			}
			if err != nil || got != tc.want || calls != wantCalls {
				t.Fatalf("got=%s err=%v calls=%d", got, err, calls)
			}
		})
	}
}
