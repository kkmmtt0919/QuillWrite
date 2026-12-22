package writing

import (
	"errors"
	"unicode"
)

const (
	ShortMaterialCharacters = 300
	MaxEvidenceCharacters   = 120
	MaxMaterialFiles        = 5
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

// ValidateMaterialSize limits attachment count. Text is processed within model budgets.
func ValidateMaterialSize(source string, materials []Material) error {
	if len(materials) > MaxMaterialFiles {
		return errors.New("每次最多添加 5 个文件。")
	}
	return nil
}
