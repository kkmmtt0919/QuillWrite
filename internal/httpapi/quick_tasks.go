package httpapi

import (
	"errors"
	"strings"

	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

// Labels are the wire values. Keep the original request untouched for retries
// and draft recovery. Only the effective request includes these instructions.
var quickInstructions = map[string]map[string]string{
	"write": {
		"新闻稿":   "用标题、导语和正文组织，先交代核心事实，缺失的信息标为待补，不虚构引语。",
		"通知":    "交代对象、时间、地点和需要完成的事项。",
		"发言稿":   "围绕场合和听众安排开场、观点和结束语，适合现场朗读。",
		"工作汇报":  "先写成果，再写问题与下一步计划，不编造数据。",
		"请假条":   "写清称呼、事由、起止时间和交接安排。",
		"邮件":    "包含主题、称呼、正文和明确的回复要求。",
		"宣传稿":   "突出面向目标读者的具体价值和行动建议。",
		"活动报道":  "先写活动亮点，再写过程和成果，不虚构事实。",
		"人物专访":  "按主题组织问答，没有提供的受访者回答标为待补。",
		"公众号文章": "从读者关心的问题切入，用小标题分层展开。",
		"小红书笔记": "用简短标题和分段要点分享体验，不虚构亲身经历。",
		"短视频口播": "开头点题，正文用自然短句，收尾强调重点。",
		"朋友圈文案": "像向熟人分享近况一样简洁自然。",
		"散文":    "围绕具体场景和感受展开，保留个人口吻。",
		"随笔":    "从日常细节引出思考，保持自然的叙述节奏。",
		"读后感":   "结合具体段落谈感受，不虚构原书引文。",
		"故事":    "用人物目标和冲突推动情节，结尾回应开头。",
		"课程论文":  "提出论点，分层论证，注明依据，不编造文献。",
		"心得体会":  "结合经历写出收获与实践计划。",
		"学习总结":  "概括学习内容、收获、不足和后续安排。",
		"研究报告":  "按研究问题、方法、证据、结论和局限组织，不虚构数据。",
		"调研报告":  "写清调研范围、发现、依据与建议，区分事实与推断。",
	},
	"edit": {
		"自然润色":    "保留原意和个人语气，调整生硬的表达。",
		"精简篇幅":    "删除重复和空话，保留关键事实、数字和限定条件。",
		"更正式":     "使用适合工作场合的书面表达，保留原意。",
		"更口语":     "使用日常说法和短句，便于朗读。",
		"只改错别字":   "只修正确定的错别字，保留原句、标点、段落和格式，不作其他润色。",
		"理顺结构":    "按逻辑重排段落，补上必要的过渡。",
		"扩写内容":    "展开已有观点和细节，不虚构事实、案例或数据。",
		"减少 AI 感": "减少套话、机械排比和生硬的连接词，保留作者的用词习惯。",
	},
	"summary": {
		"核心要点": "先给一句话结论，再列出三到五条有依据的要点。",
		"快速摘要": "用一段简洁的文字概括主要内容和结论。",
		"行动清单": "按任务、负责人、截止日期列成 Markdown 表格，未写明的标注待确认。",
		"关键数据": "用 Markdown 表格列出数值、单位、时间和出处。",
		"会议纪要": "按议题、决定、分歧和待办整理。",
		"详细解读": "逐章节梳理内容，解释重点及其依据。",
		"逐份对比": "用 Markdown 表格分栏比较各份材料的共同点、差异和冲突，标明来源。共性与差异都要给出依据。",
		"综合整理": "跨材料按主题归纳，合并重复内容，分别标明各来源和不同结论。",
	},
}

func quickLabel(in writing.CreateRunInput) string {
	label := map[string]string{"write": "帮我写", "edit": "帮我改", "summary": "总结文件"}[in.QuickKind]
	if label == "" {
		return in.Topic
	}
	label += " · " + in.QuickOption
	if strings.TrimSpace(in.Topic) != "" {
		label += "\n" + in.Topic
	}
	return label
}

// Called after resolving text chunks, so a long paste counts as one source.
func quickTask(in writing.CreateRunInput) (*model.Understanding, error) {
	if in.QuickKind == "" && in.QuickOption == "" {
		return nil, nil
	}
	instruction, ok := quickInstructions[in.QuickKind][in.QuickOption]
	if !ok || in.TargetRunID != "" || (in.QuickKind != "write" && in.RequestedWritingMode != "") {
		return nil, errors.New("写作任务与选项不匹配，请重新选择。")
	}
	n := len(in.Materials)
	hasSource := strings.TrimSpace(in.Source) != ""
	if hasSource {
		n++
	}
	if in.QuickKind == "write" {
		if n == 0 && strings.TrimSpace(in.Topic) == "" {
			return nil, errors.New("请填写写作主题或添加材料。")
		}
	} else if n == 0 {
		return nil, errors.New("请粘贴原文或添加附件。")
	}
	if n < 2 && (in.QuickOption == "逐份对比" || in.QuickOption == "综合整理") {
		return nil, errors.New("请提供至少两份材料。")
	}
	u := &model.Understanding{Action: "new_task", EffectiveRequest: quickLabel(in) + "\n" + instruction}
	switch in.QuickKind {
	case "write":
		u.Intent = "create"
	case "summary":
		u.Intent = "synthesize"
	case "edit":
		u.Intent = "rewrite"
		// The composer displays the same rule when more than one file is present.
		if !hasSource {
			u.BaseMaterial = 1
		}
		for i := range in.Materials {
			if i+1 != u.BaseMaterial {
				u.ReferenceMaterials = append(u.ReferenceMaterials, i+1)
			}
		}
	}
	return u, nil
}
