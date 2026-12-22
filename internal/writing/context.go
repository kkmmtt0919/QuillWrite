package writing

import (
	"fmt"
	"strings"
	"writing-workbench/internal/model"
	"writing-workbench/internal/webresearch"
)

// ActiveRun selects only successful writing state belonging to this conversation
// and owner. A chat turn or a failed edit never replaces a usable document.
func ActiveRun(c Conversation, runs map[string]Run) (Run, bool) {
	valid := func(r Run) bool {
		return r.ConversationID == c.ID && r.OwnerID == c.OwnerID && r.Intent != "chat" && (r.Status == "completed" || r.Status == "awaiting_outline_approval") && (r.Result != "" || r.Outline != "")
	}
	if r, ok := runs[c.ActiveRunID]; ok && valid(r) {
		return r, true
	}
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if r, ok := runs[c.Messages[i].RunID]; ok && valid(r) {
			return r, true
		}
	}
	return Run{}, false
}

func ContextFor(c Conversation, runs map[string]Run, includeTask bool) model.PromptContext {
	var ctx model.PromptContext
	startIndex := 0
	settings := c.MemorySettings()
	if !settings.Enabled {
		return ctx
	}
	if includeTask {
		if r, ok := ActiveRun(c, runs); ok {
			taskID := r.TaskID
			if taskID == "" {
				taskID = r.ID
			}
			for i, m := range c.Messages {
				if m.RunID == taskID {
					startIndex = i
					break
				}
			}
			ctx.OriginalRequest = r.OriginalRequest
			if ctx.OriginalRequest == "" {
				ctx.OriginalRequest = r.Topic
			}
			ctx.EffectiveRequest = r.EffectiveRequest
			if ctx.EffectiveRequest == "" {
				ctx.EffectiveRequest = r.Topic
			}
			ctx.Outline = r.Outline
			ctx.Materials = r.ContextMaterials()
			ctx.WebSources = webresearch.ContextText(r.Research)
			if r.Status == "completed" {
				ctx.Draft = r.Result
			}
		}
	}
	// Select complete successful exchanges, from newest backwards, then restore
	// chronological order. Large old turns are dropped, never partially sliced.
	var reversed [][2]model.ChatMessage
	budget := model.HistoryTokenBudget
	for i := len(c.Messages) - 1; i > startIndex && len(reversed) < settings.RecentTurns; i-- {
		a := c.Messages[i]
		if a.Role != "assistant" || (a.Kind != "reply" && a.Kind != "outline") {
			continue
		}
		u := c.Messages[i-1]
		if u.Role != "user" {
			continue
		}
		if r, ok := runs[a.RunID]; ok && (r.OwnerID != c.OwnerID || r.ConversationID != c.ID) {
			continue
		}
		content := a.Content
		if r, ok := runs[a.RunID]; ok && r.Intent != "chat" {
			content = "[已输出稿件或提纲；修改当前任务时以当前任务上下文中的版本为准。]"
		}
		cost := model.EstimateTokens(u.Content) + model.EstimateTokens(content) + 16
		if cost > budget {
			break
		}
		budget -= cost
		reversed = append(reversed, [2]model.ChatMessage{{Role: "user", Content: u.Content}, {Role: "assistant", Content: content}})
		i--
	}
	for i := len(reversed) - 1; i >= 0; i-- {
		ctx.History = append(ctx.History, reversed[i][:]...)
	}
	return ctx
}

func (r Run) Requirements() string {
	if r.EffectiveRequest != "" {
		return r.EffectiveRequest
	}
	return r.Topic
}

func (r Run) PromptContext(history model.PromptContext) model.PromptContext {
	history.OriginalRequest = r.OriginalRequest
	history.EffectiveRequest = r.Requirements()
	history.Outline = r.Outline
	history.Materials = r.ContextMaterials()
	history.WebSources = webresearch.ContextText(r.Research)
	if r.Action == "revise_draft" {
		history.Draft = r.Source
	} else {
		history.Draft = ""
	}
	return history
}

func (r Run) ContextMaterials() string {
	var b strings.Builder
	if len(r.Evidence) > 0 {
		for _, p := range r.Evidence {
			if p.Location != "" {
				fmt.Fprintf(&b, "[%s] %s / %s\n%s\n", p.ID, p.Name, p.Location, p.Text)
			} else {
				fmt.Fprintf(&b, "[%s] %s\n%s\n", p.ID, p.Name, p.Text)
			}
		}
	} else {
		for i, m := range r.Materials {
			fmt.Fprintf(&b, "[%d] %s\n%s\n", i+1, m.Name, m.Text)
		}
	}
	return b.String()
}
