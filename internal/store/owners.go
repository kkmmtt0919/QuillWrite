package store

import (
	"os"
)

// AssignLegacyOwner runs before the server accepts requests. Existing owners
// are retained, so restarting never imports another user's data into admin.
func AssignLegacyOwner(snapshot *RunSnapshot, adminID string) bool {
	if adminID == "" {
		return false
	}
	changed := false
	for id, c := range snapshot.Conversations {
		if c.OwnerID != "" {
			continue
		}
		c.OwnerID = adminID
		snapshot.Conversations[id] = c
		changed = true
	}
	for id, run := range snapshot.Runs {
		if run.OwnerID != "" {
			continue
		}
		run.OwnerID = adminID
		if c, ok := snapshot.Conversations[run.ConversationID]; ok {
			run.OwnerID = c.OwnerID
		}
		snapshot.Runs[id] = run
		changed = true
	}
	return changed
}

// Preserve the original bytes once, before the first ownership migration.
func BackupLegacySnapshot() error {
	data, err := os.ReadFile("runs.json")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := os.OpenFile("runs.pre-auth.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if writeErr != nil {
		os.Remove("runs.pre-auth.json")
		return writeErr
	}
	if closeErr != nil {
		os.Remove("runs.pre-auth.json")
		return closeErr
	}
	return nil
}
