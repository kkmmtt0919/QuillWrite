package httpapi

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

const materialDirectBudget = 9000

var publicCitation = regexp.MustCompile(`\[([0-9]+(?:\.[0-9]+)*)\]`)

// The browser receives attachment names and cited excerpts. Full extracted
// text remains on the server for generation and follow-up requests.
func publicRun(run writing.Run) writing.Run {
	r := writing.CloneRun(run)
	referenced := r.HasMaterialReferences || len(r.MaterialIDs) > 0
	if r.RequestInput != nil {
		referenced = referenced || len(r.RequestInput.SourceIDs) > 0 || len(r.RequestInput.TopicIDs) > 0
	}
	if !referenced {
		return r
	}
	for i := range r.Materials {
		r.Materials[i].Text = ""
	}
	if r.Action != "revise_draft" {
		r.Source = ""
	}
	cited := map[string]bool{}
	for _, match := range publicCitation.FindAllStringSubmatch(r.Result+"\n"+r.Outline, -1) {
		cited[match[1]] = true
	}
	seen := map[string]bool{}
	var excerpts []writing.EvidenceParagraph
	for _, p := range r.Evidence {
		if !cited[p.ID] && seen[p.Name] {
			continue
		}
		seen[p.Name] = true
		runes := []rune(p.Text)
		if len(runes) > 500 {
			p.Text = string(runes[:500]) + "…"
		}
		excerpts = append(excerpts, p)
	}
	r.Evidence = excerpts
	return r
}

func materialBytes(source string, files []writing.Material) int {
	n := len(source)
	for _, f := range files {
		n += len(f.Text) + len(f.Name) + 16
	}
	return n
}

func catalogFor(source string, files []writing.Material) string {
	var b strings.Builder
	if source != "" {
		fmt.Fprintf(&b, "独立原文，%d 字。\n", writing.MaterialCharacters(source))
	}
	for i, f := range files {
		fmt.Fprintf(&b, "附件 %d：%s，%d 字。\n", i+1, f.Name, writing.MaterialCharacters(f.Text))
	}
	return b.String()
}

func materialLines(parts []writing.EvidenceParagraph) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Location != "" {
			fmt.Fprintf(&b, "[%s] %s / %s\n%s\n\n", p.ID, p.Name, p.Location, p.Text)
		} else {
			fmt.Fprintf(&b, "[%s] %s\n%s\n\n", p.ID, p.Name, p.Text)
		}
	}
	return b.String()
}

// Summarize every batch, then reduce summaries until the final context fits.
// Source identifiers remain in the summaries for citation and later verification.
func summarizeMaterials(m model.Moonshot, request string, parts []writing.EvidenceParagraph) ([]writing.EvidenceParagraph, error) {
	for level := 0; level < 12; level++ {
		if len(materialLines(parts)) <= materialDirectBudget {
			return parts, nil
		}
		var next []writing.EvidenceParagraph
		for start := 0; start < len(parts); {
			end, size := start, 0
			for end < len(parts) {
				cost := len(parts[end].Text) + len(parts[end].Name) + len(parts[end].ID) + 12
				if end > start && size+cost > 12000 {
					break
				}
				size += cost
				end++
			}
			if size > 14000 {
				return nil, errors.New("单个材料片段过大，无法安全处理")
			}
			summary, err := m.SummarizeMaterialBatch(request, materialLines(parts[start:end]))
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(summary) == "" {
				return nil, errors.New("材料整理结果为空")
			}
			next = append(next, writing.EvidenceParagraph{ID: parts[start].ID, Name: parts[start].Name, Text: summary, MaterialKind: "summary"})
			start = end
		}
		if len(materialLines(next)) >= len(materialLines(parts)) {
			return nil, errors.New("材料整理未能缩小上下文，请缩小任务范围")
		}
		parts = next
	}
	return nil, errors.New("材料整理层数超过处理预算")
}

func taskEvidence(task writing.Run) []writing.EvidenceParagraph {
	if len(task.Evidence) > 0 {
		return task.Evidence
	}
	files := append([]writing.Material(nil), task.Materials...)
	if task.Source != "" && task.Intent != "rewrite" {
		files = append(files, writing.Material{Name: "独立原文", Text: task.Source})
	}
	return writing.CollectEvidence(files)
}

// For a specific question, include matching passages and their neighbors.
// Broad requests and uncertain matches use all-material batch summaries.
func selectQuestionEvidence(request string, parts []writing.EvidenceParagraph) []writing.EvidenceParagraph {
	if len(parts) == 0 {
		return nil
	}
	if strings.Contains(request, "总结") || strings.Contains(request, "汇总") || strings.Contains(request, "概括") || strings.Contains(request, "全文") {
		return nil
	}
	type score struct{ i, n int }
	var ranked []score
	runes := []rune(strings.ToLower(request))
	terms := map[string]bool{}
	for i := 0; i+1 < len(runes); i++ {
		if !unicode.IsSpace(runes[i]) && !unicode.IsSpace(runes[i+1]) {
			terms[string(runes[i:i+2])] = true
		}
	}
	tail := strings.Contains(request, "末段") || strings.Contains(request, "最后") || strings.Contains(request, "尾部")
	head := strings.Contains(request, "首段") || strings.Contains(request, "开头")
	for i, p := range parts {
		text := strings.ToLower(p.Text + " " + p.Name)
		n := 0
		for term := range terms {
			if strings.Contains(text, term) {
				n++
			}
		}
		if tail && i >= len(parts)-8 {
			n += 100
		}
		if head && i < 8 {
			n += 100
		}
		if n > 0 {
			ranked = append(ranked, score{i, n})
		}
	}
	if len(ranked) == 0 {
		return nil
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].n > ranked[j].n })
	chosen := map[int]bool{}
	size := 0
	for _, item := range ranked {
		for _, i := range []int{item.i, item.i - 1, item.i + 1} {
			if i < 0 || i >= len(parts) || chosen[i] {
				continue
			}
			cost := len(parts[i].Text) + len(parts[i].Name) + 16
			if size+cost > materialDirectBudget {
				continue
			}
			chosen[i] = true
			size += cost
		}
	}
	var result []writing.EvidenceParagraph
	for i, p := range parts {
		if chosen[i] {
			result = append(result, p)
		}
	}
	return result
}

func prepareMaterialTask(m model.Moonshot, task writing.Run, request string) (writing.Run, error) {
	start := time.Now()
	defer func() { logMaterialPreparation(time.Since(start)) }()
	parts := taskEvidence(task)
	reduced, err := summarizeMaterials(m, request, parts)
	if err != nil {
		return task, err
	}
	task.Evidence = reduced
	return task, nil
}

func logMaterialPreparation(elapsed time.Duration) {
	// No filenames or material content are included in timing logs.
	log.Printf("material_evidence elapsed_ms=%d", elapsed.Milliseconds())
}
