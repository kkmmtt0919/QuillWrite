package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"

	_ "modernc.org/sqlite"
	"writing-workbench/internal/writing"
)

type SQLite struct{ db *sql.DB }

func OpenSQLite(path string) (*SQLite, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS app_state (id INTEGER PRIMARY KEY CHECK(id=1), next_run_id INTEGER NOT NULL, next_conversation_id INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS conversations (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, metadata TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS messages (conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE, seq INTEGER NOT NULL, id TEXT NOT NULL, role TEXT NOT NULL, content TEXT NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(conversation_id,seq), UNIQUE(conversation_id,id));
CREATE TABLE IF NOT EXISTS runs (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, conversation_id TEXT NOT NULL, task_id TEXT NOT NULL, payload TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS runs_conversation ON runs(conversation_id);
CREATE INDEX IF NOT EXISTS conversations_owner ON conversations(owner_id);
CREATE TABLE IF NOT EXISTS material_refs (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, conversation_id TEXT NOT NULL, content_hash TEXT NOT NULL, name TEXT NOT NULL, format TEXT NOT NULL, pages INTEGER NOT NULL, characters INTEGER NOT NULL, size_bytes INTEGER NOT NULL DEFAULT 0, body TEXT NOT NULL, expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS material_refs_lookup ON material_refs(owner_id,conversation_id,content_hash);
CREATE TABLE IF NOT EXISTS user_memory_settings (owner_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS user_memories (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, kind TEXT NOT NULL, scope TEXT NOT NULL, name TEXT NOT NULL, value TEXT NOT NULL, source_conversation_id TEXT NOT NULL DEFAULT '', source_message_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(owner_id,kind,scope,name));
CREATE INDEX IF NOT EXISTS user_memories_owner ON user_memories(owner_id);
CREATE TABLE IF NOT EXISTS user_preferences (owner_id TEXT PRIMARY KEY, font_size INTEGER NOT NULL, send_key TEXT NOT NULL, context_enabled INTEGER NOT NULL, recent_turns INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS feedback (id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, request_id TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('issue','suggestion')), description TEXT NOT NULL, created_at TEXT NOT NULL, UNIQUE(owner_id,request_id));
CREATE TABLE IF NOT EXISTS user_web_settings (owner_id TEXT PRIMARY KEY, enabled INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS source_credibility (owner_id TEXT NOT NULL, domain TEXT NOT NULL, verified_count INTEGER NOT NULL DEFAULT 0, refuted_count INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(owner_id,domain));
CREATE TABLE IF NOT EXISTS source_reviews (owner_id TEXT NOT NULL, url TEXT NOT NULL, domain TEXT NOT NULL, verdict INTEGER NOT NULL CHECK(verdict IN (-1,1)), reviewed_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(owner_id,url));
CREATE INDEX IF NOT EXISTS source_reviews_domain ON source_reviews(owner_id,domain);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	// Existing phase-one databases may predate the stored upload size.
	rows, err := db.Query("SELECT size_bytes FROM material_refs LIMIT 0")
	if err == nil {
		rows.Close()
	} else {
		if _, err = db.Exec("ALTER TABLE material_refs ADD COLUMN size_bytes INTEGER NOT NULL DEFAULT 0"); err != nil {
			db.Close()
			return nil, err
		}
	}
	s := &SQLite{db: db}
	if err := s.initMembership(); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA user_version=7"); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLite) Close() error { return s.db.Close() }

// Save writes a consistent application snapshot in one transaction. The demo
// server serializes mutations; rows remain queryable and JSON payloads allow
// additive task/context fields without lossy migrations.
func (s *SQLite) Save(snapshot RunSnapshot) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.saveSnapshotTx(tx, snapshot); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *SQLite) saveSnapshotTx(tx *sql.Tx, snapshot RunSnapshot) error {
	var err error
	if _, err = tx.Exec(`DELETE FROM messages; DELETE FROM runs; DELETE FROM conversations;`); err != nil {
		return err
	}
	for _, c := range snapshot.Conversations {
		messages := c.Messages
		c.Messages = nil
		data, e := json.Marshal(c)
		if e != nil {
			return e
		}
		if _, err = tx.Exec("INSERT INTO conversations VALUES(?,?,?)", c.ID, c.OwnerID, string(data)); err != nil {
			return err
		}
		for seq, m := range messages {
			data, e := json.Marshal(m)
			if e != nil {
				return e
			}
			if _, err = tx.Exec("INSERT INTO messages VALUES(?,?,?,?,?,?)", c.ID, seq, m.ID, m.Role, m.Content, string(data)); err != nil {
				return err
			}
		}
	}
	for _, r := range snapshot.Runs {
		data, e := json.Marshal(r)
		if e != nil {
			return e
		}
		if _, err = tx.Exec("INSERT INTO runs VALUES(?,?,?,?,?)", r.ID, r.OwnerID, r.ConversationID, r.TaskID, string(data)); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO app_state VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET next_run_id=excluded.next_run_id,next_conversation_id=excluded.next_conversation_id", snapshot.NextID, snapshot.NextConversationID); err != nil {
		return err
	}
	return nil
}

func (s *SQLite) Load() (RunSnapshot, error) {
	result := RunSnapshot{Runs: map[string]writing.Run{}, Conversations: map[string]writing.Conversation{}}
	err := s.db.QueryRow("SELECT next_run_id,next_conversation_id FROM app_state WHERE id=1").Scan(&result.NextID, &result.NextConversationID)
	if err == sql.ErrNoRows {
		return result, os.ErrNotExist
	}
	if err != nil {
		return result, err
	}
	load := func(query string, consume func([]byte) error) error {
		rows, err := s.db.Query(query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var data []byte
			if err := rows.Scan(&data); err != nil {
				return err
			}
			if err := consume(data); err != nil {
				return fmt.Errorf("decode database row: %w", err)
			}
		}
		return rows.Err()
	}
	if err = load("SELECT metadata FROM conversations", func(data []byte) error {
		var c writing.Conversation
		if e := json.Unmarshal(data, &c); e != nil {
			return e
		}
		c.Messages = []writing.Message{}
		result.Conversations[c.ID] = c
		return nil
	}); err != nil {
		return result, err
	}
	// The conversation key is stored separately from the message DTO.
	rows, err := s.db.Query("SELECT conversation_id,payload FROM messages ORDER BY conversation_id,seq")
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var id string
		var data []byte
		if err = rows.Scan(&id, &data); err != nil {
			break
		}
		var m writing.Message
		if err = json.Unmarshal(data, &m); err != nil {
			break
		}
		c := result.Conversations[id]
		c.Messages = append(c.Messages, m)
		result.Conversations[id] = c
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return result, err
	}
	err = load("SELECT payload FROM runs", func(data []byte) error {
		var r writing.Run
		if e := json.Unmarshal(data, &r); e != nil {
			return e
		}
		result.Runs[r.ID] = r
		return nil
	})
	return result, err
}
