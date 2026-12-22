package httpapi

import (
	"log"
	"strconv"
	"sync"
	"sync/atomic"

	"writing-workbench/internal/model"
	"writing-workbench/internal/store"
)

// Provider usage is recorded without prompts, response text, or credentials.
// Missing provider token totals remain explicitly unknown.
func trackedModel(m model.Moonshot, db *store.SQLite, owner string, calls *atomic.Int64, latency *runLatency) model.Moonshot {
	if calls == nil {
		calls = &atomic.Int64{}
	}
	if db == nil {
		return m.WithCallCounter(calls).WithTrace(latency.modelEvent)
	}
	operation := operationID()
	var mu sync.Mutex
	tokens := map[int64]int{}
	return m.WithCallCounter(calls).WithTrace(func(event string, call int64, size int) {
		latency.modelEvent(event, call, size)
		mu.Lock()
		defer mu.Unlock()
		if event == "model_tokens" {
			tokens[call] = size
		}
		if event == "model_end" {
			category, quantity := "model_tokens", tokens[call]
			if quantity == 0 {
				category, quantity = "model_tokens_unknown", 1
			}
			if err := db.RecordCost(owner, operation+"-"+strconv.FormatInt(call, 10), category, quantity, nil); err != nil {
				log.Print("模型成本记录失败")
			}
			delete(tokens, call)
		}
	})
}
