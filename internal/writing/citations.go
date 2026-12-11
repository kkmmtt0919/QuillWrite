package writing

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type EvidenceParagraph struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Text         string `json:"text"`
	MaterialKind string `json:"material_kind,omitempty"`
	// Start and End are zero-based rune offsets [Start, End) in the original material.
	Start int `json:"start"`
	End   int `json:"end"`
}

var paragraphBreak = regexp.MustCompile(`\r?\n[\t ]*\r?\n`)
var citationMarker = regexp.MustCompile(`\[([0-9]+(?:\.[0-9]+)*)\]`)

func CollectEvidence(materials []Material) []EvidenceParagraph {
	var evidence []EvidenceParagraph
	for i, material := range materials {
		kind := "short"
		if MaterialCharacters(material.Text) >= ShortMaterialCharacters {
			kind = "long"
		}
		sequence := 0
		appendSpan := func(start, end int) {
			part := strings.TrimSpace(material.Text[start:end])
			if part == "" {
				return
			}
			start += strings.Index(material.Text[start:end], part)
			end = start + len(part)
			sequence++
			evidence = append(evidence, EvidenceParagraph{
				ID: fmt.Sprintf("%d.%d", i+1, sequence), Name: material.Name, Text: part,
				MaterialKind: kind, Start: utf8.RuneCountInString(material.Text[:start]),
				End: utf8.RuneCountInString(material.Text[:end]),
			})
		}
		if kind == "long" {
			splitLongEvidence(material.Text, appendSpan)
			continue
		}
		start := 0
		for _, separator := range paragraphBreak.FindAllStringIndex(material.Text, -1) {
			appendSpan(start, separator[0])
			start = separator[1]
		}
		appendSpan(start, len(material.Text))
	}
	return evidence
}

// Keep all text in original order. Prefer a sentence/line boundary within each
// bounded window; use a rune boundary when a single sentence is too long.
func splitLongEvidence(text string, appendSpan func(int, int)) {
	for start := 0; start < len(text); {
		end, boundary, count := start, start, 0
		for position := start; position < len(text); {
			r, width := utf8.DecodeRuneInString(text[position:])
			end = position + width
			position = end
			if !unicode.IsSpace(r) {
				count++
			}
			if strings.ContainsRune("。！？!?；;\n", r) {
				boundary = end
			}
			if count == MaxEvidenceCharacters {
				break
			}
		}
		if end < len(text) && boundary > start {
			end = boundary
		}
		appendSpan(start, end)
		start = end
	}
}

func citationWarnings(draft string, evidence []EvidenceParagraph) []string {
	known := make(map[string]bool, len(evidence))
	for _, p := range evidence {
		known[p.ID] = true
	}
	var warnings []string
	markers := citationMarker.FindAllStringSubmatch(draft, -1)
	if len(markers) == 0 {
		return []string{"稿件没有段落引用"}
	}
	for _, marker := range markers {
		if !known[marker[1]] {
			warnings = append(warnings, "找不到引用 "+marker[0])
			known[marker[1]] = true
		}
	}
	return warnings
}
