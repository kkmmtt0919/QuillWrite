package writing

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode"
)

func TestMaterialSizeBoundaries(t *testing.T) {
	if got := MaterialCharacters("中 A，\t\r\n\u3000😀"); got != 4 {
		t.Fatalf("characters=%d, want 4", got)
	}
	for _, size := range []int{1199, 1200, 1201} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			for _, multi := range []bool{false, true} {
				source := strings.Repeat("字", size)
				var materials []Material
				if multi {
					source = strings.Repeat("文", 200)
					materials = []Material{{Text: strings.Repeat("材", size-200)}}
				}
				err := ValidateMaterialSize(source, materials)
				if (err != nil) != (size > 1200) {
					t.Fatalf("multi=%v, error=%v", multi, err)
				}
				if err != nil && (!strings.Contains(err.Error(), "1201字") || !strings.Contains(err.Error(), "1200字") || !strings.Contains(err.Error(), "不会自动截断")) {
					t.Fatal(err)
				}
			}
		})
	}
	if err := ValidateMaterialSize(" \n", []Material{{Text: "\t\u3000"}}); err != nil {
		t.Fatal(err)
	}
}

func TestEvidenceLengthBoundariesAndLocations(t *testing.T) {
	for _, size := range []int{299, 300, 301} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			text := " \t" + strings.Repeat("中", size-1) + "😀\r\n"
			material := Material{Name: "材料.txt", Text: text}
			evidence := CollectEvidence([]Material{material})
			wantKind := "short"
			if size >= 300 {
				wantKind = "long"
			}
			if len(evidence) == 0 || evidence[0].MaterialKind != wantKind {
				t.Fatalf("evidence=%+v", evidence)
			}
			if size < 300 && len(evidence) != 1 {
				t.Fatalf("short text was split: %d", len(evidence))
			}
			if size >= 300 && len(evidence) != 3 {
				t.Fatalf("long chunks=%d, want 3", len(evidence))
			}
			checkEvidenceCoverage(t, []Material{material}, evidence)
		})
	}
}

func TestEvidenceParagraphsSentencesAndMixedMaterials(t *testing.T) {
	short := "  第一段。\r\n\r\n 第二段！ \r\n\r\n第三段？  "
	long := strings.Repeat("甲", 89) + "。\r\n\r\n" + strings.Repeat("乙", 130) + "；" + strings.Repeat("丙", 100)
	materials := []Material{{Name: "空白.txt", Text: "\r\n\t"}, {Name: "短文.txt", Text: short}, {Name: "长文.txt", Text: long}}
	got := CollectEvidence(materials)
	if len(got) < 6 || got[0].ID != "2.1" || got[2].ID != "2.3" || got[3].ID != "3.1" || got[3].Text != strings.Repeat("甲", 89)+"。" {
		t.Fatalf("paragraph/sentence split=%+v", got)
	}
	checkEvidenceCoverage(t, materials, got)
	// Metadata and original materials survive the same JSON encoding used by snapshots.
	payload, err := json.Marshal(Run{Materials: materials, Evidence: got})
	if err != nil {
		t.Fatal(err)
	}
	var restored Run
	if err := json.Unmarshal(payload, &restored); err != nil {
		t.Fatal(err)
	}
	checkEvidenceCoverage(t, restored.Materials, restored.Evidence)
	if warnings := citationWarnings("依据[2.1]与[3.1]，未知[3.99]。", got); len(warnings) != 1 || warnings[0] != "找不到引用 [3.99]" {
		t.Fatalf("warnings=%v", warnings)
	}
	if warnings := citationWarnings("无编号的稿件", got); len(warnings) != 1 {
		t.Fatalf("warnings=%v", warnings)
	}
}

func TestEvidenceManyShortParagraphsStayShort(t *testing.T) {
	material := Material{Name: "多段.txt", Text: strings.Repeat("一行。\n\n", 20)}
	got := CollectEvidence([]Material{material})
	if len(got) != 20 || got[0].MaterialKind != "short" {
		t.Fatalf("short paragraph count=%d", len(got))
	}
	checkEvidenceCoverage(t, []Material{material}, got)
}

func checkEvidenceCoverage(t *testing.T, materials []Material, evidence []EvidenceParagraph) {
	t.Helper()
	stripSpace := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, s)
	}
	for i, material := range materials {
		var reconstructed strings.Builder
		lastEnd, sequence := 0, 0
		for _, part := range evidence {
			if !strings.HasPrefix(part.ID, fmt.Sprintf("%d.", i+1)) {
				continue
			}
			sequence++
			runes := []rune(material.Text)
			if part.Start < lastEnd || part.End > len(runes) || part.Start >= part.End || part.ID != fmt.Sprintf("%d.%d", i+1, sequence) {
				t.Fatalf("invalid location/id: %+v", part)
			}
			if string(runes[part.Start:part.End]) != part.Text || part.Name != material.Name {
				t.Fatalf("source mismatch: %+v", part)
			}
			if part.MaterialKind == "long" && MaterialCharacters(part.Text) > 120 {
				t.Fatalf("oversize chunk: %+v", part)
			}
			reconstructed.WriteString(part.Text)
			lastEnd = part.End
		}
		if stripSpace(reconstructed.String()) != stripSpace(material.Text) {
			t.Fatalf("lost or duplicated material %d", i+1)
		}
	}
}
