package intent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var explicitLength = regexp.MustCompile(`([0-9]+)\s*(?:个\s*)?字`)
var genericPlanningRequest = regexp.MustCompile(`^\s*(?:请帮我|帮我|请)?\s*(?:写|撰写|生成)(?:一篇|一份)(?:\s*(?:详细的?|深入的?|[0-9]+\s*字的?))*\s*(?:行业研究报告|研究报告|论文)\s*[。！!？?]?$`)

// ExplicitWritingMode recognizes instructions about the output process.
// Requiring an instruction boundary avoids interpreting article subject matter
// such as “介绍如何写提纲” as a request to produce an outline.
var directInstruction = regexp.MustCompile(`(?:^|[，。；,;！!\n])\s*(?:请|并|也请)?(?:(?:不要|不用|无需|不必)(?:先)?(?:列|写|给|出)?(?:我)?(?:提纲|大纲)|直接(?:给我|写|生成|输出|提供)\s*(?:完整|一篇|一份|成稿|正文|写完|完|[0-9]|$)|只要正文)`)
var outlineInstruction = regexp.MustCompile(`(?:^|[，。；,;！!\n])\s*(?:请|并|也请)?(?:先(?:给我|给)?(?:列|写|出|提供)?|只要|只写|直接(?:给我|写|生成|输出|提供))\s*(?:一份|一个|个|份)?(?:提纲|大纲)`)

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
	// Short formats can be delivered in one pass. Detailed reports and papers
	// retain the planning step unless the user explicitly requests a draft.
	if matchesAny(input, "科普短文", "小短文", "短文", "简短介绍", "简单介绍", "朋友圈", "简短的介绍", "简短文章") {
		words, mode = 300, "direct"
	}
	if matchesAny(input, "详细的行业研究报告", "详细行业研究报告", "行业研究报告", "研究报告", "论文") {
		mode = "outline"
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

// ClearLightWriting identifies self-contained requests that need no routing
// model. Requests involving current facts, sources, edits or a prior draft
// remain on the normal understanding path.
func ClearLightWriting(input string) bool {
	s := strings.TrimSpace(input)
	if needsWritingContext(s) || matchesAny(s, "提纲", "大纲") {
		// Explicit outline instructions are handled by the regular route.
		return false
	}
	for _, prefix := range []string{"请帮我", "帮我", "请"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
			break
		}
	}
	if !matchesAny(s, "写一篇", "写一段", "写一则", "简单介绍", "简短介绍", "写个小短文") {
		return false
	}
	if !(strings.HasPrefix(s, "写一篇") || strings.HasPrefix(s, "写一段") || strings.HasPrefix(s, "写一则") ||
		strings.HasPrefix(s, "简单介绍") || strings.HasPrefix(s, "简短介绍") || strings.HasPrefix(s, "写个小短文")) {
		return false
	}
	_, _, mode := CreateOptions(s)
	return mode == "direct" && (matchesAny(s, "科普短文", "短文", "介绍", "朋友圈") || explicitLength.MatchString(s))
}

// ClearWriting also recognizes an explicit choice of outline or full draft.
// Keep requests that need external evidence or an existing document on the
// normal understanding path.
func ClearWriting(input string) bool {
	// A generic report or paper request can start with an outline even when
	// the user has not supplied a particular subject yet.
	if genericPlanningRequest.MatchString(input) {
		return true
	}
	if ClearLightWriting(input) {
		return true
	}
	if needsWritingContext(input) {
		return false
	}
	mode, conflict := ExplicitWritingMode(input)
	return !conflict && mode != ""
}

func needsWritingContext(input string) bool {
	return matchesAny(input, "联网", "搜索", "查找", "查询", "检索", "来源", "引用", "最新", "今天", "今日", "本周", "今年", "实时", "刚刚", "近期", "目前", "数据", "统计", "行情", "天气", "新闻", "政策", "排名", "附件", "原文", "这篇", "这段", "修改", "润色", "改写", "重写")
}
