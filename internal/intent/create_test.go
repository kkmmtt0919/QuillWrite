package intent

import "testing"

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
