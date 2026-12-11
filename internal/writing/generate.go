package writing

import (
	"fmt"
	"log"
	"strings"
	"time"

	"writing-workbench/internal/model"
)

func LogModelStage(taskID, stage string, started time.Time, err error) {
	elapsed := time.Since(started).Round(time.Millisecond)
	if err != nil {
		log.Printf("任务 %s | %s | 耗时=%s | 失败: %v", taskID, stage, elapsed, err)
		return
	}
	log.Printf("任务 %s | %s | 耗时=%s | 成功", taskID, stage, elapsed)
}

func GenerateInitial(run Run, referenceText string, moonshot model.Moonshot) Run {
	taskID, intent, topic, source, evidence := run.ID, run.Intent, run.Topic, run.Source, run.Evidence

	var result, outline string
	var warnings []string
	status := "completed"

	if intent == "rewrite" {
		started := time.Now()
		rewritten, err := moonshot.Rewrite(topic, source, referenceText)
		LogModelStage(taskID, "改写", started, err)
		if err != nil {
			status = "failed"
			result = "改写失败，请稍后重试。"
		} else {
			result = rewritten
		}
	} else if intent == "create" {
		if run.WritingMode == "direct" {
			return GenerateDraft(run, moonshot)
		}
		started := time.Now()
		var err error
		outline, err = moonshot.GenerateOutline(topic, run.Genre, run.TargetWords)
		LogModelStage(taskID, "生成提纲", started, err)
		if err != nil {
			status = "failed"
			result = "提纲生成失败，请重新提交。"
		} else {
			status = "awaiting_outline_approval"
		}
	} else if intent == "synthesize" {
		var numberedMaterials strings.Builder
		for _, paragraph := range evidence {
			fmt.Fprintf(&numberedMaterials, "[%s] %s\n%s\n\n", paragraph.ID, paragraph.Name, paragraph.Text)
		}
		started := time.Now()
		synthesized, err := moonshot.Synthesize(topic, numberedMaterials.String())
		LogModelStage(taskID, "综合资料", started, err)
		if err != nil {
			status = "failed"
			result = "综合失败，请稍后重试。"
		} else {
			result = synthesized
			warnings = citationWarnings(result, evidence)
		}
	} else if intent == "chat" {
		started := time.Now()
		answer, err := moonshot.Chat(topic)
		LogModelStage(taskID, "普通问答", started, err)
		if err != nil {
			status = "failed"
			result = "回复失败，请稍后重试。"
		} else {
			result = answer
		}
	} else {
		status = "failed"
		result = "不支持的任务类型，请重新提交。"
	}

	run.Status = status
	run.Result = result
	run.Outline = outline
	run.CitationWarnings = warnings
	if outline != "" {
		run.OutlineVersion = 1
	}
	return run
}

func GenerateDraft(run Run, moonshot model.Moonshot) Run {
	started := time.Now()
	result, err := moonshot.DraftFromOutline(run.Topic, run.Outline, run.Genre, run.TargetWords)
	LogModelStage(run.ID, "生成正文", started, err)
	run.Status = "completed"
	if err != nil {
		run.Status = "failed"
		result = "正文生成失败，可以按已确认的提纲重试。"
		if run.WritingMode == "direct" {
			result = "正文生成失败，请重新提交。"
		}
	}
	run.Result = result
	return run
}
