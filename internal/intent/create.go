package intent

import (
	"fmt"
	"regexp"
	"strconv"
)

var explicitLength = regexp.MustCompile(`([0-9]+)\s*(?:个\s*)?字`)

// ExplicitWritingMode recognizes instructions about the output process.
// Requiring an instruction boundary avoids interpreting article subject matter
// such as “介绍如何写提纲” as a request to produce an outline.
var directInstruction = regexp.MustCompile(`(?:^|[，。；,;！!\n])\s*(?:请|并|也请)?(?:(?:不要|不用|无需|不必)(?:先)?(?:列|写|给|出)?(?:我)?(?:提纲|大纲)|直接(?:给我|写|生成|输出|提供)\s*(?:完整|一篇|一份|成稿|正文|写完|完|[0-9]|$)|只要正文)`)
var outlineInstruction = regexp.MustCompile(`(?:^|[，。；,;！!\n])\s*(?:请|并|也请)?(?:先(?:给我|给|列|写|出|提供)|只要|只写|直接(?:给我|写|生成|输出|提供))\s*(?:一份|一个)?(?:提纲|大纲)`)

func ExplicitWritingMode(topic string) (string, bool) {
	outline := outlineInstruction.MatchString(topic)
	// “直接给我一份提纲” is one outline instruction.
	direct := directInstruction.MatchString(outlineInstruction.ReplaceAllString(topic, ""))
	if direct && outline {
		return "", true
	}
	if direct {
		return "direct", false
	}
	if outline {
		return "outline", false
	}
	return "", false
}

func ResolveWritingMode(topic, requested, fallback string) (string, error) {
	if requested != "" && requested != "direct" && requested != "outline" {
		return "", fmt.Errorf("写作方式无效，请选择自动、直接写完或先看提纲。")
	}
	explicit, conflict := ExplicitWritingMode(topic)
	if conflict || (requested != "" && explicit != "" && requested != explicit) {
		return "", fmt.Errorf("文字要求与写作方式有冲突，请先选择直接写完或先看提纲。")
	}
	if requested != "" {
		return requested, nil
	}
	if explicit != "" {
		return explicit, nil
	}
	return fallback, nil
}

func CreateOptions(input string) (genre string, words int, mode string) {
	genre, words, mode = "article", 400, "outline"
	switch {
	case matchesAny(input, "小红书"):
		genre, words, mode = "xiaohongshu", 200, "direct"
	case matchesAny(input, "抖音"):
		genre, words, mode = "douyin", 200, "direct"
	case matchesAny(input, "新闻稿"):
		genre = "press_release"
	case matchesAny(input, "散文"):
		genre = "essay"
	case matchesAny(input, "文案"):
		genre, words, mode = "copy", 200, "direct"
	case matchesAny(input, "请假条", "通知", "群消息", "群通知"):
		words, mode = 200, "direct"
	}
	if match := explicitLength.FindStringSubmatch(input); match != nil {
		if n, err := strconv.Atoi(match[1]); err == nil && n > 0 {
			words = n
			mode = "direct"
			if n > 400 {
				mode = "outline"
			}
		}
	}
	if explicit, conflict := ExplicitWritingMode(input); !conflict && explicit != "" {
		mode = explicit
	}
	return
}
