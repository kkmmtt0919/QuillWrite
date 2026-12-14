package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"writing-workbench/internal/memory"
)

func (s *SQLite) ListMemories(owner string) ([]memory.Entry, error) {
	result := []memory.Entry{}
	rows, err := s.db.Query(`SELECT id,kind,scope,name,value,source_conversation_id,source_message_id,created_at,updated_at,EXISTS(SELECT 1 FROM conversations c WHERE c.id=user_memories.source_conversation_id AND c.owner_id=user_memories.owner_id) FROM user_memories WHERE owner_id=? ORDER BY updated_at DESC,id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e memory.Entry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Scope, &e.Key, &e.Value, &e.SourceConversationID, &e.SourceMessageID, &e.CreatedAt, &e.UpdatedAt, &e.SourceAvailable); err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	return result, rows.Err()
}
func (s *SQLite) MemoryEnabled(owner string) (bool, error) {
	var enabled bool
	err := s.db.QueryRow(`SELECT enabled FROM user_memory_settings WHERE owner_id=?`, owner).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return enabled, err
}
func (s *SQLite) SetMemoryEnabled(owner string, enabled bool) error {
	if owner == "" {
		return memory.ErrInvalid
	}
	_, err := s.db.Exec(`INSERT INTO user_memory_settings(owner_id,enabled) VALUES(?,?) ON CONFLICT(owner_id) DO UPDATE SET enabled=excluded.enabled`, owner, enabled)
	return err
}
func (s *SQLite) ApplyMemory(owner string, change memory.Change) (memory.Entry, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return memory.Entry{}, err
	}
	defer tx.Rollback()
	entry, err := applyMemoryTx(tx, owner, change)
	if err != nil {
		return entry, err
	}
	return entry, tx.Commit()
}

// SaveWithMemory commits the chat acknowledgement / conversation deletion and
// its memory change together. A failed snapshot save cannot leave a hidden write.
func (s *SQLite) SaveWithMemory(snapshot RunSnapshot, owner string, change memory.Change) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = applyMemoryTx(tx, owner, change); err != nil {
		return err
	}
	if err = s.saveSnapshotTx(tx, snapshot); err != nil {
		return err
	}
	return tx.Commit()
}
func applyMemoryTx(tx *sql.Tx, owner string, c memory.Change) (memory.Entry, error) {
	var result memory.Entry
	if owner == "" {
		return result, memory.ErrInvalid
	}
	switch c.Action {
	case "none":
		return result, nil
	case "forget_source":
		if c.SourceConversationID == "" {
			return result, memory.ErrInvalid
		}
		_, err := tx.Exec(`DELETE FROM user_memories WHERE owner_id=? AND source_conversation_id=?`, owner, c.SourceConversationID)
		return result, err
	case "forget":
		if len(c.IDs) == 0 || len(c.IDs) > 100 {
			return result, memory.ErrInvalid
		}
		seen := map[string]bool{}
		for _, id := range c.IDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			r, err := tx.Exec(`DELETE FROM user_memories WHERE owner_id=? AND id=?`, owner, id)
			if err != nil {
				return result, err
			}
			n, err := r.RowsAffected()
			if err != nil {
				return result, err
			}
			if n != 1 {
				return result, memory.ErrNotFound
			}
		}
		return result, nil
	case "upsert":
		in, err := memory.Normalize(c.Input)
		if err != nil {
			return result, err
		}
		var id, created string
		if c.ID != "" {
			err = tx.QueryRow(`SELECT id,created_at FROM user_memories WHERE owner_id=? AND id=?`, owner, c.ID).Scan(&id, &created)
			if errors.Is(err, sql.ErrNoRows) {
				return result, memory.ErrNotFound
			}
			if err != nil {
				return result, err
			}
			var conflict string
			err = tx.QueryRow(`SELECT id FROM user_memories WHERE owner_id=? AND kind=? AND scope=? AND name=? AND id<>?`, owner, in.Kind, in.Scope, in.Key, id).Scan(&conflict)
			if err == nil {
				return result, errors.New("同名记忆已存在，请编辑已有条目")
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return result, err
			}
		} else {
			err = tx.QueryRow(`SELECT id,created_at FROM user_memories WHERE owner_id=? AND kind=? AND scope=? AND name=?`, owner, in.Kind, in.Scope, in.Key).Scan(&id, &created)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return result, err
			}
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if id == "" {
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM user_memories WHERE owner_id=?`, owner).Scan(&count); err != nil {
				return result, err
			}
			if count >= 100 {
				return result, memory.ErrLimit
			}
			b := make([]byte, 16)
			if _, err := rand.Read(b); err != nil {
				return result, err
			}
			id = hex.EncodeToString(b)
			created = now
		}
		// Editing in settings detaches provenance from the old chat; chat writes
		// supply the newest explicit user instruction as their source.
		_, err = tx.Exec(`INSERT INTO user_memories(id,owner_id,kind,scope,name,value,source_conversation_id,source_message_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET kind=excluded.kind,scope=excluded.scope,name=excluded.name,value=excluded.value,source_conversation_id=excluded.source_conversation_id,source_message_id=excluded.source_message_id,updated_at=excluded.updated_at`, id, owner, in.Kind, in.Scope, in.Key, in.Value, c.SourceConversationID, c.SourceMessageID, created, now)
		result = memory.Entry{ID: id, Kind: in.Kind, Scope: in.Scope, Key: in.Key, Value: in.Value, SourceConversationID: c.SourceConversationID, SourceMessageID: c.SourceMessageID, CreatedAt: created, UpdatedAt: now}
		return result, err
	default:
		return result, memory.ErrInvalid
	}
}
