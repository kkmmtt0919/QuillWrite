package main

import (
    "encoding/json"
    "os"
)

type RunSnapshot struct {
    Runs   map[string]Route `json:"runs"`
    NextID int              `json:"next_id"`
}

func saveSnapshot(snapshot RunSnapshot) error {
    data, err := json.MarshalIndent(snapshot, "", "  ")
    if err != nil {
        return err
    }
    if err := os.WriteFile("runs.json.tmp", data, 0600); err != nil {
        return err
    }
    return os.Rename("runs.json.tmp", "runs.json")
}

func loadSnapshot() (RunSnapshot, error) {
    var snapshot RunSnapshot
    data, err := os.ReadFile("runs.json")
    if err != nil {
        return snapshot, err
    }
    err = json.Unmarshal(data, &snapshot)
    return snapshot, err
}