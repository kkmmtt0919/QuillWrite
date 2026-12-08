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
	ID        string     `json:"id"`
	Status    string     `json:"status"`
	Result    string     `json:"result"`
	Topic     string     `json:"topic"`
	Intent    string     `json:"intent"`
	Source    string     `json:"source,omitempty"`
	Outline   string     `json:"outline,omitempty"`
	Materials []Material `json:"materials,omitempty"`
}

type CreateRunInput struct {
	Topic     string     `json:"topic"`
	Source    string     `json:"source"`
	Materials []Material `json:"materials,omitempty"`
}

func detectIntent(input string) string {
	if strings.Contains(input, "整理") && strings.Contains(input, "措辞") {
		return "rewrite"
	}
	if strings.Contains(input, "整理") || strings.Contains(input, "综合") {
		return "synthesize"
	}
	if strings.Contains(input, "润色") || strings.Contains(input, "改写") || strings.Contains(input, "改得更") {
		return "rewrite"
	}
	if strings.Contains(input, "写") {
		return "create"
	}
	return "unclear"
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

		intent, err := resolveIntent(input.Topic, classifyWithMoonshot)
		if err != nil {
			log.Printf("意图识别失败: %v", err)
			http.Error(w, "意图识别服务暂时不可用", http.StatusBadGateway)
			return
		}
		if intent == "unclear" {
			http.Error(w, "你想写一篇新文章、润色原文，还是综合几份资料？", http.StatusUnprocessableEntity)
			return
		}
		if intent == "rewrite" && strings.TrimSpace(input.Source) == "" {
			http.Error(w, "请提供原文内容", http.StatusUnprocessableEntity)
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
		}

		runs[id] = run
		mu.Unlock()

		go func(taskID, intent, topic, source string) {
			var result, outline string
			status := "completed"

			if intent == "rewrite" {
				started := time.Now()
				rewritten, err := rewriteWithMoonshot(topic, source)
				log.Printf("任务 %s：Moonshot 调用耗时 %s", taskID, time.Since(started).Round(time.Millisecond))
				if err != nil {
					log.Printf("任务 %s 改写失败: %v", taskID, err)
					status = "failed"
					result = "改写失败，请稍后重试。"
				} else {
					result = rewritten
				}
			} else if intent == "create" {
				outline = fmt.Sprintf("主题：%s\n\n1. 背景和问题\n2. 核心观点和例子\n3. 总结与建议", topic)
				status = "awaiting_outline_approval"
			} else if intent == "synthesize" {
				var numberedMaterials string
				for i, material := range input.Materials {
					numberedMaterials += fmt.Sprintf("[%d] %s\n%s\n\n", i+1, material.Name, material.Text)
				}
				started := time.Now()
				synthesized, err := synthesizeWithMoonshot(topic, numberedMaterials)
				log.Printf("任务 %s：Moonshot 调用耗时 %s", taskID, time.Since(started).Round(time.Millisecond))
				if err != nil {
					log.Printf("任务 %s 综合失败: %v", taskID, err)
					status = "failed"
					result = "综合失败，请稍后重试。"
				} else {
					result = synthesized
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
			runs[taskID] = run
			if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
				log.Printf("保存任务失败: %v", err)
			}
			mu.Unlock()
		}(id, intent, input.Topic, input.Source)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(run)
		// fmt.Fprintln(w, input.Topic)
	})

	mux.HandleFunc("POST /api/runs/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		mu.Lock()
		run, found := runs[id]
		if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
			log.Printf("保存任务失败: %v", err)
		}

		if !found {
			mu.Unlock()
			http.Error(w, "找不到任务", http.StatusNotFound)
			return
		}

		if run.Status != "awaiting_outline_approval" {
			mu.Unlock()
			http.Error(w, "这份提纲当前不能确认", http.StatusConflict)
			return
		}

		run.Status = "running"
		runs[id] = run

		if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
			log.Printf("保存任务失败: %v", err)
		}
		mu.Unlock()
		go func(taskID, approvedOutline string) {
			time.Sleep(15 * time.Second) // 模拟生成，让你能看到 running
			result := "这是根据已确认提纲生成的模拟正文：\n\n" + approvedOutline

			mu.Lock()
			task := runs[taskID]
			task.Result = result
			task.Status = "completed"
			runs[taskID] = task
			if err := saveSnapshot(RunSnapshot{Runs: runs, NextID: nextID}); err != nil {
				log.Printf("保存任务失败: %v", err)
			}
			mu.Unlock()
		}(id, run.Outline)

		w.WriteHeader(http.StatusAccepted)
		// 你来写：检查任务、更新状态、启动模拟正文。
	})

	const addr = "127.0.0.1:8091"
	log.Printf("Listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
