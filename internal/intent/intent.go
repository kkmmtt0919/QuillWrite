package intent

import "strings"

func matchesAny(input string, phrases ...string) bool {
	for _, phrase := range phrases {
		if strings.Contains(input, phrase) {
			return true
		}
	}
	return false
}

func detectIntent(input string) string {
	hasEditTarget := matchesAny(input, "这段", "这篇", "原文", "这句", "稿子", "措辞", "段落", "标题", "文案")
	rewrite := matchesAny(input, "润色", "改写", "重写", "缩写", "扩写", "改得更") ||
		(hasEditTarget && matchesAny(input, "修改", "换成", "调整", "替换", "删去", "去掉", "加入", "缩短", "精简", "展开", "扩充", "补充")) ||
		(matchesAny(input, "整理") && matchesAny(input, "措辞"))
	synthesize := matchesAny(input, "综合", "整理", "总结", "融合", "汇总", "整合", "归纳") &&
		matchesAny(input, "两份", "三份", "多份", "几份", "这两篇", "这几篇", "多篇", "多篇报告", "参考资料", "上传的材料", "提供的材料", "两篇", "两组", "两个材料", "两个文件", "文件二")
	create := matchesAny(input, "写一篇", "写一份", "写稿", "撰写", "写评论", "基于热搜写", "根据热搜写") ||
		(!rewrite && matchesAny(input, "写", "生成") && matchesAny(input, "文案", "新闻稿", "散文"))

	switch {
	case rewrite && (synthesize || create):
		return "unclear"
	case synthesize:
		return "synthesize"
	case rewrite:
		return "rewrite"
	case create:
		return "create"
	default:
		return "unclear"
	}
}

func Resolve(input string, fallback func(string) (string, error)) (string, error) {
	classificationInput := normalizeForClassification(input)
	intent := detectIntent(classificationInput)
	if intent != "unclear" {
		return intent, nil
	}
	return fallback(classificationInput)
}
