package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

type membershipTransport func(*http.Request) (*http.Response, error)

func (f membershipTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestMembershipWorkbench(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	t.Setenv("QUILLWRITE_TEXT_STREAMS", "all")
	dir := t.TempDir()
	accounts, e := auth.Open(filepath.Join(dir, "auth.json"))
	if e != nil {
		t.Fatal(e)
	}
	db, e := store.OpenSQLite(filepath.Join(dir, "test.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var calls atomic.Int64
	fake := &http.Client{Transport: membershipTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host != "api.moonshot.cn" {
			return nil, fmt.Errorf("unexpected host")
		}
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"甲乙丙丁戊己\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"total_tokens\":42}}\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var searches atomic.Int64
	web := webresearch.NewClient("")
	web.HTTP = &http.Client{Transport: membershipTransport(func(*http.Request) (*http.Response, error) {
		searches.Add(1)
		return nil, fmt.Errorf("unexpected search")
	})}
	h := NewConversationHandler(map[string]writing.Run{}, 1, map[string]writing.Conversation{}, 1, model.Moonshot{}.WithHTTPClient(fake), nil, WithMembership(db, accounts), WithIncrementalSave(db.ApplyChanges), WithMaterials(db, nil), WithWebResearch(web, db))
	server := httptest.NewServer(accounts.Handler(h))
	defer server.Close()
	newClient := func() *http.Client { jar, _ := cookiejar.New(nil); return &http.Client{Jar: jar} }
	request := func(client *http.Client, method, path string, body any, want int) []byte {
		t.Helper()
		var data io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			data = bytes.NewReader(b)
		}
		req, e := http.NewRequest(method, server.URL+path, data)
		if e != nil {
			t.Fatal(e)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, b)
		}
		return b
	}
	decode := func(b []byte, v any) {
		t.Helper()
		if e := json.Unmarshal(b, v); e != nil {
			t.Fatal(e)
		}
	}
	client := newClient()
	var guest struct {
		User auth.User `json:"user"`
	}
	decode(request(client, "POST", "/api/auth/guest", nil, 200), &guest)
	if guest.User.Role != "guest" {
		t.Fatal(guest)
	}
	request(client, "GET", "/api/admin/overview", nil, 403)
	request(client, "GET", "/admin", nil, 403)
	request(client, "POST", "/api/admin/change", map[string]any{"action": "grant", "target": guest.User.ID, "months": 1}, 403)
	var reg struct {
		User auth.User `json:"user"`
	}
	decode(request(client, "POST", "/api/auth/register", map[string]string{"username": "testwriter", "password": "test-password"}, 200), &reg)
	if reg.User.ID != guest.User.ID {
		t.Fatal("guest identity changed")
	}
	if e = db.GrantAdmin(accounts.AdminID, time.Now()); e != nil {
		t.Fatal(e)
	}
	admin := newClient()
	request(admin, "POST", "/api/auth/login", map[string]string{"username": "admin", "password": "123456"}, 200)
	request(admin, "GET", "/admin", nil, 200)
	request(admin, "GET", "/api/admin/overview", nil, 200)
	for _, path := range []string{"/api/admin/identity", "/api/admin/summary?days=7", "/api/admin/accounts", "/api/admin/memberships", "/api/admin/usage", "/api/admin/costs", "/api/admin/plans", "/api/admin/feedback", "/api/admin/audit", "/api/admin/accounts/" + reg.User.ID, "/api/admin/assets/admin.js"} {
		request(client, "GET", path, nil, 403)
		request(admin, "GET", path, nil, 200)
	}
	request(client, "POST", "/api/admin/feedback/missing/status", map[string]string{"status": "resolved"}, 403)
	request(admin, "GET", "/api/admin/usage?from=not-a-date", nil, 400)
	// Test-tier access never grants the administrator role.
	request(admin, "POST", "/api/admin/change", map[string]any{"action": "test", "target": reg.User.ID, "test_plan": "pro", "test_exempt": true}, 200)
	request(client, "GET", "/api/admin/summary", nil, 403)
	request(client, "POST", "/api/admin/change", map[string]any{"action": "freeze", "target": reg.User.ID, "frozen": true}, 403)
	request(admin, "POST", "/api/admin/change", map[string]any{"action": "test", "target": reg.User.ID}, 200)
	var membership store.Membership
	decode(request(client, "GET", "/api/membership", nil, 200), &membership)
	p := membership.Plans[1]
	p.Writing = 5
	p.Research = 0
	request(admin, "POST", "/api/admin/change", map[string]any{"action": "plan", "plan": p}, 200)
	var conv struct {
		ID string `json:"id"`
	}
	decode(request(client, "POST", "/api/conversations", nil, 201), &conv)
	input := map[string]any{"conversation_id": conv.ID, "client_message_id": "client_message_123456", "topic": "请直接写一篇活动通知", "new_task": true, "requested_writing_mode": "direct"}
	var receipt map[string]string
	decode(request(client, "POST", "/api/runs", input, 202), &receipt)
	deadline := time.Now().Add(10 * time.Second)
	var snapshot struct {
		Conversation writing.Conversation   `json:"conversation"`
		Runs         map[string]writing.Run `json:"runs"`
	}
	for {
		decode(request(client, "GET", "/api/conversations/"+conv.ID, nil, 200), &snapshot)
		if run := snapshot.Runs[receipt["run_id"]]; run.Status != "" && run.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("generation did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	run := snapshot.Runs[receipt["run_id"]]
	if run.Result != "甲乙丙丁戊" || !run.QuotaTruncated {
		t.Fatalf("run=%+v", run)
	}
	decode(request(client, "GET", "/api/membership", nil, 200), &membership)
	if membership.Quotas[store.WritingQuota].Used != 5 || membership.Quotas[store.WritingQuota].Remaining != 0 {
		t.Fatal(membership.Quotas)
	}
	request(client, "POST", "/api/runs", input, 200) // replay does not reserve again
	input["client_message_id"] = "client_message_654321"
	request(client, "POST", "/api/runs", input, 429)
	request(client, "POST", "/api/runs", map[string]any{"topic": "请写一篇短文"}, 429)
	request(client, "GET", "/api/conversations/"+conv.ID, nil, 200)
	if calls.Load() != 1 {
		t.Fatalf("unexpected model calls %d", calls.Load())
	}
	if searches.Load() != 0 || membership.Quotas[store.ResearchQuota].Used != 0 {
		t.Fatal("ordinary writing should not use research quota")
	}
	// Local parsing and account-scoped cache use only the temporary database.
	upload := func(cid string) {
		t.Helper()
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		f, _ := mw.CreateFormFile("files", "notes.txt")
		io.WriteString(f, strings.Repeat("文", 1200))
		mw.Close()
		req, _ := http.NewRequest("POST", server.URL+"/api/materials/parse?references=1&conversation_id="+cid, &b)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			data, _ := io.ReadAll(res.Body)
			t.Fatalf("upload %d %s", res.StatusCode, data)
		}
	}
	upload(conv.ID)
	var second struct {
		ID string `json:"id"`
	}
	decode(request(client, "POST", "/api/conversations", nil, 201), &second)
	upload(second.ID)
	decode(request(client, "GET", "/api/membership", nil, 200), &membership)
	if membership.Quotas[store.PagesQuota].Used != 2 {
		t.Fatal(membership.Quotas)
	}
	request(admin, "POST", "/api/admin/change", map[string]any{"action": "grant", "target": reg.User.ID, "months": 1}, 200)
	decode(request(client, "GET", "/api/membership", nil, 200), &membership)
	if membership.Plan != "pro" {
		t.Fatal(membership)
	}
	request(admin, "POST", "/api/admin/change", map[string]any{"action": "revoke", "target": reg.User.ID}, 200)
	decode(request(client, "GET", "/api/membership", nil, 200), &membership)
	if membership.Plan != "free" {
		t.Fatal(membership)
	}
	request(admin, "POST", "/api/admin/change", map[string]any{"action": "freeze", "target": reg.User.ID, "frozen": true}, 200)
	request(client, "GET", "/api/conversations", nil, 403)
	request(admin, "POST", "/api/admin/change", map[string]any{"action": "freeze", "target": reg.User.ID, "frozen": false}, 200)
	request(client, "GET", "/api/conversations", nil, 200)
}
func TestMembershipStopReconnectAndUpstreamFailure(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	t.Setenv("QUILLWRITE_TEXT_STREAMS", "all")
	dir := t.TempDir()
	accounts, err := auth.Open(filepath.Join(dir, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenSQLite(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var calls atomic.Int64
	fake := &http.Client{Transport: membershipTransport(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) > 1 {
			return &http.Response{StatusCode: 503, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		reader, writer := io.Pipe()
		go func() {
			_, _ = io.WriteString(writer, "data: {\"choices\":[{\"delta\":{\"content\":\"甲乙丙\"}}]}\n\n")
			<-r.Context().Done()
			_ = writer.CloseWithError(r.Context().Err())
		}()
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: reader}, nil
	})}
	h := NewConversationHandler(map[string]writing.Run{}, 1, map[string]writing.Conversation{}, 1, model.Moonshot{}.WithHTTPClient(fake), nil, WithMembership(db, accounts), WithIncrementalSave(db.ApplyChanges))
	user := auth.User{ID: "test-user", Role: "user"}
	invoke := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var b io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			b = bytes.NewReader(raw)
		}
		r := httptest.NewRequest(method, path, b)
		r = r.WithContext(auth.WithUser(r.Context(), user))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	conv := invoke("POST", "/api/conversations", nil)
	if conv.Code != 201 {
		t.Fatal(conv.Code, conv.Body.String())
	}
	var c struct {
		ID string `json:"id"`
	}
	json.Unmarshal(conv.Body.Bytes(), &c)
	input := map[string]any{"conversation_id": c.ID, "client_message_id": "stop_message_123456", "topic": "请直接写一篇活动通知", "new_task": true, "requested_writing_mode": "direct"}
	response := invoke("POST", "/api/runs", input)
	if response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	var receipt map[string]string
	json.Unmarshal(response.Body.Bytes(), &receipt)
	wait := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !check() {
			if time.Now().After(deadline) {
				t.Fatal("timed out")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait(func() bool {
		m, e := db.Membership(user.ID, false, time.Now())
		return e == nil && m.Quotas[store.WritingQuota].Used == 3
	})
	// Reconnect reads the buffered delta. A dropped stream never starts another model call.
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest("GET", "/api/runs/"+receipt["run_id"]+"/events?reply_message_id="+receipt["reply_message_id"], nil)
	r = r.WithContext(auth.WithUser(ctx, user))
	stream := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { h.ServeHTTP(stream, r); close(done) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-done
	if !strings.Contains(stream.Body.String(), "甲乙丙") {
		t.Fatal(stream.Body.String())
	}
	stop := invoke("POST", "/api/runs/"+receipt["run_id"]+"/cancel", map[string]string{"reply_message_id": receipt["reply_message_id"]})
	if stop.Code != 200 {
		t.Fatal(stop.Code, stop.Body.String())
	}
	wait(func() bool {
		m, e := db.Membership(user.ID, false, time.Now())
		return e == nil && m.Quotas[store.WritingQuota].Used == 3 && m.Quotas[store.WritingQuota].Reserved == 0
	})
	if w := invoke("POST", "/api/runs/"+receipt["run_id"]+"/cancel", map[string]string{"reply_message_id": receipt["reply_message_id"]}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	input["client_message_id"] = "retry_message_123456"
	response = invoke("POST", "/api/runs", input)
	if response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	json.Unmarshal(response.Body.Bytes(), &receipt)
	wait(func() bool {
		w := invoke("GET", "/api/runs/"+receipt["run_id"], nil)
		var run writing.Run
		json.Unmarshal(w.Body.Bytes(), &run)
		return run.Status == "failed"
	})
	wait(func() bool {
		m, e := db.Membership(user.ID, false, time.Now())
		return e == nil && m.Quotas[store.WritingQuota].Used == 3 && m.Quotas[store.WritingQuota].Reserved == 0
	})
	if calls.Load() != 2 {
		t.Fatal("unexpected model retries", calls.Load())
	}
}
