package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"writing-workbench/internal/writing"
)

// PrepareConversations upgrades legacy task-only snapshots and resolves pending
// message placeholders left by a restart. Existing task IDs/content are retained.
func PrepareConversations(snapshot *RunSnapshot) bool {
	changed := false
	if snapshot.Conversations == nil {
		snapshot.Conversations = map[string]writing.Conversation{}
		changed = true
	}
	if snapshot.NextConversationID < 1 {
		snapshot.NextConversationID = 1
		changed = true
	}
	// A reused run may have a previously approved outline or a failed draft.
	// Restore that usable state before marking the interrupted reply as an error.
	for id, run := range snapshot.Runs {
		if run.Status != "running" {
			continue
		}
		run.Status, run.Phase = "failed", "failed"
		run.Result = "上次生成因服务重启而中断，请重新提交。"
		if run.Intent == "create" && strings.TrimSpace(run.Outline) != "" {
			run.Result = "正文生成因服务重启而中断，可以按已确认的提纲重试。"
			c := snapshot.Conversations[run.ConversationID]
			for i, m := range c.Messages {
				if m.ID != run.ReplyMessageID || m.Kind != "pending" {
					continue
				}
				for j := i - 1; j >= 0; j-- {
					old := c.Messages[j]
					if old.RunID != id || old.Role != "assistant" || old.Kind == "cancelled" {
						continue
					}
					if old.Kind == "outline" && old.OutlineVersion == run.OutlineVersion {
						run.Status, run.Phase, run.Result, run.ReplyMessageID = "awaiting_outline_approval", "done", "", old.ID
					} else if old.Kind == "error" || old.Kind == "incomplete" {
						run.ReplyMessageID = old.ID
					}
					break
				}
				break
			}
		}
		snapshot.Runs[id] = run
		changed = true
	}
	ids := make([]string, 0, len(snapshot.Runs))
	for id := range snapshot.Runs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		run := snapshot.Runs[id]
		if run.ConversationID != "" || run.Intent == "" {
			continue
		}
		conversationID := fmt.Sprintf("c%d", snapshot.NextConversationID)
		snapshot.NextConversationID++
		for {
			if _, exists := snapshot.Conversations[conversationID]; !exists {
				break
			}
			conversationID = fmt.Sprintf("c%d", snapshot.NextConversationID)
			snapshot.NextConversationID++
		}
		title := []rune(strings.TrimSpace(run.Topic))
		if len(title) > 24 {
			title = title[:24]
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		content, kind, version := run.Result, "reply", 0
		if run.Status == "awaiting_outline_approval" {
			content, kind, version = run.Outline, "outline", run.OutlineVersion
		}
		if run.Status == "failed" {
			kind = "error"
		}
		replyID := conversationID + "-m2"
		snapshot.Conversations[conversationID] = writing.Conversation{ID: conversationID, OwnerID: run.OwnerID, Title: string(title), CreatedAt: now, UpdatedAt: now, Messages: []writing.Message{
			{ID: conversationID + "-m1", Role: "user", Content: run.Topic, RunID: id},
			{ID: replyID, Role: "assistant", Content: content, Kind: kind, RunID: id, OutlineVersion: version},
		}}
		run.ConversationID = conversationID
		run.ReplyMessageID = replyID
		snapshot.Runs[id] = run
		changed = true
	}
	for id, conversation := range snapshot.Conversations {
		for i := range conversation.Messages {
			message := &conversation.Messages[i]
			if message.Kind != "pending" {
				continue
			}
			message.Kind = "error"
			message.Content = "上次处理因服务重启而中断，请重新发送。"
			if run, ok := snapshot.Runs[message.RunID]; ok && run.Result != "" {
				message.Content = run.Result
			}
			changed = true
		}
		snapshot.Conversations[id] = conversation
	}
	for id, run := range snapshot.Runs {
		if run.TaskID != "" {
			continue
		}
		run.TaskID = run.ID
		run.OriginalRequest = run.Topic
		run.EffectiveRequest = run.Topic
		if run.Intent != "chat" && run.Status == "completed" && run.Result != "" {
			run.DocumentVersion = 1
		}
		snapshot.Runs[id] = run
		changed = true
	}
	for id, c := range snapshot.Conversations {
		if c.ActiveRunID != "" {
			continue
		}
		if run, ok := writing.ActiveRun(c, snapshot.Runs); ok {
			c.ActiveRunID = run.ID
			snapshot.Conversations[id] = c
			changed = true
		}
	}
	return changed
}
