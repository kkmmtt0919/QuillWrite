package writing

import (
	"fmt"
	"regexp"
	"strings"
)

type EvidenceParagraph struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Text string `json:"text"`
}

var paragraphBreak = regexp.MustCompile(`\n[\t ]*\n`)
var citationMarker = regexp.MustCompile(`\[([0-9]+(?:\.[0-9]+)*)\]`)

func CollectEvidence(materials []Material) []EvidenceParagraph {
	var evidence []EvidenceParagraph
	for i, material := range materials {
		text := strings.ReplaceAll(material.Text, "\r\n", "\n")
		paragraph := 0
		for _, part := range paragraphBreak.Split(text, -1) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			paragraph++
			evidence = append(evidence, EvidenceParagraph{ID: fmt.Sprintf("%d.%d", i+1, paragraph), Name: material.Name, Text: part})
		}
	}
	return evidence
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
