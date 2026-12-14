package memory

import (
	"errors"
	"strings"
	"unicode/utf8"
)

var ErrInvalid = errors.New("记忆内容无效：名称1至40字、内容1至300字，类型须为偏好或个人信息，适用范围须为通用或写作")
var ErrNotFound = errors.New("记忆不存在")
var ErrLimit = errors.New("长期记忆最多保存100条，请先整理已有记忆")

type Entry struct {
	ID                   string `json:"id"`
	Kind                 string `json:"kind"`
	Scope                string `json:"scope"`
	Key                  string `json:"key"`
	Value                string `json:"value"`
	SourceConversationID string `json:"source_conversation_id,omitempty"`
	SourceMessageID      string `json:"source_message_id,omitempty"`
	SourceAvailable      bool   `json:"source_available"`
	CreatedAt            string `json:"created_at"`
	UpdatedAt            string `json:"updated_at"`
}
type Input struct {
	Kind  string `json:"kind"`
	Scope string `json:"scope"`
	Key   string `json:"key"`
	Value string `json:"value"`
}
type Change struct {
	Action               string
	ID                   string
	Input                Input
	IDs                  []string
	SourceConversationID string
	SourceMessageID      string
}
type Repository interface {
	ListMemories(owner string) ([]Entry, error)
	MemoryEnabled(owner string) (bool, error)
	SetMemoryEnabled(owner string, enabled bool) error
	ApplyMemory(owner string, change Change) (Entry, error)
}

func Normalize(in Input) (Input, error) {
	in.Key = strings.ToLower(strings.Join(strings.Fields(in.Key), " "))
	in.Value = strings.TrimSpace(in.Value)
	if (in.Kind != "preference" && in.Kind != "profile") || (in.Scope != "general" && in.Scope != "writing") || in.Key == "" || utf8.RuneCountInString(in.Key) > 40 || in.Value == "" || utf8.RuneCountInString(in.Value) > 300 {
		return in, ErrInvalid
	}
	return in, nil
}

// Select returns whole records under a separate, bounded personalization budget.
// Task material is never searched or mined for personal information.
func Select(entries []Entry, query, intent string) []Entry {
	var result []Entry
	budget := 1200
	personal := strings.Contains(query, "我") || strings.Contains(query, "个人")
	for _, e := range entries {
		if e.Scope == "writing" && intent == "chat" {
			relevant := false
			for _, word := range []string{"写作", "文风", "文章", "稿", "文案", "风格", "偏好"} {
				if strings.Contains(query, word) {
					relevant = true
					break
				}
			}
			if !relevant {
				continue
			}
		}
		if e.Kind == "profile" && !personal && !strings.Contains(strings.ToLower(query), e.Key) {
			continue
		}
		cost := len(e.Key) + len(e.Value) + 32
		if cost > budget {
			continue
		}
		budget -= cost
		result = append(result, e)
		if len(result) == 5 {
			break
		}
	}
	return result
}
func CommandCandidate(text string) bool {
	text = strings.Trim(text, " \t\r\n。！？?!")
	for _, exact := range []string{"你记住了什么", "你记住了什么？", "查看长期记忆", "列出长期记忆", "我的长期记忆"} {
		if text == exact {
			return true
		}
	}
	for _, prefix := range []string{"记住", "请记住", "帮我记住", "以后记住", "忘记", "请忘记", "帮我忘记", "不要再记住"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}
