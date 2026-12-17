package writing

type Conversation struct {
	ActiveRunID string          `json:"active_run_id,omitempty"`
	Memory      *MemorySettings `json:"memory,omitempty"`
	TitleEdited bool            `json:"title_edited,omitempty"`
	OwnerID     string          `json:"owner_id,omitempty"`
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
	Messages    []Message       `json:"messages"`
}

// Messages are persisted history; context selection excludes pending/error turns.
type Message struct {
	ID             string `json:"id"`
	ClientID       string `json:"client_id,omitempty"`
	Role           string `json:"role"`
	Content        string `json:"content"`
	Kind           string `json:"kind,omitempty"`
	RunID          string `json:"run_id,omitempty"`
	OutlineVersion int    `json:"outline_version,omitempty"`
}

type MemorySettings struct {
	Enabled     bool `json:"enabled"`
	RecentTurns int  `json:"recent_turns"`
}

func (c Conversation) MemorySettings() MemorySettings {
	if c.Memory == nil {
		return MemorySettings{Enabled: true, RecentTurns: 6}
	}
	return *c.Memory
}
