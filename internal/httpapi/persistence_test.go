package httpapi

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

func ownedRequest(owner, method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	return r.WithContext(auth.WithUser(r.Context(), auth.User{ID: owner}))
}

func TestIncrementalTerminalCommitBeforeStreamEnd(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint("failure=", fail), func(t *testing.T) {
			t.Setenv("MOONSHOT_API_KEY", "test-only")
			modelRelease, commitStarted, commitRelease := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var modelOnce, commitOnce sync.Once
			releaseModel := func() { modelOnce.Do(func() { close(modelRelease) }) }
			releaseCommit := func() { commitOnce.Do(func() { close(commitRelease) }) }
			db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
			if err := db.Save(store.RunSnapshot{Runs: map[string]writing.Run{}, NextID: 1, Conversations: conversations, NextConversationID: 2}); err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
				reader, writer := io.Pipe()
				go func() {
					defer writer.Close()
					streamChunk(writer, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
					streamChunk(writer, "可见回复")
					<-modelRelease
					fmt.Fprint(writer, "data: [DONE]\n\n")
				}()
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: reader}, nil
			})}
			var results, errorsSaved, checkpoints, searchCheckpoints atomic.Int32
			h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 2, model.Moonshot{}.WithHTTPClient(client),
				func(map[string]writing.Run, int, map[string]writing.Conversation, int) error {
					return errors.New("unexpected full save")
				},
				WithWebResearch(nil, flowWebSettings{}), WithIncrementalSave(func(c store.Changes) error {
					if c.Reason == "result" {
						results.Add(1)
						close(commitStarted)
						<-commitRelease
						if fail {
							return errors.New("injected result failure")
						}
					}
					if c.Reason == "result_error" {
						errorsSaved.Add(1)
					}
					if c.Reason == "run_checkpoint" {
						checkpoints.Add(1)
					}
					if c.Reason == "search_result" {
						searchCheckpoints.Add(1)
					}
					return db.ApplyChanges(c)
				}))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"})))
			}))
			defer func() { releaseModel(); releaseCommit(); server.Close() }()
			httpClient := &http.Client{Timeout: 5 * time.Second}
			res, err := httpClient.Post(server.URL+"/api/runs", "application/json", strings.NewReader(`{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"你好"}`))
			if err != nil {
				t.Fatal(err)
			}
			var receipt map[string]string
			err = json.NewDecoder(res.Body).Decode(&receipt)
			res.Body.Close()
			if err != nil || res.StatusCode != 202 {
				t.Fatalf("receipt %d %v", res.StatusCode, err)
			}
			res, err = httpClient.Get(server.URL + "/api/runs/" + receipt["run_id"] + "/events")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			scanner := bufio.NewScanner(res.Body)
			for scanner.Scan() {
				if strings.Contains(scanner.Text(), "可见回复") {
					break
				}
			}
			if scanner.Err() != nil {
				t.Fatal(scanner.Err())
			}
			releaseModel()
			select {
			case <-commitStarted:
			case <-time.After(3 * time.Second):
				t.Fatal("commit did not start")
			}
			remaining := make(chan string, 1)
			go func() {
				var b strings.Builder
				for scanner.Scan() {
					b.WriteString(scanner.Text())
					b.WriteByte('\n')
				}
				remaining <- b.String()
			}()
			select {
			case text := <-remaining:
				t.Fatalf("stream ended before commit: %s", text)
			case <-time.After(40 * time.Millisecond):
			}
			releaseCommit()
			var tail string
			select {
			case tail = <-remaining:
			case <-time.After(3 * time.Second):
				t.Fatal("stream did not end")
			}
			wantPhase, wantStatus := `"done"`, "completed"
			if fail {
				wantPhase, wantStatus = `"failed"`, "failed"
			}
			if !strings.Contains(tail, "event: end") || !strings.Contains(tail, "data: "+wantPhase) {
				t.Fatalf("unexpected end %s", tail)
			}
			loaded, err := db.Load()
			if err != nil {
				t.Fatal(err)
			}
			if loaded.Runs[receipt["run_id"]].Status != wantStatus || results.Load() != 1 || checkpoints.Load() != 0 || searchCheckpoints.Load() != 0 || (fail && errorsSaved.Load() != 1) || (!fail && errorsSaved.Load() != 0) {
				t.Fatalf("status=%s results=%d errors=%d", loaded.Runs[receipt["run_id"]].Status, results.Load(), errorsSaved.Load())
			}
		})
	}
}

type slowResponse struct {
	header           http.Header
	started, release chan struct{}
	once             sync.Once
}

func (w *slowResponse) Header() http.Header { return w.header }
func (w *slowResponse) WriteHeader(int)     {}
func (w *slowResponse) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

func TestSlowReadsDoNotBlockOtherAccountWrites(t *testing.T) {
	for _, path := range []string{"/api/conversations", "/api/conversations?q=问题", "/api/conversations/c1", "/api/runs/1", "/api/conversations/c1/messages/0123456789abcdef"} {
		t.Run(path, func(t *testing.T) {
			conversations := map[string]writing.Conversation{
				"c1": {ID: "c1", OwnerID: "alice", Messages: []writing.Message{{ID: "c1-m1", ClientID: "0123456789abcdef", Role: "user", Content: "问题", RunID: "1"}}},
				"c2": {ID: "c2", OwnerID: "bob"},
			}
			large := conversations["c1"]
			content := strings.Repeat("历史正文。", 200)
			for i := 0; i < 2000; i++ {
				large.Messages = append(large.Messages, writing.Message{ID: fmt.Sprintf("old-%d", i), Role: "assistant", Kind: "reply", Content: content, RunID: "1"})
			}
			conversations["c1"] = large
			runs := map[string]writing.Run{"1": {ID: "1", OwnerID: "alice", ConversationID: "c1", Status: "completed"}}
			h := NewConversationHandler(runs, 2, conversations, 3, model.Moonshot{}, func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil }, WithIncrementalSave(func(store.Changes) error { return nil }))
			w := &slowResponse{header: make(http.Header), started: make(chan struct{}), release: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(w.release) }) }
			defer release()
			go h.ServeHTTP(w, ownedRequest("alice", "GET", path, ""))
			select {
			case <-w.started:
			case <-time.After(3 * time.Second):
				t.Fatal("read did not reach writer")
			}
			done := make(chan int, 1)
			go func() {
				out := httptest.NewRecorder()
				h.ServeHTTP(out, ownedRequest("bob", "PATCH", "/api/conversations/c2", `{"title":"新标题"}`))
				done <- out.Code
			}()
			select {
			case code := <-done:
				if code != 200 {
					t.Fatalf("write returned %d", code)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("slow read held state lock")
			}
		})
	}
}

func TestRunSnapshotOwnsNestedData(t *testing.T) {
	score, authority := 1.5, 3
	r := writing.Run{Materials: []writing.Material{{Text: "材料"}}, Evidence: []writing.EvidenceParagraph{{Text: "证据"}},
		OutlineHistory: []writing.OutlineHistoryEntry{{Text: "提纲"}}, CitationWarnings: []string{"警告"},
		RequestInput: &writing.CreateRunInput{Materials: []writing.Material{{Text: "输入"}}},
		Research:     &webresearch.Session{Queries: []string{"查询"}, Sources: []webresearch.Source{{RerankScore: &score, Authority: &authority, Used: true}}}}
	clone := writing.CloneRun(r)
	r.Materials[0].Text, r.Evidence[0].Text, r.OutlineHistory[0].Text, r.CitationWarnings[0] = "变", "变", "变", "变"
	r.RequestInput.Materials[0].Text, r.Research.Queries[0], r.Research.Sources[0].Used = "变", "变", false
	*r.Research.Sources[0].RerankScore, *r.Research.Sources[0].Authority = 9, 9
	if clone.Materials[0].Text != "材料" || clone.Evidence[0].Text != "证据" || clone.OutlineHistory[0].Text != "提纲" || clone.CitationWarnings[0] != "警告" || clone.RequestInput.Materials[0].Text != "输入" || clone.Research.Queries[0] != "查询" || !clone.Research.Sources[0].Used || *clone.Research.Sources[0].RerankScore != 1.5 || *clone.Research.Sources[0].Authority != 3 {
		t.Fatal("snapshot aliases live state")
	}
}

func TestConcurrentOwnersUseIncrementalWrites(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "owners.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}, "c2": {ID: "c2", OwnerID: "bob"}}
	if err := db.Save(store.RunSnapshot{Runs: map[string]writing.Run{}, NextID: 1, Conversations: conversations, NextConversationID: 3}); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		var b strings.Builder
		streamChunk(&b, `{"action":"chat","intent":"chat","need_search":false}`+"\n")
		streamChunk(&b, "回答")
		fmt.Fprint(&b, "data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(b.String()))}, nil
	})}
	var failAccept atomic.Bool
	failAccept.Store(true)
	var statsMu sync.Mutex
	var waits, transactions []time.Duration
	h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 3, model.Moonshot{}.WithHTTPClient(client),
		func(map[string]writing.Run, int, map[string]writing.Conversation, int) error {
			return errors.New("unexpected full save")
		},
		WithIncrementalSave(func(c store.Changes) error {
			if c.Reason == "accept" && c.Conversations[0].Conversation.ID == "c1" && failAccept.CompareAndSwap(true, false) {
				return errors.New("injected accept failure")
			}
			started := time.Now()
			err := db.ApplyChanges(c)
			if c.Reason == "accept" {
				statsMu.Lock()
				waits = append(waits, c.LockWait)
				transactions = append(transactions, time.Since(started))
				statsMu.Unlock()
			}
			return err
		}))
	request := func(owner, method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, ownedRequest(owner, method, path, body))
		return w
	}
	first := `{"conversation_id":"c1","client_message_id":"0000000000000000","topic":"你好"}`
	if w := request("alice", "POST", "/api/runs", first); w.Code != 500 {
		t.Fatalf("failed accept: %d %s", w.Code, w.Body)
	}
	initial, err := db.Load()
	if err != nil || initial.NextID != 1 || len(initial.Conversations["c1"].Messages) != 0 {
		t.Fatal("accept did not roll back", err)
	}
	if w := request("bob", "POST", "/api/runs", first); w.Code != 404 {
		t.Fatalf("foreign conversation: %d", w.Code)
	}
	type outcome struct {
		owner string
		times []time.Duration
		err   error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})
	for _, pair := range [][2]string{{"alice", "c1"}, {"bob", "c2"}} {
		go func(owner, cid string) {
			out := outcome{owner: owner}
			defer func() { results <- out }()
			<-start
			for i := 0; i < 10; i++ {
				body := fmt.Sprintf(`{"conversation_id":%q,"client_message_id":"%016d","topic":"你好"}`, cid, i)
				began := time.Now()
				w := request(owner, "POST", "/api/runs", body)
				out.times = append(out.times, time.Since(began))
				var receipt map[string]string
				if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil {
					out.err = fmt.Errorf("accept %d %s", w.Code, w.Body)
					return
				}
				deadline := time.Now().Add(5 * time.Second)
				for {
					w = request(owner, "GET", "/api/runs/"+receipt["run_id"], "")
					var run writing.Run
					if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &run) != nil {
						out.err = fmt.Errorf("read %d", w.Code)
						return
					}
					if run.Status == "completed" {
						break
					}
					if run.Status != "running" || time.Now().After(deadline) {
						out.err = fmt.Errorf("unexpected status %s", run.Status)
						return
					}
					time.Sleep(time.Millisecond)
				}
			}
		}(pair[0], pair[1])
	}
	close(start)
	for i := 0; i < 2; i++ {
		out := <-results
		if out.err != nil {
			t.Fatal(out.owner, out.err)
		}
		sort.Slice(out.times, func(i, j int) bool { return out.times[i] < out.times[j] })
		t.Logf("owner=%s sends=10 accept_median=%s accept_max=%s", out.owner, out.times[5], out.times[9])
	}
	loaded, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.NextID != 21 || loaded.NextConversationID != 3 || len(loaded.Runs) != 20 || len(loaded.Conversations["c1"].Messages) != 20 || len(loaded.Conversations["c2"].Messages) != 20 {
		t.Fatal("incorrect counters or history", loaded.NextID, len(loaded.Runs))
	}
	for _, run := range loaded.Runs {
		if loaded.Conversations[run.ConversationID].OwnerID != run.OwnerID || run.Status != "completed" {
			t.Fatal("owner or status mismatch", run)
		}
	}
	statsMu.Lock()
	defer statsMu.Unlock()
	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	sort.Slice(transactions, func(i, j int) bool { return transactions[i] < transactions[j] })
	if len(waits) != 20 {
		t.Fatal("missing lock measurements", len(waits))
	}
	t.Logf("accept_lock_median=%s accept_lock_max=%s transaction_median=%s transaction_max=%s", waits[10], waits[19], transactions[10], transactions[19])
}

func TestMemoryCommandCommitsReceiptAndMemoryTogether(t *testing.T) {
	t.Setenv("MOONSHOT_API_KEY", "test-only")
	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
	if err := db.Save(store.RunSnapshot{Runs: map[string]writing.Run{}, NextID: 1, Conversations: conversations, NextConversationID: 2}); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		payload := `{"choices":[{"message":{"content":"{\"action\":\"upsert\",\"kind\":\"preference\",\"scope\":\"general\",\"key\":\"语气\",\"value\":\"简洁\"}"}}]}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	var fail atomic.Bool
	var mu sync.Mutex
	counts := map[string]int{}
	h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 2, model.Moonshot{}.WithHTTPClient(client), nil,
		WithLongTermMemory(db, nil), WithIncrementalSave(func(c store.Changes) error {
			mu.Lock()
			counts[c.Reason]++
			mu.Unlock()
			if fail.Load() && c.Reason == "memory_command" {
				return errors.New("injected memory failure")
			}
			return db.ApplyChanges(c)
		}))
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, ownedRequest("alice", method, path, body))
		return w
	}
	for i := 0; i < 2; i++ {
		fail.Store(i == 1)
		body := fmt.Sprintf(`{"conversation_id":"c1","client_message_id":"%016d","topic":"记住：我喜欢简洁"}`, i)
		w := request("POST", "/api/runs", body)
		var receipt map[string]string
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil {
			t.Fatalf("receipt %d %s", w.Code, w.Body)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			var run writing.Run
			w = request("GET", "/api/runs/"+receipt["run_id"], "")
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &run) != nil {
				t.Fatalf("read %d %s", w.Code, w.Body)
			}
			if run.Status != "running" {
				want := "completed"
				if i == 1 {
					want = "failed"
				}
				if run.Status != want {
					t.Fatalf("got %s want %s: %+v", run.Status, want, run)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("memory command did not finish")
			}
			time.Sleep(time.Millisecond)
		}
	}
	loaded, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := db.ListMemories("alice")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.ListMemories("bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Value != "简洁" || entries[0].SourceConversationID != "c1" || len(other) != 0 || loaded.Runs["1"].Status != "completed" || loaded.Runs["2"].Status != "failed" {
		t.Fatal("memory and receipt diverged", entries, loaded.Runs)
	}
	mu.Lock()
	defer mu.Unlock()
	if counts["memory_command"] != 2 || counts["result"] != 1 {
		t.Fatal("unexpected duplicate terminal writes", counts)
	}
}

func TestCheckpointFailureStopsGeneration(t *testing.T) {
	for _, failAt := range []string{"run_checkpoint", "search_start", "search_result"} {
		t.Run(failAt, func(t *testing.T) {
			t.Setenv("MOONSHOT_API_KEY", "test-only")
			db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "search.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			conversations := map[string]writing.Conversation{"c1": {ID: "c1", OwnerID: "alice"}}
			if err := db.Save(store.RunSnapshot{Runs: map[string]writing.Run{}, NextID: 1, Conversations: conversations, NextConversationID: 2}); err != nil {
				t.Fatal(err)
			}
			var modelCalls, searchCalls atomic.Int32
			client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
				modelCalls.Add(1)
				var b strings.Builder
				streamChunk(&b, `{"action":"chat","intent":"chat","need_search":true,"recent":true,"queries":["最新城市资讯"]}`+"\n")
				fmt.Fprint(&b, "data: [DONE]\n\n")
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(b.String()))}, nil
			})}
			search := &webresearch.Client{BaseURL: "https://search.example", HTTP: &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
				searchCalls.Add(1)
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"results":[]}`))}, nil
			})}}
			h := NewConversationHandler(map[string]writing.Run{}, 1, conversations, 2, model.Moonshot{}.WithHTTPClient(client), nil,
				WithWebResearch(search, flowWebSettings{}), WithIncrementalSave(func(c store.Changes) error {
					if c.Reason == failAt {
						return errors.New("injected checkpoint failure")
					}
					return db.ApplyChanges(c)
				}))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, ownedRequest("alice", "POST", "/api/runs", `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"查询最新城市资讯"}`))
			if w.Code != 202 {
				t.Fatalf("accept %d %s", w.Code, w.Body)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				w = httptest.NewRecorder()
				h.ServeHTTP(w, ownedRequest("alice", "GET", "/api/runs/1", ""))
				var run writing.Run
				if json.Unmarshal(w.Body.Bytes(), &run) != nil {
					t.Fatal(w.Body)
				}
				if run.Status != "running" {
					if run.Status != "failed" {
						t.Fatal("checkpoint failure reported success", run)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("checkpoint did not terminate")
				}
				time.Sleep(time.Millisecond)
			}
			loaded, err := db.Load()
			if err != nil || loaded.Runs["1"].Status != "failed" {
				t.Fatal("failure was not persisted", err)
			}
			w = httptest.NewRecorder()
			h.ServeHTTP(w, ownedRequest("alice", "GET", "/api/conversations/c1", ""))
			var live struct {
				Conversation writing.Conversation `json:"conversation"`
			}
			if json.Unmarshal(w.Body.Bytes(), &live) != nil || !reflect.DeepEqual(live.Conversation, loaded.Conversations["c1"]) {
				t.Fatal("live and stored conversation diverged", live.Conversation, loaded.Conversations["c1"])
			}
			if modelCalls.Load() != 1 || (failAt != "search_result" && searchCalls.Load() != 0) || (failAt == "search_result" && searchCalls.Load() == 0) {
				t.Fatal("unexpected network calls", modelCalls.Load(), searchCalls.Load())
			}
		})
	}
}
