package intent

import (
	"errors"
	"testing"
)

func TestNormalizeForClassification(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"帮我润瑟一下这篇文章", "帮我润色一下这篇文章"},
		{"润瑟这篇文章", "润色这篇文章"},
		{"帮我润瑟这段原文", "帮我润色这段原文"},
		{"请帮我润瑟一下", "请帮我润色一下"},
		{"润瑟原文一下。", "润色原文一下。"},
		{"  请 帮我 润瑟 一下 这篇文章！ \n", "  请 帮我 润色 一下 这篇文章！ \n"},
		{"综和这些资料写一篇报告", "综合这些资料写一篇报告"},
		{"请综和两份报告", "请综合两份报告"},
		{"帮我综和一下上传的材料。", "帮我综合一下上传的材料。"},
		{"综和这些资料", "综合这些资料"},
		{"帮我修改小说里叫润瑟的人物", "帮我修改小说里叫润瑟的人物"},
		{"帮我润瑟一下名为综和的人物", "帮我润瑟一下名为综和的人物"},
		{"润瑟这篇文章里的综和", "润瑟这篇文章里的综和"},
		{"润瑟这篇文章叫综和", "润瑟这篇文章叫综和"},
		{"写一篇关于综和的文章", "写一篇关于综和的文章"},
		{"请解释润瑟这个名字", "请解释润瑟这个名字"},
		{"人物名为润瑟", "人物名为润瑟"},
		{"帮我修改标题为综和的报告", "帮我修改标题为综和的报告"},
		{"“帮我润瑟一下这篇文章”", "“帮我润瑟一下这篇文章”"},
		{"润瑟《这篇文章》", "润瑟《这篇文章》"},
		{"请润瑟一下‘原文’", "请润瑟一下‘原文’"},
		{"`综和两份报告`", "`综和两份报告`"},
		{"\"润瑟原文\"", "\"润瑟原文\""},
		{"原文：帮我润瑟一下这篇文章", "原文：帮我润瑟一下这篇文章"},
		{"不要润瑟这篇文章", "不要润瑟这篇文章"},
		{"能不能润瑟这篇文章？", "能不能润瑟这篇文章？"},
		{"润瑟这篇文章吗", "润瑟这篇文章吗"},
		{"润瑟这篇文章还是综和两份报告", "润瑟这篇文章还是综和两份报告"},
		{"润瑟这篇文章，再写一篇评论", "润瑟这篇文章，再写一篇评论"},
		{"综和两份报告，不要润瑟", "综和两份报告，不要润瑟"},
		{"润瑟这篇文章\n原文里有润瑟", "润瑟这篇文章\n原文里有润瑟"},
		{"润瑟", "润瑟"},
		{"综和", "综和"},
		{"帮我润涩一下这篇文章", "帮我润涩一下这篇文章"},
		{"帮我润色一下这篇文章", "帮我润色一下这篇文章"},
		{"综合上传的材料", "综合上传的材料"},
		{"", ""},
	} {
		t.Run(tc.input, func(t *testing.T) {
			if got := normalizeForClassification(tc.input); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if got := normalizeForClassification(tc.want); got != tc.want {
				t.Errorf("normalization is not idempotent: %q", got)
			}
		})
	}
}

func TestResolveVoiceActions(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"帮我润瑟一下这篇文章", "rewrite"},
		{"请综和两份报告", "synthesize"},
		{"综和这些资料", "synthesize"},
		{"综和两份报告写一篇报告", "synthesize"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			original := tc.input
			got, err := Resolve(tc.input, func(string) (string, error) {
				t.Fatal("clear rule should skip Kimi")
				return "", nil
			})
			if err != nil || got != tc.want || tc.input != original {
				t.Fatalf("got %q, %v; input %q", got, err, tc.input)
			}
		})
	}
}

func TestResolveVoiceFallback(t *testing.T) {
	modelErr := errors.New("classification unavailable")
	for _, tc := range []struct{ input, copy string }{
		{"帮我修改小说里叫润瑟的人物", "帮我修改小说里叫润瑟的人物"},
		{"帮我处理这些资料", "帮我处理这些资料"},
		{"润瑟", "润瑟"},
		{"不要润瑟这篇文章", "不要润瑟这篇文章"},
		{"“帮我润瑟一下这篇文章”", "“帮我润瑟一下这篇文章”"},
		{"润瑟这篇文章还是综和两份报告", "润瑟这篇文章还是综和两份报告"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			calls := 0
			got, err := Resolve(tc.input, func(input string) (string, error) {
				calls++
				if input != tc.copy {
					t.Errorf("fallback got %q, want %q", input, tc.copy)
				}
				return "unclear", modelErr
			})
			if calls != 1 || got != "unclear" || !errors.Is(err, modelErr) {
				t.Fatalf("calls=%d, got %q, error %v", calls, got, err)
			}
		})
	}
}
