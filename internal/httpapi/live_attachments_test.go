package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/ocr"
	"writing-workbench/internal/writing"
)

func loadLiveKeys(t *testing.T) {
	t.Helper()
	env, e := os.ReadFile("../../.env")
	if e != nil && os.Getenv("MOONSHOT_API_KEY") == "" {
		t.Fatal("missing configuration")
	}
	for _, key := range []string{"DEEPSEEK_API_KEY", "MOONSHOT_API_KEY"} {
		if os.Getenv(key) != "" {
			continue
		}
		for _, line := range strings.Split(string(env), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok && k == key {
				t.Setenv(key, strings.Trim(strings.TrimSpace(v), "\"'"))
				break
			}
		}
		if os.Getenv(key) == "" {
			t.Fatalf("missing %s", key)
		}
	}
}

// This opt-in test sends only the synthetic fixtures to the configured APIs.
func TestLiveMixedReport(t *testing.T) {
	if os.Getenv("QUILLWRITE_LIVE_TEST") != "1" {
		t.Skip("live API test requires opt-in")
	}
	loadLiveKeys(t)
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "test"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 2, model.Moonshot{},
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil },
		WithMaterials(nil, ocr.New(os.Getenv("DEEPSEEK_API_KEY"))))
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, name := range []string{"plan.pptx", "sales.xlsx", "notes.png"} {
		data, e := os.ReadFile(filepath.Join("../../tests/fixtures/attachments", name))
		if e != nil {
			t.Fatal(e)
		}
		part, e := form.CreateFormFile("files", name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = part.Write(data); e != nil {
			t.Fatal(e)
		}
	}
	form.Close()
	request := func(method, path string, data *bytes.Buffer, ctype string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, data)
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "test"}))
		if ctype != "" {
			r.Header.Set("Content-Type", ctype)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	start := time.Now()
	w := request("POST", "/api/materials/parse?references=1&conversation_id=c1", &body, form.FormDataContentType())
	t.Logf("parse_ms=%d", time.Since(start).Milliseconds())
	if w.Code != 200 {
		t.Fatalf("parse %d: %s", w.Code, w.Body)
	}
	var parsed struct {
		Materials []struct {
			ID string `json:"id"`
		} `json:"materials"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &parsed); e != nil || len(parsed.Materials) != 3 {
		t.Fatal("invalid reference response")
	}
	ids := []string{}
	for _, m := range parsed.Materials {
		ids = append(ids, m.ID)
	}
	payload, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c1", ClientMessageID: "live_test_0123456789", Topic: "综合这些材料，直接写一段汇报稿。", MaterialIDs: ids, RequestedWritingMode: "direct"})
	start = time.Now()
	w = request("POST", "/api/runs", bytes.NewBuffer(payload), "application/json")
	if w.Code != 202 {
		t.Fatalf("accept %d: %s", w.Code, w.Body)
	}
	var receipt map[string]string
	if e := json.Unmarshal(w.Body.Bytes(), &receipt); e != nil {
		t.Fatal(e)
	}
	for time.Since(start) < 4*time.Minute {
		w = request("GET", fmt.Sprintf("/api/runs/%s", receipt["run_id"]), bytes.NewBuffer(nil), "")
		var run writing.Run
		if e := json.Unmarshal(w.Body.Bytes(), &run); e != nil {
			t.Fatal(e)
		}
		if run.Status == "failed" {
			t.Fatalf("generation failed: %s", run.Result)
		}
		if run.Status == "completed" {
			t.Logf("generation_ms=%d synthetic_report=%s", time.Since(start).Milliseconds(), run.Result)
			for _, fact := range []string{"下月", "12.5", "试点", "推广"} {
				if !strings.Contains(run.Result, fact) {
					t.Errorf("missing fact %q", fact)
				}
			}
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("generation timed out")
}

func TestLiveLongMaterial(t *testing.T) {
	if os.Getenv("QUILLWRITE_LIVE_TEST") != "1" {
		t.Skip("live API test requires opt-in")
	}
	loadLiveKeys(t)
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 2, model.Moonshot{},
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	padding := strings.Repeat("本段为项目过程记录，内容包括讨论和沟通，相关事项按既定流程推进。\n\n", 469)
	text := "项目启动日为4月3日。\n\n" + padding + "项目预算为12.5万元。\n\n" + padding + "项目验收日期为9月18日。"
	id := uploadReference(t, h, "alice", "长材料.txt", []byte(text))
	for i, tc := range []struct {
		topic string
		facts []string
	}{
		{"材料末段的项目验收日期是什么？", []string{"9月18日"}},
		{"总结全文，列出项目启动日、预算和验收日期。", []string{"4月3日", "12.5", "9月18日"}},
	} {
		start := time.Now()
		payload, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c1", ClientMessageID: fmt.Sprintf("live_long_test_%016d", i), Topic: tc.topic, MaterialIDs: []string{id}})
		w := attachmentRequest(h, "alice", "POST", "/api/runs", bytes.NewReader(payload), "application/json")
		if w.Code != 202 {
			t.Fatalf("accept: %d %s", w.Code, w.Body)
		}
		var receipt map[string]string
		if e := json.Unmarshal(w.Body.Bytes(), &receipt); e != nil {
			t.Fatal(e)
		}
		var run writing.Run
		for time.Since(start) < 12*time.Minute {
			w = attachmentRequest(h, "alice", "GET", "/api/runs/"+receipt["run_id"], nil, "")
			if e := json.Unmarshal(w.Body.Bytes(), &run); e != nil {
				t.Fatal(e)
			}
			if run.Status == "completed" || run.Status == "failed" {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if run.Status != "completed" {
			t.Fatalf("long task %s: %s", run.Status, run.Result)
		}
		t.Logf("characters=%d elapsed_ms=%d synthetic_answer=%s", len([]rune(text)), time.Since(start).Milliseconds(), run.Result)
		for _, fact := range tc.facts {
			if !strings.Contains(run.Result, fact) {
				t.Errorf("missing %s", fact)
			}
		}
	}
}

func TestLiveSpreadsheetQuestions(t *testing.T) {
	if os.Getenv("QUILLWRITE_LIVE_TEST") != "1" {
		t.Skip("live API test requires opt-in")
	}
	loadLiveKeys(t)
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 2, model.Moonshot{},
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	for i, name := range []string{"sales.xls", "sales.xlsx"} {
		data, err := os.ReadFile(filepath.Join("../../tests/fixtures/attachments", name))
		if err != nil {
			t.Fatal(err)
		}
		id := uploadReference(t, h, "alice", name, data)
		payload, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c1", ClientMessageID: fmt.Sprintf("live_sheet_test_%016d", i), NewTask: true,
			Topic: "分别列出华东和华西的设备金额（万元），并列出华东编号、比例、日期、差额、缺失公式和隐藏表处理情况。", MaterialIDs: []string{id}})
		start := time.Now()
		w := attachmentRequest(h, "alice", "POST", "/api/runs", bytes.NewReader(payload), "application/json")
		if w.Code != 202 {
			t.Fatal(w.Code, w.Body)
		}
		var receipt map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil {
			t.Fatal(err)
		}
		var run writing.Run
		for time.Since(start) < 4*time.Minute {
			w = attachmentRequest(h, "alice", "GET", "/api/runs/"+receipt["run_id"], nil, "")
			if err := json.Unmarshal(w.Body.Bytes(), &run); err != nil {
				t.Fatal(err)
			}
			if run.Status == "completed" || run.Status == "failed" {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Logf("file=%s elapsed_ms=%d status=%s synthetic_answer=%s", name, time.Since(start).Milliseconds(), run.Status, run.Result)
		if run.Status != "completed" {
			t.Fatal("spreadsheet answer did not complete")
		}
		for _, fact := range []string{"华东", "华西", "12.5", "18.8", "00123", "25%", "2026-12-18", "-3"} {
			if !strings.Contains(run.Result, fact) {
				t.Errorf("%s missing %s", name, fact)
			}
		}
	}
}
