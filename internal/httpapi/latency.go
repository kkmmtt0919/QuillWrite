package httpapi

import (
	"encoding/json"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// All durations use the server's monotonic clock and are relative to request receipt.
// Only identifiers, categories, counts and sizes are recorded.
type latencyEvent struct {
	Event string `json:"event"`
	Call  int64  `json:"call"`
	AtUS  int64  `json:"at_us"`
	Size  int    `json:"size"`
}

type runLatency struct {
	started               time.Time
	clientID, runID       string
	inputBytes, materials int
	mu                    sync.Mutex
	points                map[string]int64
	events                []latencyEvent
	category              string
	hasDraft              bool
	webEnabled            bool
	searchRequested       bool
	searches              int
	route, intentModel    string
	connections           atomic.Int64
}

func (t *runLatency) routing(route, model string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.route, t.intentModel = route, model
	t.mu.Unlock()
}

func newRunLatency(start time.Time, clientID, runID string, inputBytes, materials int) *runLatency {
	return &runLatency{started: start, clientID: clientID, runID: runID, inputBytes: inputBytes, materials: materials, points: make(map[string]int64)}
}
func (t *runLatency) mark(name string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if _, ok := t.points[name]; !ok {
		t.points[name] = time.Since(t.started).Microseconds()
	}
	t.mu.Unlock()
}
func (t *runLatency) modelEvent(name string, call int64, size int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.events = append(t.events, latencyEvent{name, call, time.Since(t.started).Microseconds(), size})
	t.mu.Unlock()
}
func (t *runLatency) context(hasDraft bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.hasDraft = hasDraft
	t.mu.Unlock()
}
func (t *runLatency) search(count int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.searches += count
	t.mu.Unlock()
}
func (t *runLatency) requestedSearch() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.searchRequested = true
	t.mu.Unlock()
}
func (t *runLatency) web(enabled bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.webEnabled = enabled
	t.mu.Unlock()
}
func (t *runLatency) finish(category string, calls int64) {
	if t == nil {
		return
	}
	t.mark("finished")
	t.mu.Lock()
	t.category = category
	b, _ := json.Marshal(map[string]any{"client_message_id": t.clientID, "run_id": t.runID,
		"input_bytes": t.inputBytes, "material_count": t.materials, "has_draft": t.hasDraft, "web_enabled": t.webEnabled,
		"routing": t.route, "intent_model": t.intentModel,
		"search_requested": t.searchRequested, "searches": t.searches, "model_calls": calls, "category": t.category, "points_us": t.points, "model_events": t.events})
	t.mu.Unlock()
	log.Printf("run_latency %s", b)
}
func (t *runLatency) streamEvent(connection int64, event string) {
	if t == nil {
		return
	}
	b, _ := json.Marshal(map[string]any{"run_id": t.runID, "client_message_id": t.clientID, "connection": connection,
		"event": event, "at_us": time.Since(t.started).Microseconds()})
	log.Printf("stream_latency %s", b)
}
