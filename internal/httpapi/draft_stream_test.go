package httpapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

func TestDraftStreamsBeforeCompletion(t *testing.T) {
	for _, approve := range []bool{false, true} {
		t.Run(fmt.Sprint("approve=", approve), func(t *testing.T) {
			t.Setenv("MOONSHOT_API_KEY", "test-only")
			release := make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			client := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
				var p struct {
					Stream bool `json:"stream"`
				}
				if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
					return nil, err
				}
				if !p.Stream {
					return nil, fmt.Errorf("expected text stream")
				}
				rd, wr := io.Pipe()
				go func() {
					defer wr.Close()
					streamChunk(wr, "第一段🙂")
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					streamChunk(wr, "\n第二段")
					fmt.Fprint(wr, "data: [DONE]\n\n")
				}()
				return &http.Response{StatusCode: 200, Body: rd, Header: make(http.Header)}, nil
			})}
			runs := map[string]writing.Run{}
			c := writing.Conversation{ID: "c1", OwnerID: "alice"}
			if approve {
				runs["1"] = writing.Run{ID: "1", TaskID: "1", OwnerID: "alice", ConversationID: "c1", Intent: "create", Status: "awaiting_outline_approval", Outline: "提纲", OutlineVersion: 1, Topic: "写文案"}
				c.ActiveRunID = "1"
				c.Messages = []writing.Message{{ID: "c1-m1", Role: "assistant", Kind: "outline", RunID: "1", Content: "提纲", OutlineVersion: 1}}
			}
			h := NewConversationHandler(runs, 1, map[string]writing.Conversation{"c1": c}, 2, model.Moonshot{}.WithHTTPClient(client), func(map[string]writing.Run, int, map[string]writing.Conversation, int) error { return nil })
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "alice"})))
			}))
			defer server.Close()
			httpClient := &http.Client{Timeout: 5 * time.Second}
			path, body := "/api/runs", `{"conversation_id":"c1","client_message_id":"0123456789abcdef","topic":"写一份小红书文案"}`
			if approve {
				path, body = "/api/runs/1/approve", `{"outline_version":1}`
			}
			res, err := httpClient.Post(server.URL+path, "application/json", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			var receipt map[string]string
			json.NewDecoder(res.Body).Decode(&receipt)
			res.Body.Close()
			if res.StatusCode != 202 || receipt["reply_message_id"] == "" {
				t.Fatalf("bad receipt %d %+v", res.StatusCode, receipt)
			}
			res, err = httpClient.Get(server.URL + "/api/runs/" + receipt["run_id"] + "/events")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			scan := bufio.NewScanner(res.Body)
			var received bytes.Buffer
			for scan.Scan() {
				fmt.Fprintln(&received, scan.Text())
				if strings.Contains(scan.Text(), "第一段🙂") {
					break
				}
			}
			if !strings.Contains(received.String(), "第一段🙂") {
				t.Fatal("no first body before release")
			}
			once.Do(func() { close(release) })
			for scan.Scan() {
				fmt.Fprintln(&received, scan.Text())
			}
			if scan.Err() != nil {
				t.Fatal(scan.Err())
			}
			res, err = httpClient.Get(server.URL + "/api/runs/" + receipt["run_id"])
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var run writing.Run
			json.NewDecoder(res.Body).Decode(&run)
			if run.Status != "completed" || run.Result != "第一段🙂\n第二段" || run.DocumentVersion != 1 {
				t.Fatalf("bad result %+v", run)
			}
			if !strings.Contains(received.String(), "第二段") {
				t.Fatal("missing final delta")
			}
		})
	}
}
