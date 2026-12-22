package writing

import "writing-workbench/internal/webresearch"

type Material struct {
	Name  string `json:"name"`
	Text  string `json:"text"`
	Bytes int    `json:"bytes,omitempty"`
}

type Run struct {
	QuotaIssue            *QuotaIssue           `json:"quota_issue,omitempty"`
	QuotaTruncated        bool                  `json:"quota_truncated,omitempty"`
	DocumentChange        *DocumentChange       `json:"document_change,omitempty"`
	TaskID                string                `json:"task_id,omitempty"`
	ParentRunID           string                `json:"parent_run_id,omitempty"`
	OriginalRequest       string                `json:"original_request,omitempty"`
	EffectiveRequest      string                `json:"effective_request,omitempty"`
	Action                string                `json:"action,omitempty"`
	DocumentVersion       int                   `json:"document_version,omitempty"`
	OwnerID               string                `json:"owner_id,omitempty"`
	ID                    string                `json:"id"`
	ConversationID        string                `json:"conversation_id,omitempty"`
	ReplyMessageID        string                `json:"reply_message_id,omitempty"`
	RequestHash           string                `json:"request_hash,omitempty"`
	RetryInput            *CreateRunInput       `json:"retry_input,omitempty"`
	RequestInput          *CreateRunInput       `json:"request_input,omitempty"`
	Phase                 string                `json:"phase,omitempty"`
	Status                string                `json:"status"`
	Result                string                `json:"result"`
	Topic                 string                `json:"topic"`
	Intent                string                `json:"intent"`
	Genre                 string                `json:"genre,omitempty"`
	TargetWords           int                   `json:"target_words,omitempty"`
	WritingMode           string                `json:"writing_mode,omitempty"`
	Source                string                `json:"source,omitempty"`
	Outline               string                `json:"outline,omitempty"`
	OutlineVersion        int                   `json:"outline_version"`
	PreviousOutline       string                `json:"previous_outline,omitempty"`
	OutlineHistory        []OutlineHistoryEntry `json:"outline_history,omitempty"`
	OutlineChanges        string                `json:"outline_changes,omitempty"`
	Materials             []Material            `json:"materials,omitempty"`
	MaterialIDs           []string              `json:"material_ids,omitempty"`
	HasMaterialReferences bool                  `json:"has_material_references,omitempty"`
	Evidence              []EvidenceParagraph   `json:"evidence,omitempty"`
	CitationWarnings      []string              `json:"citation_warnings,omitempty"`
	Research              *webresearch.Session  `json:"research,omitempty"`
}
type QuotaIssue struct {
	Resource string `json:"resource"`
	Reason   string `json:"reason"`
	ResetAt  int64  `json:"reset_at"`
	Action   string `json:"action"`
}

// DocumentChange records an accepted selection edit or a restored version.
type DocumentChange struct {
	Kind        string `json:"kind"`
	OperationID string `json:"operation_id"`
	RequestHash string `json:"request_hash"`
	SourceRunID string `json:"source_run_id"`
	Start       int    `json:"start,omitempty"`
	End         int    `json:"end,omitempty"`
}

type OutlineHistoryEntry struct {
	Version int    `json:"version"`
	Text    string `json:"text"`
}

type CreateRunInput struct {
	ClientMessageID       string     `json:"client_message_id,omitempty"`
	NewTask               bool       `json:"new_task,omitempty"`
	RequestedWritingMode  string     `json:"requested_writing_mode,omitempty"`
	QuickKind             string     `json:"quick_kind,omitempty"`
	QuickOption           string     `json:"quick_option,omitempty"`
	TargetRunID           string     `json:"target_run_id,omitempty"`
	TargetDocumentVersion int        `json:"target_document_version,omitempty"`
	ConversationID        string     `json:"conversation_id,omitempty"`
	Topic                 string     `json:"topic"`
	Source                string     `json:"source"`
	Materials             []Material `json:"materials,omitempty"`
	MaterialIDs           []string   `json:"material_ids,omitempty"`
	SourceIDs             []string   `json:"source_ids,omitempty"`
	TopicIDs              []string   `json:"topic_ids,omitempty"`
}
