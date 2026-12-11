package writing

import (
	"fmt"
	"unicode"
)

// Test-scale limits. Keep these together when moving to full-scale acceptance.
const (
	ShortMaterialCharacters = 300  // A short material has strictly fewer characters.
	MaxMaterialCharacters   = 1200 // Independent source plus all attachments.
	MaxEvidenceCharacters   = 120  // Maximum non-whitespace characters per long-text chunk.
)

func MaterialCharacters(text string) int {
	count := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	return count
}

// ValidateMaterialSize checks original inputs before classification or generation.
// It never truncates or changes the source or attachments.
func ValidateMaterialSize(source string, materials []Material) error {
	total := MaterialCharacters(source)
	for _, material := range materials {
		total += MaterialCharacters(material.Text)
	}
	if total > MaxMaterialCharacters {
		return fmt.Errorf("原文与附件合计%d字，超过测试版%d字上限（按非空白字符计，包含标点）。请缩短原文或减少附件后重试；材料不会自动截断。", total, MaxMaterialCharacters)
	}
	return nil
}
