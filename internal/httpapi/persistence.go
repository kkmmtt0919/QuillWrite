package httpapi

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

type measuredMutex struct {
	mu   sync.Mutex
	wait time.Duration
}

func (m *measuredMutex) Lock() {
	started := time.Now()
	m.mu.Lock()
	m.wait = time.Since(started)
}

func (m *measuredMutex) Unlock() { m.mu.Unlock() }

// messageAt uses generated IDs for constant-time lookup, with a fallback for imported history.
func messageAt(c writing.Conversation, id string) (int, bool) {
	if id == "" {
		return 0, false
	}
	prefix := c.ID + "-m"
	if strings.HasPrefix(id, prefix) {
		n, err := strconv.Atoi(strings.TrimPrefix(id, prefix))
		if err == nil && n > 0 && n <= len(c.Messages) && c.Messages[n-1].ID == id {
			return n - 1, true
		}
	}
	for i := range c.Messages {
		if c.Messages[i].ID == id {
			return i, true
		}
	}
	return 0, false
}

// collectChanges is called while the state lock is held. Its result owns all slices and pointers.
func collectChanges(reason, conversationID string, runIDs, messageIDs []string, runs map[string]writing.Run, conversations map[string]writing.Conversation, nextID, nextConversationID int) (store.Changes, error) {
	changes := store.Changes{Reason: reason, NextID: nextID, NextConversationID: nextConversationID}
	if conversationID != "" {
		c, ok := conversations[conversationID]
		if !ok {
			return changes, fmt.Errorf("missing conversation %s", conversationID)
		}
		metadata := c
		metadata.Messages = nil
		change := store.ConversationChange{Conversation: writing.CloneConversation(metadata)}
		seen := map[string]bool{}
		for _, id := range messageIDs {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			i, ok := messageAt(c, id)
			if !ok {
				return changes, fmt.Errorf("missing message %s", id)
			}
			change.Messages = append(change.Messages, store.IndexedMessage{Sequence: i, Message: c.Messages[i]})
		}
		changes.Conversations = append(changes.Conversations, change)
	}
	for _, id := range runIDs {
		if id == "" {
			continue
		}
		r, ok := runs[id]
		if !ok {
			return changes, fmt.Errorf("missing run %s", id)
		}
		changes.Runs = append(changes.Runs, writing.CloneRun(r))
	}
	return changes, nil
}
