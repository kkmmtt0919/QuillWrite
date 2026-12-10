package intent

import (
	"regexp"
	"strings"
)

// Match a whole, limited instruction, not arbitrary occurrences in its contents.
// The only capturing group is the action to replace; all other bytes are kept.
var voiceActionRules = []struct {
	pattern *regexp.Regexp
	action  string
}{
	{regexp.MustCompile(`^\s*(?:请\s*)?(?:(?:帮我|帮忙|麻烦你)\s*)?(润瑟)\s*(?:一下(?:\s*(?:这篇文章|这段原文|这段话|这篇稿子|这篇文案|原文|稿子))?|(?:这篇文章|这段原文|这段话|这篇稿子|这篇文案|原文|稿子)(?:\s*一下)?)\s*[。！!]?\s*$`), "润色"},
	{regexp.MustCompile(`^\s*(?:请\s*)?(?:(?:帮我|帮忙|麻烦你)\s*)?(综和)\s*(?:一下\s*)?(?:这些资料|这些材料|两份报告|这两份报告|多份报告|这两篇文章|参考资料|上传的材料|提供的材料)(?:\s*(?:写一篇|写一份)(?:报告|文章|综合稿))?\s*[。！!]?\s*$`), "综合"},
}

// normalizeForClassification deliberately misses unfamiliar phrasing. Names,
// quotations and ambiguous requests remain available to the model unchanged.
// Never assign this copy back to the stored topic or the generation request.
func normalizeForClassification(input string) string {
	if strings.ContainsAny(input, "\"'“”‘’「」『』《》〈〉`") ||
		matchesAny(input, "叫", "名为", "名字", "名称", "题为", "标题为") {
		return input
	}
	for _, rule := range voiceActionRules {
		if span := rule.pattern.FindStringSubmatchIndex(input); span != nil {
			return input[:span[2]] + rule.action + input[span[3]:]
		}
	}
	return input
}
