package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	// "fallback"
)

type Material struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type Route struct {
	ID               string                `json:"id"`
	Status           string                `json:"status"`
	Result           string                `json:"result"`
	Topic            string                `json:"topic"`
	Intent           string                `json:"intent"`
	Source           string                `json:"source,omitempty"`
	Outline          string                `json:"outline,omitempty"`
	OutlineVersion   int                   `json:"outline_version"`
	PreviousOutline  string                `json:"previous_outline,omitempty"`
	OutlineHistory   []OutlineHistoryEntry `json:"outline_history,omitempty"`
	OutlineChanges   string                `json:"outline_changes,omitempty"`
	Materials        []Material            `json:"materials,omitempty"`
	Evidence         []EvidenceParagraph   `json:"evidence,omitempty"`
	CitationWarnings []string              `json:"citation_warnings,omitempty"`
}

type OutlineHistoryEntry struct {
	Version int    `json:"version"`
	Text    string `json:"text"`
}

type CreateRunInput struct {
	Topic     string     `json:"topic"`
	Source    string     `json:"source"`
	Materials []Material `json:"materials,omitempty"`
}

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
	create := matchesAny(input, "写一篇", "写一份", "写稿", "撰写", "写评论", "基于热搜写", "根据热搜写")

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

func resolveIntent(input string, fallback func(string) (string, error)) (string, error) {
	intent := detectIntent(input)
	if intent != "unclear" {
		return intent, nil
	}
	// return mockModelIntent(input)
	return fallback(input)
}

func mockModelIntent(input string) (string, error) {
	if strings.Contains(input, "聊天的语气") {
		return "rewrite", nil
	}
	return "unclear", nil
}

func logModelStage(taskID, stage string, started time.Time, err error) {
	elapsed := time.Since(started).Round(time.Millisecond)
	if err != nil {
		log.Printf("任务 %s | %s | 耗时=%s | 失败: %v", taskID, stage, elapsed, err)
		return
	}
	log.Printf("任务 %s | %s | 耗时=%s | 成功", taskID, stage, elapsed)
}

func main() {
	runs := map[string]Route{
		"1": {ID: "1", Status: "running", Result: "", Topic: "topic1"},
		"2": {ID: "2", Status: "completed", Result: "success", Topic: "topic2"},
		"3": {ID: "3", Status: "failed", Result: "error", Topic: "topic3"},
	}
	nextID := 4
	snapshot, err := loadSnapshot()
	switch {
	case os.IsNotExist(err):
		// 第一次运行，没有快照，使用上面初始化的任务和编号。
	case err != nil:
		log.Fatalf("读取任务快照失败：%v", err)
	default:
		if snapshot.Runs == nil || snapshot.NextID < 1 {
			log.Fatal("任务快照缺少 runs 或 next_id")
		}
		runs = snapshot.Runs
		nextID = snapshot.NextID
		log.Printf("已加载 %d 条任务，下一个任务 ID：%d", len(runs), nextID)
		changed := false
		for id, run := range runs {
			if run.Status != "running" {
				continue
			}
			run.Status = "failed"
			run.Result = "上次生成因服务重启而中断，请重新提交。"
			if run.Intent == "create" && strings.TrimSpace(run.Outline) != "" {
				run.Result = "正文生成因服务重启而中断，可以按已确认的提纲重试。"
			}
			runs[id] = run
			changed = true
		}

		if changed {
			if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
				log.Printf("保存中断状态失败: %v", err)
			}
		}
	}
	var mu sync.Mutex
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "index.html")
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		// id := r.URL.Query().Get("id")
		fmt.Fprintf(w, "hi!")
	})

	mux.HandleFunc("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")

		mu.Lock()
		run, found := runs[id]
		mu.Unlock()

		if !found {
			http.Error(w, "Run not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(run)
	})

	mux.HandleFunc("POST /api/runs", func(w http.ResponseWriter, r *http.Request) {
		var input CreateRunInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			http.Error(w, "Invalid request body", http.StatusBadRequest)
			return
		}

		if strings.TrimSpace(input.Source) == "" && len(input.Materials) == 0 {
			switch strings.Trim(input.Topic, " \t\r\n。！？!?，,。") {
			case "整理一下", "帮我整理一下", "整理", "帮我整理":
				http.Error(w, "请贴上要润色的原文，或上传要综合的材料。", http.StatusUnprocessableEntity)
				return
			}
		}
		var decision IntentDecision
		classificationStarted := time.Now()
		classificationSource := "规则"
		intent, err := resolveIntent(input.Topic, func(string) (string, error) {
			classificationSource = "Kimi"
			var classifyErr error
			decision, classifyErr = classifyWithMoonshot(input)
			return decision.Intent, classifyErr
		})
		classificationElapsed := time.Since(classificationStarted).Round(time.Microsecond)
		if err != nil {
			log.Printf("提交失败 | 意图识别 | 来源=%s | 耗时=%s | %v", classificationSource, classificationElapsed, err)
			http.Error(w, "意图识别服务暂时不可用", http.StatusBadGateway)
			return
		}
		if intent == "unclear" {
			log.Printf("提交待澄清 | 意图识别 | 来源=%s | 耗时=%s", classificationSource, classificationElapsed)
			question := strings.TrimSpace(decision.Clarification)
			if question == "" {
				question = "你想写一篇新文章、润色原文，还是综合几份资料？"
			}
			http.Error(w, question, http.StatusUnprocessableEntity)
			return
		}
		var references strings.Builder
		if intent == "rewrite" {
			if decision.BaseMaterial > 0 {
				input.Source = input.Materials[decision.BaseMaterial-1].Text
			}
			for _, number := range decision.ReferenceMaterials {
				material := input.Materials[number-1]
				fmt.Fprintf(&references, "[%d] %s\n%s\n\n", number, material.Name, material.Text)
			}
		}
		if intent == "rewrite" && strings.TrimSpace(input.Source) == "" {
			http.Error(w, "请提供原文内容，或明确指定哪份附件作为底稿。", http.StatusUnprocessableEntity)
			return
		}
		var evidence []EvidenceParagraph
		if intent == "synthesize" {
			evidence = collectEvidence(input.Materials)
		}
		if intent == "synthesize" && len(evidence) == 0 {
			http.Error(w, "请上传要综合的材料。", http.StatusUnprocessableEntity)
			return
		}

		mu.Lock()

		id := strconv.Itoa(nextID)
		nextID++
		run := Route{
			ID:        id,
			Status:    "running",
			Result:    "",
			Topic:     input.Topic,
			Intent:    intent,
			Source:    input.Source,
			Materials: input.Materials,
			Evidence:  evidence,
		}

		runs[id] = run
		mu.Unlock()
		log.Printf("任务 %s | 意图识别 | 来源=%s | 意图=%s | 耗时=%s | 成功", id, classificationSource, intent, classificationElapsed)

		go func(taskID, intent, topic, source, referenceText string) {
			var result, outline string
			var warnings []string
			status := "completed"

			if intent == "rewrite" {
				started := time.Now()
				rewritten, err := rewriteWithMoonshot(topic, source, referenceText)
				logModelStage(taskID, "改写", started, err)
				if err != nil {
					status = "failed"
					result = "改写失败，请稍后重试。"
				} else {
					result = rewritten
				}
			} else if intent == "create" {
				started := time.Now()
				var err error
				outline, err = generateOutline(topic)
				logModelStage(taskID, "生成提纲", started, err)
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
				synthesized, err := synthesizeWithMoonshot(topic, numberedMaterials.String())
				logModelStage(taskID, "综合资料", started, err)
				if err != nil {
					status = "failed"
					result = "综合失败，请稍后重试。"
				} else {
					result = synthesized
					warnings = citationWarnings(result, evidence)
				}
			} else {
				time.Sleep(5 * time.Second)
				result = "这是模拟稿件：关于 " + topic + " 的一篇文章。"
			}

			mu.Lock()
			run := runs[taskID]
			run.Status = status
			run.Result = result
			run.Outline = outline
			run.CitationWarnings = warnings
			if outline != "" {
				run.OutlineVersion = 1
			}
			runs[taskID] = run
			if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
				log.Printf("保存任务失败: %v", err)
			}
			mu.Unlock()
		}(id, intent, input.Topic, input.Source, references.String())

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(run)
		// fmt.Fprintln(w, input.Topic)
	})

	mux.HandleFunc("POST /api/runs/{id}/outline-revisions", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var input struct {
			Version  *int   `json:"outline_version"`
			Feedback string `json:"feedback"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Version == nil || strings.TrimSpace(input.Feedback) == "" {
			http.Error(w, "请填写提纲修改意见。", http.StatusBadRequest)
			return
		}
		mu.Lock()
		run, found := runs[id]
		mu.Unlock()
		if !found {
			http.Error(w, "找不到任务", http.StatusNotFound)
			return
		}
		if run.Status != "awaiting_outline_approval" || run.OutlineVersion != *input.Version {
			http.Error(w, "提纲状态或版本已变更，请刷新页面。", http.StatusConflict)
			return
		}
		started := time.Now()
		revision, err := reviseOutline(run.Topic, run.Outline, input.Feedback)
		logModelStage(id, "生成修订提纲", started, err)
		if err != nil {
			http.Error(w, "提纲修订失败，当前版本仍可使用。", http.StatusBadGateway)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		current := runs[id]
		if current.Status != "awaiting_outline_approval" || current.OutlineVersion != *input.Version {
			http.Error(w, "提纲状态或版本已变更，请刷新页面。", http.StatusConflict)
			return
		}
		if strings.Join(strings.Fields(revision.Outline), " ") == strings.Join(strings.Fields(current.Outline), " ") {
			http.Error(w, "提纲没有实质改动，请补充具体修改意见。", http.StatusUnprocessableEntity)
			return
		}
		updated := current
		history := append([]OutlineHistoryEntry(nil), current.OutlineHistory...)
		if len(history) == 0 && current.PreviousOutline != "" {
			history = append(history, OutlineHistoryEntry{Version: current.OutlineVersion - 1, Text: current.PreviousOutline})
		}
		updated.OutlineHistory = append(history, OutlineHistoryEntry{Version: current.OutlineVersion, Text: current.Outline})
		updated.PreviousOutline = current.Outline
		updated.Outline = revision.Outline
		updated.OutlineChanges = revision.Changes
		updated.OutlineVersion++
		runs[id] = updated
		if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
			runs[id] = current
			log.Printf("保存提纲修订失败: %v", err)
			http.Error(w, "保存修订失败，请重试。", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})

	startDraft := func(w http.ResponseWriter, r *http.Request, expectedStatus string) {
		id := r.PathValue("id")
		var input struct {
			Version *int `json:"outline_version"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Version == nil {
			http.Error(w, "请提供要确认的提纲版本。", http.StatusBadRequest)
			return
		}
		mu.Lock()
		run, found := runs[id]

		if !found {
			mu.Unlock()
			http.Error(w, "找不到任务", http.StatusNotFound)
			return
		}

		if run.Intent != "create" || run.Status != expectedStatus || run.OutlineVersion != *input.Version || strings.TrimSpace(run.Outline) == "" {
			mu.Unlock()
			http.Error(w, "任务状态或提纲版本已变更，请刷新页面。", http.StatusConflict)
			return
		}

		approved := run
		approved.Status = "running"
		approved.Result = ""
		runs[id] = approved

		if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
			runs[id] = run
			mu.Unlock()
			log.Printf("保存正文生成状态失败: %v", err)
			http.Error(w, "无法保存正文生成状态，请重试。", http.StatusInternalServerError)
			return
		}
		mu.Unlock()
		go func(taskID, topic, approvedOutline string) {
			started := time.Now()
			result, err := draftFromOutline(topic, approvedOutline)
			logModelStage(taskID, "生成正文", started, err)
			status := "completed"
			if err != nil {
				result = "正文生成失败，可以按已确认的提纲重试。"
				status = "failed"
			}

			mu.Lock()
			task := runs[taskID]
			task.Result = result
			task.Status = status
			runs[taskID] = task
			if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
				log.Printf("保存任务失败: %v", err)
			}
			mu.Unlock()
		}(id, run.Topic, run.Outline)

		w.WriteHeader(http.StatusAccepted)
	}
	mux.HandleFunc("POST /api/runs/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		startDraft(w, r, "awaiting_outline_approval")
	})
	mux.HandleFunc("POST /api/runs/{id}/retry-draft", func(w http.ResponseWriter, r *http.Request) {
		startDraft(w, r, "failed")
	})

	const addr = "127.0.0.1:8091"
	log.Printf("Listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
