package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/materials"
	"writing-workbench/internal/model"
	"writing-workbench/internal/ocr"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

func attachmentRequest(h http.Handler, owner, method, url string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, body)
	r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPartialOCRFailureReusesContentNotName(t *testing.T) {
	read := func(name string) []byte {
		b, e := os.ReadFile(filepath.Join("../../tests/fixtures/attachments", name))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	original, replacement := read("no-text.png"), new(bytes.Buffer)
	pixel := image.NewRGBA(image.Rect(0, 0, 2, 2))
	pixel.Set(0, 0, color.RGBA{R: 255, A: 255})
	if e := png.Encode(replacement, pixel); e != nil {
		t.Fatal(e)
	}
	shared := read("notes.png")
	calls := map[string]int{}
	client := ocr.New("test")
	client.HTTP = &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		if e := r.ParseMultipartForm(1 << 20); e != nil {
			return nil, e
		}
		name := r.MultipartForm.File["file"][0].Filename
		calls[name]++
		body := `{"page_count":1,"pages":[{"index":0,"text":"识别内容","finish_reason":"stop"}]}`
		if name == "b.png" && calls[name] == 1 {
			body = `{"error":{"message":"failed"}}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 2, model.Moonshot{},
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil },
		WithMaterials(materials.NewMemoryRepository(), client))
	upload := func(b []byte) *httptest.ResponseRecorder {
		var data bytes.Buffer
		form := multipart.NewWriter(&data)
		for i, name := range []string{"a.png", "b.png", "c.png"} {
			p, _ := form.CreateFormFile("files", name)
			v := shared
			if i == 1 {
				v = b
			}
			p.Write(v)
		}
		form.Close()
		return attachmentRequest(h, "alice", "POST", "/api/materials/parse?references=1&conversation_id=c1", &data, form.FormDataContentType())
	}
	if w := upload(original); w.Code != 422 {
		t.Fatal(w.Code, w.Body)
	}
	if calls["a.png"] != 1 || calls["b.png"] != 1 || calls["c.png"] != 0 {
		t.Fatal(calls)
	}
	if w := upload(replacement.Bytes()); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if calls["a.png"] != 1 || calls["b.png"] != 2 || calls["c.png"] != 0 {
		t.Fatal(calls)
	}
	// Identical bytes under a different name reuse the same recognition.
	if w := upload(replacement.Bytes()); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if calls["a.png"] != 1 || calls["b.png"] != 2 {
		t.Fatal(calls)
	}
}
func uploadReference(t *testing.T, h http.Handler, owner, name string, data []byte) string {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	p, e := form.CreateFormFile("files", name)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.Write(data); e != nil {
		t.Fatal(e)
	}
	form.Close()
	w := attachmentRequest(h, owner, "POST", "/api/materials/parse?references=1&conversation_id=c1", &body, form.FormDataContentType())
	if w.Code != 200 {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	var result struct {
		Materials []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"materials"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil || len(result.Materials) != 1 {
		t.Fatal("bad upload response", e)
	}
	if result.Materials[0].Text != "" {
		t.Fatal("extracted text sent to browser")
	}
	return result.Materials[0].ID
}

func TestPastedTextPartsPreserveWhitespace(t *testing.T) {
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 2, model.Moonshot{},
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	for _, part := range []string{strings.Repeat(" ", 65536), "\ufeff末段\n"} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		p, _ := form.CreateFormFile("files", "原文.txt")
		_, _ = io.WriteString(p, part)
		_ = form.Close()
		w := attachmentRequest(h, "alice", "POST", "/api/materials/parse?references=1&conversation_id=c1&text_part=1", &body, form.FormDataContentType())
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		var result struct {
			Materials []struct {
				ID string `json:"id"`
			} `json:"materials"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Materials) != 1 {
			t.Fatal("invalid response", err)
		}
		w = attachmentRequest(h, "alice", "GET", "/api/materials/text/"+result.Materials[0].ID+"?conversation_id=c1", nil, "")
		if w.Code != 200 || w.Body.String() != part {
			t.Fatalf("text part changed: status=%d length=%d want=%d", w.Code, w.Body.Len(), len(part))
		}
	}
}

func TestRestoredReferencesCountTowardFileSize(t *testing.T) {
	repo := materials.NewMemoryRepository()
	for i, size := range []int{20 << 20, 20 << 20, 10 << 20, 1} {
		id := fmt.Sprint(i)
		if err := repo.PutMaterial(context.Background(), materials.Reference{ID: id, Owner: "alice", Conversation: "c1", Format: "txt", Bytes: size, Text: "内容"}); err != nil {
			t.Fatal(err)
		}
	}
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 2, model.Moonshot{},
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil }, WithMaterials(repo, nil))
	data, _ := json.Marshal(writing.CreateRunInput{ConversationID: "c1", ClientMessageID: "size_test_0123456789", Topic: "综合资料", MaterialIDs: []string{"0", "1", "2", "3"}})
	w := attachmentRequest(h, "alice", "POST", "/api/runs", bytes.NewReader(data), "application/json")
	if w.Code != 413 || !strings.Contains(w.Body.String(), "50 MiB") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestAcceptedReferencesPersistWithRun(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test")
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Messages []model.ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		var out bytes.Buffer
		if strings.Contains(input.Messages[0].Content, "理解本轮消息并决定操作") {
			streamChunk(&out, `{"action":"chat","intent":"chat","need_search":false}`+"\n回答")
		} else {
			streamChunk(&out, "回答")
		}
		out.WriteString("data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(&out)}, nil
	})}
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 2, model.Moonshot{}.WithHTTPClient(client), nil,
		WithMaterials(db, nil), WithIncrementalSave(db.ApplyChanges))
	id := uploadReference(t, h, "alice", "notes.txt", []byte("材料"))
	run := runAttachmentTask(t, h, writing.CreateRunInput{ConversationID: "c1", ClientMessageID: "atomic_test_012345678", Topic: "材料说什么？", MaterialIDs: []string{id}})
	if run.Status != "completed" {
		t.Fatal(run.Status, run.Result)
	}
	ref, err := db.GetMaterial(context.Background(), "alice", "c1", id)
	if err != nil || !ref.Expires.IsZero() {
		t.Fatal("accepted material not retained", err)
	}
}
func runAttachmentTask(t *testing.T, h http.Handler, input writing.CreateRunInput) writing.Run {
	t.Helper()
	data, e := json.Marshal(input)
	if e != nil {
		t.Fatal(e)
	}
	w := attachmentRequest(h, "alice", "POST", "/api/runs", bytes.NewReader(data), "application/json")
	if w.Code != 202 {
		t.Fatalf("accept %d %s", w.Code, w.Body)
	}
	var receipt map[string]string
	if e = json.Unmarshal(w.Body.Bytes(), &receipt); e != nil {
		t.Fatal(e)
	}
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
		w = attachmentRequest(h, "alice", "GET", "/api/runs/"+receipt["run_id"], nil, "")
		var run writing.Run
		if e = json.Unmarshal(w.Body.Bytes(), &run); e != nil {
			t.Fatal(e)
		}
		if run.Status == "completed" || run.Status == "failed" {
			return run
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run did not finish")
	return writing.Run{}
}

func TestLongMaterialRoutingAndCoverage(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test")
	var catalog, summary, answer atomic.Int64
	markers := []string{"首事实甲", "中事实乙", "尾事实丙"}
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		var in struct {
			Messages []model.ChatMessage `json:"messages"`
			Stream   bool                `json:"stream"`
		}
		if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
			return nil, e
		}
		sys, body := in.Messages[0].Content, in.Messages[len(in.Messages)-1].Content
		var out bytes.Buffer
		switch {
		case strings.Contains(sys, "理解本轮消息并决定操作"):
			catalog.Add(1)
			if !strings.Contains(body, "material_catalog") {
				return nil, fmt.Errorf("long input was not routed to catalog")
			}
			for _, marker := range markers {
				if strings.Contains(body, marker) {
					return nil, fmt.Errorf("full text leaked into routing")
				}
			}
			if strings.Contains(body, "末段") {
				streamChunk(&out, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
			} else {
				streamChunk(&out, `{"action":"new_task","intent":"synthesize","need_search":false,"effective_request":"总结全文"}`+"\n")
			}
			out.WriteString("data: [DONE]\n\n")
		case strings.Contains(sys, "你在为后续写作整理材料"):
			summary.Add(1)
			var facts []string
			for _, marker := range markers {
				if strings.Contains(body, marker) {
					facts = append(facts, marker)
				}
			}
			text := strings.Join(facts, " ")
			if text == "" {
				text = "本批无目标事实"
			}
			fmt.Fprintf(&out, `{"choices":[{"message":{"content":%q}}]}`, text)
		default:
			answer.Add(1)
			var facts []string
			for _, marker := range markers {
				if strings.Contains(body, marker) || strings.Contains(sys, marker) {
					facts = append(facts, marker)
				}
			}
			streamChunk(&out, strings.Join(facts, "，"))
			out.WriteString("data: [DONE]\n\n")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(&out)}, nil
	})}
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}, "c2": {ID: "c2", OwnerID: "alice"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 3, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	text := markers[0] + strings.Repeat("填", 15000) + markers[1] + strings.Repeat("填", 15000) + markers[2]
	for i, topic := range []string{"末段的事实是什么？", "总结全文"} {
		cid := []string{"c1", "c2"}[i]
		run := runAttachmentTask(t, h, writing.CreateRunInput{ConversationID: cid, ClientMessageID: fmt.Sprintf("long_test_%016d", i), Topic: topic, Materials: []writing.Material{{Name: "长文.txt", Text: text}}})
		if run.Status != "completed" {
			t.Fatalf("%s: %s", run.Status, run.Result)
		}
		want := markers
		if i == 0 {
			want = markers[2:]
		}
		for _, marker := range want {
			if !strings.Contains(run.Result, marker) {
				t.Errorf("%s missing %s: %s", topic, marker, run.Result)
			}
		}
	}
	if catalog.Load() != 2 || summary.Load() < 2 || answer.Load() != 2 {
		t.Fatalf("calls catalog=%d summary=%d answer=%d", catalog.Load(), summary.Load(), answer.Load())
	}
	t.Logf("30k-character source: tail question and full summary passed, %d private batches", summary.Load())
}

func TestLargeReferenceOwnershipAndDeletion(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test")
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		var in struct {
			Messages []model.ChatMessage `json:"messages"`
		}
		if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
			return nil, e
		}
		var out bytes.Buffer
		if strings.Contains(in.Messages[0].Content, "理解本轮消息并决定操作") {
			streamChunk(&out, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
		} else if strings.Contains(in.Messages[len(in.Messages)-1].Content, "TAIL-FACT") {
			streamChunk(&out, "TAIL-FACT")
		} else {
			return nil, fmt.Errorf("tail missing")
		}
		out.WriteString("data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(&out)}, nil
	})}
	c := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}, "c2": {ID: "c2", OwnerID: "bob"}}
	h := NewConversationHandler(map[string]writing.Run{}, 1, c, 3, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
	data := []byte(strings.Repeat("a", 2<<20) + "\nTAIL-FACT")
	id := uploadReference(t, h, "alice", "large.txt", data)
	if again := uploadReference(t, h, "alice", "large.txt", data); again != id {
		t.Fatal("same content not reused")
	}
	if w := attachmentRequest(h, "bob", "GET", "/api/materials/text/"+id+"?conversation_id=c1", nil, ""); w.Code != 404 {
		t.Fatal("foreign reference exposed")
	}
	foreign := writing.CreateRunInput{ConversationID: "c2", ClientMessageID: "foreign_test_0123456", Topic: "末段是什么？", MaterialIDs: []string{id}}
	b, _ := json.Marshal(foreign)
	if w := attachmentRequest(h, "bob", "POST", "/api/runs", bytes.NewReader(b), "application/json"); w.Code != 404 {
		t.Fatal("foreign reference accepted", w.Code)
	}
	run := runAttachmentTask(t, h, writing.CreateRunInput{ConversationID: "c1", ClientMessageID: "large_test_01234567", Topic: "末段的事实是什么？", MaterialIDs: []string{id}})
	if run.Status != "completed" || !strings.Contains(run.Result, "TAIL-FACT") {
		t.Fatalf("large reference failed: %s %s", run.Status, run.Result)
	}
	if w := attachmentRequest(h, "alice", "DELETE", "/api/conversations/c1", nil, ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if w := attachmentRequest(h, "alice", "GET", "/api/materials/text/"+id+"?conversation_id=c1", nil, ""); w.Code != 404 {
		t.Fatal("deleted reference exposed")
	}
	t.Logf("processed %d bytes by reference", len(data))
}
