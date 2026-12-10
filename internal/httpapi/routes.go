package httpapi

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	intentrules "writing-workbench/internal/intent"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func NewHandler(runs map[string]writing.Run, nextID int, moonshot model.Moonshot, save func(map[string]writing.Run, int) error) http.Handler {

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
		var input writing.CreateRunInput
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
		intent, err := intentrules.Resolve(input.Topic, func(classificationInput string) (string, error) {
			classificationSource = "Kimi"
			var classifyErr error
			names := make([]string, 0, len(input.Materials))
			for _, material := range input.Materials {
				names = append(names, material.Name)
			}
			decision, classifyErr = moonshot.Classify(classificationInput, strings.TrimSpace(input.Source) != "", names)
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
		var evidence []writing.EvidenceParagraph
		if intent == "synthesize" {
			evidence = writing.CollectEvidence(input.Materials)
		}
		if intent == "synthesize" && len(evidence) == 0 {
			http.Error(w, "请上传要综合的材料。", http.StatusUnprocessableEntity)
			return
		}

		mu.Lock()

		id := strconv.Itoa(nextID)
		nextID++
		run := writing.Run{
			ID:        id,
			Status:    "running",
			Result:    "",
			Topic:     input.Topic,
			Intent:    intent,
			Source:    input.Source,
			Materials: input.Materials,
			Evidence:  evidence,
		}

		if intent == "create" {
			run.Genre, run.TargetWords, run.WritingMode = intentrules.CreateOptions(input.Topic)
		}
		runs[id] = run
		mu.Unlock()
		log.Printf("任务 %s | 意图识别 | 来源=%s | 意图=%s | 耗时=%s | 成功", id, classificationSource, intent, classificationElapsed)

		go func(task writing.Run, referenceText string) {
			generated := writing.GenerateInitial(task, referenceText, moonshot)
			mu.Lock()
			runs[task.ID] = generated
			if err := save(runs, nextID); err != nil {
				log.Printf("保存任务失败: %v", err)
			}
			mu.Unlock()
		}(run, references.String())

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
		revision, err := moonshot.ReviseOutline(run.Topic, run.Outline, input.Feedback, run.Genre, run.TargetWords)
		writing.LogModelStage(id, "生成修订提纲", started, err)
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
		history := append([]writing.OutlineHistoryEntry(nil), current.OutlineHistory...)
		if len(history) == 0 && current.PreviousOutline != "" {
			history = append(history, writing.OutlineHistoryEntry{Version: current.OutlineVersion - 1, Text: current.PreviousOutline})
		}
		updated.OutlineHistory = append(history, writing.OutlineHistoryEntry{Version: current.OutlineVersion, Text: current.Outline})
		updated.PreviousOutline = current.Outline
		updated.Outline = revision.Outline
		updated.OutlineChanges = revision.Changes
		updated.OutlineVersion++
		runs[id] = updated
		if err := save(runs, nextID); err != nil {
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

		if err := save(runs, nextID); err != nil {
			runs[id] = run
			mu.Unlock()
			log.Printf("保存正文生成状态失败: %v", err)
			http.Error(w, "无法保存正文生成状态，请重试。", http.StatusInternalServerError)
			return
		}
		mu.Unlock()
		go func(task writing.Run) {
			generated := writing.GenerateDraft(task, moonshot)
			mu.Lock()
			runs[task.ID] = generated
			if err := save(runs, nextID); err != nil {
				log.Printf("保存任务失败: %v", err)
			}
			mu.Unlock()
		}(approved)

		w.WriteHeader(http.StatusAccepted)
	}
	mux.HandleFunc("POST /api/runs/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		startDraft(w, r, "awaiting_outline_approval")
	})
	mux.HandleFunc("POST /api/runs/{id}/retry-draft", func(w http.ResponseWriter, r *http.Request) {
		startDraft(w, r, "failed")
	})

	return mux
}
