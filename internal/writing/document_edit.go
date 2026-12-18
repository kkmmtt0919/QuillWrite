package writing

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxSelectionRunes = 4000
const MaxReplacementRunes = 12000

var documentCitation = regexp.MustCompile(`\[(W[0-9]+|[0-9]+(?:\.[0-9]+)*)\]`)

// Selection uses Unicode code point offsets, with an exclusive end.
type Selection struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

func ValidateSelection(document string, selection Selection) error {
	runes := []rune(document)
	if selection.Start < 0 || selection.End <= selection.Start || selection.End > len(runes) ||
		selection.End-selection.Start > MaxSelectionRunes ||
		string(runes[selection.Start:selection.End]) != selection.Text || strings.TrimSpace(selection.Text) == "" {
		return fmt.Errorf("选区已变化或过长，请重新选取不超过 %d 个字符的正文。", MaxSelectionRunes)
	}
	// A citation must be selected as a whole or left outside the selection.
	for _, span := range documentCitation.FindAllStringIndex(document, -1) {
		start := utf8.RuneCountInString(document[:span[0]])
		end := utf8.RuneCountInString(document[:span[1]])
		if selection.Start > start && selection.Start < end || selection.End > start && selection.End < end {
			return fmt.Errorf("选区截断了引用，请完整选中引用编号。")
		}
	}
	return nil
}

// ReplaceSelection verifies citation identifiers against the original sources.
// Existing citations in the selection must remain attached to the replacement.
func ReplaceSelection(run Run, selection Selection, replacement string) (string, error) {
	if err := ValidateSelection(run.Result, selection); err != nil {
		return "", err
	}
	if strings.TrimSpace(replacement) == "" || replacement == selection.Text || utf8.RuneCountInString(replacement) > MaxReplacementRunes {
		return "", fmt.Errorf("修改建议为空、未变化或过长，请重新生成。")
	}
	allowed := map[string]bool{}
	for _, evidence := range run.Evidence {
		allowed[evidence.ID] = true
	}
	if run.Research != nil {
		for _, source := range run.Research.Sources {
			if source.ID != "" && source.ReadStatus == "read" && utf8.RuneCountInString(strings.TrimSpace(source.Excerpt)) >= 120 {
				allowed[source.ID] = true
			}
		}
	}
	required := map[string]int{}
	for _, marker := range documentCitation.FindAllStringSubmatch(selection.Text, -1) {
		required[marker[1]]++
	}
	for _, marker := range documentCitation.FindAllStringSubmatch(replacement, -1) {
		if !allowed[marker[1]] || required[marker[1]] <= 0 {
			return "", fmt.Errorf("修改建议包含无法核对的引用 %s。", marker[0])
		}
		required[marker[1]]--
	}
	for _, count := range required {
		if count > 0 {
			return "", fmt.Errorf("修改建议遗漏了选区中的引用，请重新生成。")
		}
	}
	runes := []rune(run.Result)
	result := string(runes[:selection.Start]) + replacement + string(runes[selection.End:])
	// A replacement may create a citation across the selection boundary.
	// Compare the complete document as well as the selected fragment.
	counts := map[string]int{}
	for _, marker := range documentCitation.FindAllStringSubmatch(run.Result, -1) {
		counts[marker[1]]++
	}
	for _, marker := range documentCitation.FindAllStringSubmatch(result, -1) {
		counts[marker[1]]--
	}
	for _, count := range counts {
		if count != 0 {
			return "", fmt.Errorf("修改建议改变了正文引用，请重新生成。")
		}
	}
	return result, nil
}

// SelectionReferences supplies only the sources cited in the selected text.
func SelectionReferences(run Run, selection Selection) string {
	wanted := map[string]bool{}
	for _, marker := range documentCitation.FindAllStringSubmatch(selection.Text, -1) {
		wanted[marker[1]] = true
	}
	var out strings.Builder
	for _, evidence := range run.Evidence {
		if wanted[evidence.ID] {
			text := []rune(evidence.Text)
			if len(text) > 600 {
				text = text[:600]
			}
			fmt.Fprintf(&out, "[%s] %s\n%s\n", evidence.ID, evidence.Name, string(text))
		}
	}
	if run.Research != nil {
		for _, source := range run.Research.Sources {
			if wanted[source.ID] && source.ReadStatus == "read" {
				text := []rune(source.Excerpt)
				if len(text) > 600 {
					text = text[:600]
				}
				fmt.Fprintf(&out, "[%s] %s\n%s\n", source.ID, source.Title, string(text))
			}
		}
	}
	return out.String()
}

func DocumentCitationWarnings(run Run, text string) []string {
	return citationWarnings(text, run.Evidence)
}
