package materials

import (
	"context"
	"sync"
	"time"
)

// MemoryRepository is useful for isolated handlers and tests.
type MemoryRepository struct {
	mu   sync.Mutex
	rows map[string]Reference
}

func NewMemoryRepository() *MemoryRepository { return &MemoryRepository{rows: map[string]Reference{}} }
func (m *MemoryRepository) PutMaterial(_ context.Context, r Reference) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, v := range m.rows {
		if !v.Expires.IsZero() && time.Now().After(v.Expires) {
			delete(m.rows, id)
		}
	}
	m.rows[r.ID] = r
	return nil
}
func (m *MemoryRepository) FindMaterial(_ context.Context, owner, cid, hash string) (Reference, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.Owner == owner && r.Conversation == cid && r.Hash == hash && (r.Expires.IsZero() || time.Now().Before(r.Expires)) {
			return r, nil
		}
	}
	return Reference{}, ErrReference
}
func (m *MemoryRepository) GetMaterial(_ context.Context, owner, cid, id string) (Reference, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.Owner != owner || r.Conversation != cid || (!r.Expires.IsZero() && time.Now().After(r.Expires)) {
		return Reference{}, ErrReference
	}
	return r, nil
}
func (m *MemoryRepository) KeepMaterial(_ context.Context, owner, cid, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.Owner != owner || r.Conversation != cid {
		return ErrReference
	}
	r.Expires = time.Time{}
	m.rows[id] = r
	return nil
}
func (m *MemoryRepository) DeleteMaterials(_ context.Context, owner, cid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.rows {
		if r.Owner == owner && r.Conversation == cid {
			delete(m.rows, id)
		}
	}
	return nil
}
