package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestQuickTaskValidation(t *testing.T) {
	if u, err := quickTask(writing.CreateRunInput{Topic: "普通问题"}); err != nil || u != nil {
		t.Fatal("ordinary chat must use the existing router")
	}
	for _, in := range []writing.CreateRunInput{
		{QuickKind: "edit", QuickOption: "新闻稿", Source: "原文"},
		{QuickKind: "edit", QuickOption: "自然润色", Topic: "没有原文"},
		{QuickKind: "summary", QuickOption: "逐份对比", Source: "一份材料"},
		{QuickKind: "summary", QuickOption: "核心要点", Source: "原文", RequestedWritingMode: "outline"},
		{QuickKind: "write", QuickOption: "新闻稿"},
		{QuickKind: "write", QuickOption: "通知", Topic: "放假", TargetRunID: "1"},
		{QuickOption: "自然润色", Source: "原文"},
	} {
		if _, err := quickTask(in); err == nil {
			t.Errorf("unexpected acceptance: %+v", in)
		}
	}
}

func TestQuickTasksThroughRunAPI(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test")
	files := []writing.Material{{Name: "甲.txt", Text: "主文件内容"}, {Name: "乙.txt", Text: "参考内容"}}
	for i, tc := range []struct {
		in                          writing.CreateRunInput
		intent, instruction, source string
	}{
		{writing.CreateRunInput{QuickKind: "write", QuickOption: "新闻稿", Topic: "改写活动介绍", RequestedWritingMode: "direct", Source: "活动在周日举行"}, "create", "导语", "活动在周日举行"},
		{writing.CreateRunInput{QuickKind: "edit", QuickOption: "只改错别字", Source: "总结这篇文章", Materials: files}, "rewrite", "只修正确定的错别字", "总结这篇文章"},
		{writing.CreateRunInput{QuickKind: "edit", QuickOption: "精简篇幅", Materials: files}, "rewrite", "删除重复", "主文件内容"},
		{writing.CreateRunInput{QuickKind: "summary", QuickOption: "逐份对比", Materials: files}, "synthesize", "分栏比较", ""},
		{writing.CreateRunInput{QuickKind: "summary", QuickOption: "行动清单", Source: "周二交付"}, "synthesize", "负责人", "周二交付"},
	} {
		t.Run(tc.in.QuickOption, func(t *testing.T) {
			var calls atomic.Int32
			client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				if !bytes.Contains(body, []byte(tc.instruction)) || !bytes.Contains(body, []byte(tc.source)) || (len(tc.in.Materials) > 0 && !bytes.Contains(body, []byte("参考内容"))) {
					t.Errorf("generation prompt lacks task or material: %s", body)
				}
				var out bytes.Buffer
				streamChunk(&out, "测试输出")
				out.WriteString("data: [DONE]\n\n")
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(&out)}, nil
			})}
			h := NewConversationHandler(map[string]writing.Run{}, 1, map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}, 2, model.Moonshot{}.WithHTTPClient(client),
				func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
			in := tc.in
			in.ConversationID = "c1"
			in.ClientMessageID = fmt.Sprintf("quick_task_%016d", i)
			invalid := in
			invalid.QuickOption = "未定义选项"
			body, _ := json.Marshal(invalid)
			if w := attachmentRequest(h, "alice", "POST", "/api/runs", bytes.NewReader(body), "application/json"); w.Code != 422 {
				t.Fatalf("invalid option accepted: %d", w.Code)
			}
			run := runAttachmentTask(t, h, in)
			if calls.Load() != 1 || run.Status != "completed" || run.Intent != tc.intent || !strings.Contains(run.Requirements(), tc.instruction) || run.Source != tc.source {
				t.Fatalf("calls=%d run=%+v", calls.Load(), run)
			}
			if tc.intent == "create" && (run.Genre != "press_release" || run.WritingMode != "direct") {
				t.Fatal("lost genre or writing mode")
			}
			if run.RequestInput == nil || run.RequestInput.QuickOption != in.QuickOption || run.RequestInput.Topic != in.Topic {
				t.Fatal("lost original task for retry")
			}
		})
	}
}
