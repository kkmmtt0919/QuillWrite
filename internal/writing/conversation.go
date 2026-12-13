package writing

type Conversation struct {
	TitleEdited bool      `json:"title_edited,omitempty"`
	OwnerID     string    `json:"owner_id,omitempty"`
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	CreatedAt   string    `json:"created_at"`
	UpdatedAt   string    `json:"updated_at"`
	Messages    []Message `json:"messages"`
}

// Messages are display history, never automatic model context.
type Message struct {
	ID             string `json:"id"`
	Role           string `json:"role"`
	Content        string `json:"content"`
	Kind           string `json:"kind,omitempty"`
	RunID          string `json:"run_id,omitempty"`
	OutlineVersion int    `json:"outline_version,omitempty"`
}
