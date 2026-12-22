package intent

import "testing"

func TestRequestedWritingPaths(t *testing.T) {
	for _, tc := range []struct {
		input, mode string
		local       bool
	}{
		{"写一篇穿搭科普短文", "direct", true},
		{"简单介绍一下三明治穿衣法", "direct", true},
		{"写一段适合朋友圈的文字", "direct", true},
		{"写一篇300字的文章", "direct", true},
		{"写一份详细的行业研究报告", "outline", true},
		{"写一篇3000字的论文", "outline", true},
		{"先给我列个提纲", "outline", true},
		{"直接写完，不要提纲", "direct", true},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, _, mode := CreateOptions(tc.input)
			if mode != tc.mode || ClearWriting(tc.input) != tc.local {
				t.Fatalf("mode=%s local=%v", mode, ClearWriting(tc.input))
			}
		})
	}
	for _, input := range []string{"联网写一篇300字的文章", "写一篇关于今天新闻的短文", "润色这篇短文", "如何写提纲"} {
		if ClearWriting(input) {
			t.Errorf("ambiguous or search-dependent request routed locally: %s", input)
		}
	}
}

func TestCreateOptions(t *testing.T) {
	for _, tc := range []struct {
		input, genre, mode string
		words              int
	}{
		{"写一篇200字的小红书文案", "xiaohongshu", "direct", 200},
		{"写一篇400字的散文", "essay", "direct", 400},
		{"写一篇401字的散文", "essay", "outline", 401},
		{"写一篇约800字的新闻稿", "press_release", "outline", 800},
		{"写个抖音文案", "douyin", "direct", 200},
		{"写一篇不超过300字的文案", "copy", "direct", 300},
		{"写一篇200字的文章，先给我提纲", "article", "outline", 200},
	} {
		genre, words, mode := CreateOptions(tc.input)
		if genre != tc.genre || words != tc.words || mode != tc.mode || detectIntent(tc.input) != "create" {
			t.Errorf("%q: got %s, %d, %s, intent %s", tc.input, genre, words, mode, detectIntent(tc.input))
		}
	}
	if got := detectIntent("润色这篇小红书文案"); got != "rewrite" {
		t.Errorf("edit request classified as %s", got)
	}
}

func TestWritingModeInstructions(t *testing.T) {
	for _, tc := range []struct {
		topic, requested, fallback, want string
		conflict                         bool
	}{
		{"写一份请假条", "", "direct", "direct", false},
		{"直接给我 800 字成稿，不要提纲", "", "outline", "direct", false},
		{"写一篇200字的文章，先列提纲", "", "direct", "outline", false},
		{"写一篇介绍如何写提纲的文章", "", "outline", "outline", false},
		{"写一篇401字的散文", "", "outline", "outline", false},
		{"写一篇文章，直接写提纲", "", "direct", "outline", false},
		{"直接给我一份提纲", "", "direct", "outline", false},
		{"写一篇文章，直接写完，不用列提纲", "outline", "outline", "", true},
		{"写一篇文章，先列提纲，直接写完", "", "outline", "", true},
		{"写一篇文章", "direct", "outline", "direct", false},
		{"写一篇文章", "invalid", "outline", "", true},
	} {
		got, err := ResolveWritingMode(tc.topic, tc.requested, tc.fallback)
		if got != tc.want || (err != nil) != tc.conflict {
			t.Errorf("%q (%s): got %q, %v", tc.topic, tc.requested, got, err)
		}
	}
}

func TestShortWritingRequests(t *testing.T) {
	for _, tc := range []struct{ topic, want string }{
		{"明天请假，帮我写个请假条。", "create"},
		{"直接给我 800 字正文，不要提纲。", "create"},
		{"写 200 字，先列提纲。", "create"},
		{"帮我把这句话改得礼貌些。", "rewrite"},
		{"润色这篇文章，不要提纲。", "rewrite"},
		{"如何写请假条？", "unclear"},
	} {
		if got := detectIntent(tc.topic); got != tc.want {
			t.Errorf("%q: got %s, want %s", tc.topic, got, tc.want)
		}
	}
}
