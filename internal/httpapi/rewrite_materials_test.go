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

func TestRewriteMaterialRoles(t *testing.T) {
	const assigned = `{"base_material":1,"reference_materials":[2],"clarification":""}`
	const independent = `{"base_material":0,"reference_materials":[2],"clarification":""}`
	const classified = `{"intent":"rewrite","base_material":1,"reference_materials":[2],"clarification":""}`
	for _, tc := range []struct {
		name, topic, source, roleReply, classifyReply, wantSource string
		status, roleHTTP, wantRoles, wantClassify                 int
		noMaterials, wantReference, emptyBase                     bool
	}{
		{name: "rule rewrite with attachments", topic: "润色文件一，参考文件二", roleReply: assigned, wantSource: "底稿内容", status: 201, wantRoles: 1, wantReference: true},
		{name: "independent source remains base", topic: "润色这段原文，参考文件二", source: "独立原文", roleReply: independent, wantSource: "独立原文", status: 201, wantRoles: 1, wantReference: true},
		{name: "explicit attachment overrides source", topic: "润色文件一，参考文件二", source: "独立原文", roleReply: assigned, wantSource: "底稿内容", status: 201, wantRoles: 1, wantReference: true},
		{name: "Kimi already resolved roles", topic: "把文件一调成聊天的语气，参考文件二", classifyReply: classified, wantSource: "底稿内容", status: 201, wantClassify: 1, wantReference: true},
		{name: "no attachments", topic: "润色这段原文", source: "独立原文", wantSource: "独立原文", status: 201, noMaterials: true},
		{name: "missing source and attachments", topic: "润色这段原文", status: 422, noMaterials: true},
		{name: "ambiguous attachments", topic: "润色一下", roleReply: `{"base_material":0,"reference_materials":[],"clarification":"哪份是底稿？"}`, status: 422, wantRoles: 1},
		{name: "missing base without question", topic: "润色一下", roleReply: `{"base_material":0,"reference_materials":[],"clarification":""}`, status: 422, wantRoles: 1},
		{name: "Kimi rewrite needs clarification", topic: "把文件一调成聊天的语气", classifyReply: `{"intent":"rewrite","base_material":0,"reference_materials":[],"clarification":"哪份是底稿？"}`, status: 422, wantClassify: 1},
		{name: "invalid base", topic: "润色文件一", roleReply: `{"base_material":3,"reference_materials":[],"clarification":""}`, status: 502, wantRoles: 1},
		{name: "invalid reference", topic: "润色文件一", roleReply: `{"base_material":1,"reference_materials":[3],"clarification":""}`, status: 502, wantRoles: 1},
		{name: "base also reference", topic: "润色文件一", roleReply: `{"base_material":1,"reference_materials":[1],"clarification":""}`, status: 502, wantRoles: 1},
		{name: "malformed role response", topic: "润色文件一", roleReply: `not JSON`, status: 502, wantRoles: 1},
		{name: "incomplete role response", topic: "润色文件一", roleReply: `{}`, status: 502, wantRoles: 1},
		{name: "role API failure", topic: "润色文件一", roleHTTP: 503, status: 502, wantRoles: 1},
		{name: "empty attachment base", topic: "润色文件一", roleReply: assigned, emptyBase: true, status: 422, wantRoles: 1},
		{name: "unselected attachments excluded", topic: "润色文件一", roleReply: `{"base_material":1,"reference_materials":[],"clarification":""}`, wantSource: "底稿内容", status: 201, wantRoles: 1},
		{name: "role response cannot change intent", topic: "润色文件一", roleReply: `{"intent":"create","base_material":1,"reference_materials":[],"clarification":""}`, wantSource: "底稿内容", status: 201, wantRoles: 1},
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
				content, status := "改写后的正文", 200
				system := request.Messages[0].Content
				if strings.Contains(system, "改写附件角色解析器") {
					content = tc.roleReply
					if tc.roleHTTP != 0 {
						status = tc.roleHTTP
					}
				} else if strings.Contains(system, "意图分类器") {
					content = tc.classifyReply
				}
				payload, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
			})
			defer func() { http.DefaultTransport = previous }()
			saved := make(chan writing.Run, 1)
			handler := NewHandler(make(map[string]writing.Run), 1, model.Moonshot{}, func(runs map[string]writing.Run, _ int) error { saved <- runs["1"]; return nil })
			input := writing.CreateRunInput{Topic: tc.topic, Source: tc.source}
			if !tc.noMaterials {
				input.Materials = []writing.Material{{Name: "底稿.txt", Text: "底稿内容"}, {Name: "参考.txt", Text: "参考内容"}}
				if tc.emptyBase {
					input.Materials[0].Text = "  "
				}
			}
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(string(body))))
			if response.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", response.Code, tc.status, response.Body)
			}
			wantGeneration := 0
			if tc.status == 201 {
				wantGeneration = 1
				select {
				case run := <-saved:
					if run.Intent != "rewrite" || run.Topic != tc.topic || run.Source != tc.wantSource || run.Status != "completed" {
						t.Fatalf("unexpected saved run: %+v", run)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("generation did not finish")
				}
			} else {
				select {
				case <-saved:
					t.Fatal("rejected request was saved")
				default:
				}
			}
			close(requests)
			roleCalls, classifyCalls, generationCalls := 0, 0, 0
			for messages := range requests {
				system, user := messages[0].Content, messages[1].Content
				if strings.Contains(system, "改写附件角色解析器") || strings.Contains(system, "意图分类器") {
					if strings.Contains(system, "改写附件角色解析器") {
						roleCalls++
					} else {
						classifyCalls++
					}
					var data struct {
						Request   string   `json:"request"`
						HasSource bool     `json:"has_source"`
						Materials []string `json:"materials"`
					}
					if err := json.Unmarshal([]byte(user), &data); err != nil {
						t.Fatal(err)
					}
					if data.Request != tc.topic || data.HasSource != (tc.source != "") || len(data.Materials) != 2 || data.Materials[0] != "[1] 底稿.txt" || data.Materials[1] != "[2] 参考.txt" {
						t.Fatalf("role/classification input: %s", user)
					}
				} else {
					generationCalls++
					if !strings.Contains(user, "改写要求："+tc.topic) || !strings.Contains(user, "原文：\n"+tc.wantSource) || strings.Contains(user, "参考内容") != tc.wantReference {
						t.Fatalf("wrong generation inputs: %s", user)
					}
				}
			}
			if roleCalls != tc.wantRoles || classifyCalls != tc.wantClassify || generationCalls != wantGeneration {
				t.Fatalf("calls roles/classify/generate=%d/%d/%d, want %d/%d/%d", roleCalls, classifyCalls, generationCalls, tc.wantRoles, tc.wantClassify, wantGeneration)
			}
		})
	}
}
