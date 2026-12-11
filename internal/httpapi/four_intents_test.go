package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestFourIntentRequests(t *testing.T) {
	for _, tc := range []struct {
		name, topic, source, intent string
		materials                   []writing.Material
		status, wantClassify        int
	}{
		{name: "greeting", topic: "你好", intent: "chat", status: 201},
		{name: "writing advice", topic: "如何润色这篇文章", intent: "chat", status: 201, wantClassify: 1},
		{name: "source extraction", topic: "提取这篇文章的核心观点", source: "第一点。\n\n第二点。", intent: "synthesize", status: 201},
		{name: "single attachment extraction", topic: "提取文件一的核心观点", materials: []writing.Material{{Name: "观点.txt", Text: "原始观点。"}}, intent: "synthesize", status: 201},
		{name: "multiple materials and source", topic: "综合两份报告", source: "独立来源。", materials: []writing.Material{{Name: "一.txt", Text: "第一份。"}, {Name: "二.txt", Text: "第二份。"}}, intent: "synthesize", status: 201},
		{name: "source summary", topic: "总结这段原文", source: "总结依据。", intent: "synthesize", status: 201},
		{name: "polish", topic: "润色这段原文", source: "改写依据。", intent: "rewrite", status: 201},
		{name: "shorten", topic: "缩写这段原文", source: "改写依据。", intent: "rewrite", status: 201},
		{name: "expand", topic: "扩写这段原文", source: "改写依据。", intent: "rewrite", status: 201},
		{name: "missing rewrite source", topic: "帮我润色一下", intent: "rewrite", status: 422},
		{name: "missing extraction source", topic: "提取这篇文章的观点", intent: "synthesize", status: 422},
		{name: "ambiguous request", topic: "帮我处理一下", intent: "unclear", status: 422, wantClassify: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MOONSHOT_API_KEY", "test-only")
			type message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}
			requests := make(chan []message, 4)
			previous := http.DefaultTransport
			http.DefaultTransport = voiceTestTransport(func(r *http.Request) (*http.Response, error) {
				var request struct {
					Messages []message `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					return nil, err
				}
				requests <- request.Messages
				content := "模型回复 [1.1]"
				if strings.Contains(request.Messages[0].Content, "意图分类器") {
					clarification := ""
					if tc.intent == "unclear" {
						clarification = "请说明你希望如何处理。"
					}
					data, _ := json.Marshal(model.IntentDecision{Intent: tc.intent, Clarification: clarification, ReferenceMaterials: []int{}})
					content = string(data)
				}
				payload, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
			})
			defer func() { http.DefaultTransport = previous }()
			saved := make(chan writing.Run, 1)
			handler := NewHandler(make(map[string]writing.Run), 1, model.Moonshot{}, func(runs map[string]writing.Run, _ int) error { saved <- runs["1"]; return nil })
			input := writing.CreateRunInput{Topic: tc.topic, Source: tc.source, Materials: tc.materials}
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(string(body))))
			if response.Code != tc.status {
				t.Fatalf("status=%d: %s", response.Code, response.Body)
			}
			var run writing.Run
			if tc.status == 201 {
				select {
				case run = <-saved:
				case <-time.After(3 * time.Second):
					t.Fatal("generation not finished")
				}
				if run.Status != "completed" || run.Intent != tc.intent || run.Topic != tc.topic || run.Source != tc.source || run.Outline != "" {
					t.Fatalf("unexpected run: %+v", run)
				}
				if tc.intent == "synthesize" {
					materials := append([]writing.Material(nil), tc.materials...)
					if tc.source != "" {
						materials = append(materials, writing.Material{Name: "独立原文", Text: tc.source})
					}
					expected := writing.CollectEvidence(materials)
					if len(run.Evidence) != len(expected) {
						t.Fatalf("evidence=%+v", run.Evidence)
					}
					for i, p := range expected {
						if run.Evidence[i] != p {
							t.Fatalf("wrong evidence: %+v", run.Evidence)
						}
					}
				}
			} else {
				select {
				case <-saved:
					t.Fatal("rejected request was saved")
				default:
				}
			}
			close(requests)
			classifyCalls, generationCalls := 0, 0
			for messages := range requests {
				if len(messages) != 2 {
					t.Fatalf("history unexpectedly sent: %+v", messages)
				}
				system, user := messages[0].Content, messages[1].Content
				if strings.Contains(system, "意图分类器") {
					classifyCalls++
					continue
				}
				generationCalls++
				switch tc.intent {
				case "chat":
					if user != tc.topic || !strings.Contains(system, "普通问答") {
						t.Fatalf("chat request=%+v", messages)
					}
				case "rewrite":
					if !strings.Contains(user, tc.topic) || !strings.Contains(user, tc.source) {
						t.Fatalf("rewrite request=%s", user)
					}
				case "synthesize":
					if !strings.Contains(system, "要点列表") || !strings.Contains(system, "综合成稿时才写综合稿") {
						t.Fatalf("operation instruction missing: %s", system)
					}
					for _, part := range run.Evidence {
						if !strings.Contains(user, "["+part.ID+"] "+part.Name+"\n"+part.Text) {
							t.Fatalf("missing evidence %s: %s", part.ID, user)
						}
					}
				}
			}
			wantGeneration := 0
			if tc.status == 201 {
				wantGeneration = 1
			}
			if classifyCalls != tc.wantClassify || generationCalls != wantGeneration {
				t.Fatalf("classify/generate=%d/%d", classifyCalls, generationCalls)
			}
		})
	}
}
