package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"writing-workbench/internal/memory"
	"writing-workbench/internal/writing"
)

// IndexedMessage preserves the position of a message within its conversation.
type IndexedMessage struct {
	Sequence int
	Message  writing.Message
}

type ConversationChange struct {
	Conversation writing.Conversation
	Messages     []IndexedMessage
}

// Changes contains only the rows affected by one logical operation.
type Changes struct {
	Reason               string
	LockWait             time.Duration
	NextID               int
	NextConversationID   int
	Conversations        []ConversationChange
	Runs                 []writing.Run
	DeleteConversations  []string
	DeleteRuns           []string
	MaterialOwner        string
	MaterialConversation string
	KeepMaterialIDs      []string
	MemoryOwner          string
	Memory               *memory.Change
}

// ApplyChanges commits conversation, run, counter and optional memory changes together.
func (s *SQLite) ApplyChanges(changes Changes) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range changes.KeepMaterialIDs {
		result, err := tx.Exec("UPDATE material_refs SET expires=0 WHERE owner_id=? AND conversation_id=? AND id=? AND (expires=0 OR expires>?)", changes.MaterialOwner, changes.MaterialConversation, id, time.Now().Unix())
		if err := requireOneRow(result, err, "material reference"); err != nil {
			return err
		}
	}
	if changes.Memory != nil {
		if _, err := applyMemoryTx(tx, changes.MemoryOwner, *changes.Memory); err != nil {
			return fmt.Errorf("save memory: %w", err)
		}
	}
	for _, id := range changes.DeleteRuns {
		if _, err := tx.Exec("DELETE FROM runs WHERE id=?", id); err != nil {
			return fmt.Errorf("delete run: %w", err)
		}
	}
	for _, id := range changes.DeleteConversations {
		if _, err := tx.Exec("DELETE FROM material_refs WHERE conversation_id=?", id); err != nil {
			return fmt.Errorf("delete materials: %w", err)
		}
		if _, err := tx.Exec("DELETE FROM conversations WHERE id=?", id); err != nil {
			return fmt.Errorf("delete conversation: %w", err)
		}
	}
	for _, change := range changes.Conversations {
		c := change.Conversation
		c.Messages = nil
		data, err := json.Marshal(c)
		if err != nil {
			return err
		}
		result, err := tx.Exec("INSERT INTO conversations(id,owner_id,metadata) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET metadata=excluded.metadata WHERE conversations.owner_id=excluded.owner_id", c.ID, c.OwnerID, string(data))
		if err := requireOneRow(result, err, "conversation owner"); err != nil {
			return err
		}
		for _, item := range change.Messages {
			if item.Sequence < 0 {
				return fmt.Errorf("invalid message sequence")
			}
			m := item.Message
			data, err := json.Marshal(m)
			if err != nil {
				return err
			}
			result, err := tx.Exec("INSERT INTO messages(conversation_id,seq,id,role,content,payload) VALUES(?,?,?,?,?,?) ON CONFLICT(conversation_id,seq) DO UPDATE SET role=excluded.role,content=excluded.content,payload=excluded.payload WHERE messages.id=excluded.id", c.ID, item.Sequence, m.ID, m.Role, m.Content, string(data))
			if err := requireOneRow(result, err, "message sequence"); err != nil {
				return err
			}
		}
	}
	for _, run := range changes.Runs {
		data, err := json.Marshal(run)
		if err != nil {
			return err
		}
		result, err := tx.Exec("INSERT INTO runs(id,owner_id,conversation_id,task_id,payload) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET task_id=excluded.task_id,payload=excluded.payload WHERE runs.owner_id=excluded.owner_id AND runs.conversation_id=excluded.conversation_id", run.ID, run.OwnerID, run.ConversationID, run.TaskID, string(data))
		if err := requireOneRow(result, err, "run owner or conversation"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT INTO app_state(id,next_run_id,next_conversation_id) VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET next_run_id=excluded.next_run_id,next_conversation_id=excluded.next_conversation_id", changes.NextID, changes.NextConversationID); err != nil {
		return fmt.Errorf("save counters: %w", err)
	}
	return tx.Commit()
}

func requireOneRow(result sql.Result, err error, operation string) error {
	if err != nil {
		return fmt.Errorf("save %s: %w", operation, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("save %s: conflicting row", operation)
	}
	return nil
}
