package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"writing-workbench/internal/webresearch"
	"writing-workbench/internal/writing"
)

type acceptedMessageKey struct{}
type acceptedMessage struct {
	UserID, ReplyID, RunID string
	Stream                 *messageStream
	Execution              *runExecution
	Calls                  atomic.Int64
	Started                time.Time
	Latency                *runLatency
	generated, base        *writing.Run
	committed              bool
	first                  sync.Once
}

func (a *acceptedMessage) delta(text string) {
	if text == "" {
		return
	}
	if strings.TrimSpace(text) != "" {
		a.Latency.mark("body_queued")
		a.first.Do(func() { logStage(a.RunID, "首段可见回复", time.Since(a.Started), a.Calls.Load()) })
	}
	a.Stream.appendText(text)
}
func logStage(id, stage string, elapsed time.Duration, calls int64) {
	log.Printf("任务 %s | %s | 耗时=%s | 模型调用=%d", id, stage, elapsed.Round(time.Millisecond), calls)
}

type messageStream struct {
	meter       *outputMeter
	mu          sync.Mutex
	phase       string
	text        strings.Builder
	ended       bool
	changed     chan struct{}
	latency     *runLatency
	progress    webresearch.Progress
	progressSeq int
}

func (s *messageStream) reportProgress(p webresearch.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || (s.progressSeq > 0 && s.progress == p) {
		return
	}
	s.progress = p
	s.progressSeq++
	s.signal()
}

func newMessageStream() *messageStream {
	return &messageStream{phase: "accepted", changed: make(chan struct{})}
}
func (s *messageStream) signal() { close(s.changed); s.changed = make(chan struct{}) }
func (s *messageStream) stage(phase string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || s.phase == phase {
		return
	}
	s.phase = phase
	s.signal()
}
func (s *messageStream) appendText(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	text = s.meter.consume(text)
	if text == "" {
		return
	}
	s.phase = "generating"
	s.text.WriteString(text)
	s.signal()
}
func (s *messageStream) end(failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	s.phase = "done"
	if failed {
		s.phase = "failed"
	}
	s.signal()
}
func (s *messageStream) serve(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "流式响应不可用", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	var connection int64
	if s.latency != nil {
		connection = s.latency.connections.Add(1)
		s.latency.streamEvent(connection, "open")
	}
	firstBody := false
	send := func(event string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			return false
		}
		flusher.Flush()
		if event == "delta" && !firstBody {
			if part, ok := v.(string); ok && strings.TrimSpace(part) != "" {
				firstBody = true
				s.latency.mark("first_body_flush")
				s.latency.streamEvent(connection, "first_body_flush")
			}
		}
		return true
	}
	phase, offset, progressSeq := "", 0, 0
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		p, text, ended, changed := s.phase, s.text.String(), s.ended, s.changed
		progress, seq := s.progress, s.progressSeq
		s.mu.Unlock()
		if p != phase {
			if !send("stage", p) {
				return
			}
			phase = p
		}
		if seq > progressSeq {
			if !send("progress", struct {
				webresearch.Progress
				Seq int `json:"seq"`
			}{progress, seq}) {
				return
			}
			progressSeq = seq
		}
		if len(text) > offset {
			if !send("delta", text[offset:]) {
				return
			}
			offset = len(text)
		}
		if ended {
			send("end", p)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-ticker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

var clientIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,80}$`)
var messageIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func requestHash(input writing.CreateRunInput) string {
	input.ClientMessageID = ""
	b, _ := json.Marshal(input)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

type discardResponse struct {
	header http.Header
	status int
}

func (w *discardResponse) Header() http.Header { return w.header }
func (w *discardResponse) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}
func (w *discardResponse) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return len(b), nil
}
func acceptedContext(ctx context.Context, a *acceptedMessage) context.Context {
	return context.WithValue(ctx, acceptedMessageKey{}, a)
}
func acceptedResponse(c writing.Conversation, m writing.Message, run writing.Run) map[string]string {
	return map[string]string{"conversation_id": c.ID, "message_id": m.ID, "client_message_id": m.ClientID, "reply_message_id": run.ReplyMessageID, "run_id": run.ID, "status": run.Status}
}
