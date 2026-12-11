package store

import (
	"encoding/json"
	"os"

	"writing-workbench/internal/writing"
)

type RunSnapshot struct {
	Runs               map[string]writing.Run          `json:"runs"`
	NextID             int                             `json:"next_id"`
	Conversations      map[string]writing.Conversation `json:"conversations,omitempty"`
	NextConversationID int                             `json:"next_conversation_id,omitempty"`
}

func SaveSnapshot(snapshot RunSnapshot) error {
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile("runs.json.tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename("runs.json.tmp", "runs.json")
}

func LoadSnapshot() (RunSnapshot, error) {
	var snapshot RunSnapshot
	data, err := os.ReadFile("runs.json")
	if err != nil {
		return snapshot, err
	}
	err = json.Unmarshal(data, &snapshot)
	return snapshot, err
}
