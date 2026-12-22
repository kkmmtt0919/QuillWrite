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
	request := strings.Trim(strings.TrimSpace(input), "。！!？?")
	switch request {
	case "你好", "你好啊", "您好", "嗨", "谢谢", "谢谢你", "早上好", "晚上好", "再见":
		return "chat"
	}
	// Questions about an operation are not necessarily requests to perform it.
	for _, prefix := range []string{"怎么", "如何", "怎样", "为什么", "什么是", "请问", "请解释", "解释一下"} {
		if strings.HasPrefix(request, prefix) {
			return "unclear"
		}
	}
	if matchesAny(request, "是什么意思", "是什么", "有什么区别") {
		return "unclear"
	}
	hasEditTarget := matchesAny(input, "这段", "这篇", "原文", "这句", "这句话", "稿子", "措辞", "段落", "标题", "文案")
	rewrite := matchesAny(input, "润色", "改写", "重写", "缩写", "扩写", "改得更") ||
		(hasEditTarget && matchesAny(input, "修改", "改得", "换成", "调整", "替换", "删去", "去掉", "加入", "缩短", "精简", "展开", "扩充", "补充")) ||
		(matchesAny(input, "整理") && matchesAny(input, "措辞"))
	synthesize := matchesAny(input, "综合", "整理", "总结", "融合", "汇总", "整合", "归纳") &&
		matchesAny(input, "两份", "三份", "多份", "几份", "这两篇", "这几篇", "多篇", "多篇报告", "参考资料", "上传的材料", "提供的材料", "两篇", "两组", "两个材料", "两个文件", "文件二")
	synthesize = synthesize ||
		(matchesAny(input, "提取", "提炼", "归纳") && matchesAny(input, "观点", "要点", "重点", "核心信息")) ||
		(matchesAny(input, "总结", "归纳", "综合") && matchesAny(input, "这篇", "这段", "原文", "材料", "报告", "文档", "文件", "文章", "资料"))
	create := matchesAny(input, "写一篇", "写一份", "写稿", "撰写", "写评论", "基于热搜写", "根据热搜写") ||
		(matchesAny(input, "写个", "写一条", "写条") && matchesAny(input, "请假条", "通知", "群消息")) ||
		(!rewrite && matchesAny(input, "写", "生成") && matchesAny(input, "文案", "新闻稿", "散文"))
	mode, conflict := ExplicitWritingMode(input)
	create = create || (!rewrite && !synthesize && !conflict && mode == "direct" && matchesAny(input, "正文", "成稿", "字", "文章")) ||
		(!rewrite && !synthesize && !conflict && mode == "outline" && matchesAny(input, "写", "生成") && matchesAny(input, "字", "文章", "通知"))
	create = create || ClearLightWriting(input) || (!rewrite && !synthesize && !conflict &&
		((mode == "direct" && matchesAny(input, "写完", "成稿", "正文")) || mode == "outline"))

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
