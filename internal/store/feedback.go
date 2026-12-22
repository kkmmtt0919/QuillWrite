package store

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"writing-workbench/internal/feedback"
)

func (s *SQLite) SaveFeedback(owner string, input feedback.Input) (feedback.Entry, error) {
	input, err := input.Normalize()
	if err != nil || owner == "" {
		return feedback.Entry{}, feedback.ErrInvalid
	}
	var token [12]byte
	if _, err := rand.Read(token[:]); err != nil {
		return feedback.Entry{}, err
	}
	id := "FB-" + hex.EncodeToString(token[:])
	tx, err := s.db.Begin()
	if err != nil {
		return feedback.Entry{}, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO feedback(id,owner_id,request_id,kind,description,created_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(owner_id,request_id) DO NOTHING`, id, owner, input.RequestID, input.Kind, input.Description, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return feedback.Entry{}, err
	}
	var entry feedback.Entry
	err = tx.QueryRow(`SELECT id,owner_id,kind,description,created_at FROM feedback WHERE owner_id=? AND request_id=?`, owner, input.RequestID).
		Scan(&entry.ID, &entry.OwnerID, &entry.Kind, &entry.Description, &entry.CreatedAt)
	if err != nil {
		return feedback.Entry{}, err
	}
	if entry.Kind != input.Kind || entry.Description != input.Description {
		return feedback.Entry{}, feedback.ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return feedback.Entry{}, err
	}
	return entry, nil
}
