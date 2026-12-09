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

	"writing-workbench/internal/intent"
	"writing-workbench/internal/model"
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

func logModelStage(taskID, stage string, started time.Time, err error) {
	elapsed := time.Since(started).Round(time.Millisecond)
	if err != nil {
		log.Printf("任务 %s | %s | 耗时=%s | 失败: %v", taskID, stage, elapsed, err)
		return
	}
	log.Printf("任务 %s | %s | 耗时=%s | 成功", taskID, stage, elapsed)
}

func main() {
	moonshot := model.Moonshot{}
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
		var decision model.IntentDecision
		classificationStarted := time.Now()
		classificationSource := "规则"
		intent, err := intent.Resolve(input.Topic, func(string) (string, error) {
			classificationSource = "Kimi"
			var classifyErr error
			names := make([]string, 0, len(input.Materials))
			for _, material := range input.Materials {
				names = append(names, material.Name)
			}
			decision, classifyErr = moonshot.Classify(input.Topic, strings.TrimSpace(input.Source) != "", names)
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
				rewritten, err := moonshot.Rewrite(topic, source, referenceText)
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
				outline, err = moonshot.GenerateOutline(topic)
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
				synthesized, err := moonshot.Synthesize(topic, numberedMaterials.String())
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
		revision, err := moonshot.ReviseOutline(run.Topic, run.Outline, input.Feedback)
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
			result, err := moonshot.DraftFromOutline(topic, approvedOutline)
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
