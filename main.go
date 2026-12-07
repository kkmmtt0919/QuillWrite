package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	// "fallback"
)

type Route struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Result string `json:"result"`
	Topic  string `json:"topic"`
	Intent string `json:"intent"`
	Source string `json:"source,omitempty"`
}

type CreateRunInput struct {
	Topic  string `json:"topic"`
	Source string `json:"source"`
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
		return "rewrite",nil
	}
	return "unclear",nil
}

func main() {
	runs := map[string]Route{
		"1": {ID: "1", Status: "running", Result: "", Topic: "topic1"},
		"2": {ID: "2", Status: "completed", Result: "success", Topic: "topic2"},
		"3": {ID: "3", Status: "failed", Result: "error", Topic: "topic3"},
	}
	nextID := 4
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

		intent ,err:= resolveIntent(input.Topic, classifyWithMoonshot)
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
			ID:     id,
			Status: "running",
			Result: "",
			Topic:  input.Topic,
			Intent: intent,
			Source: input.Source,
		}

		runs[id] = run
		mu.Unlock()

		go func(taskID, intent, topic, source string) {
			var result string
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
			} else {
				time.Sleep(5 * time.Second)
				result = "这是模拟稿件：关于 " + topic + " 的一篇文章。"
			}

			mu.Lock()
			run := runs[taskID]
			run.Status = status
			run.Result = result
			runs[taskID] = run
			mu.Unlock()
		}(id, intent, input.Topic, input.Source)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(run)
		// fmt.Fprintln(w, input.Topic)
	})

	const addr = "127.0.0.1:8091"
	log.Printf("Listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
