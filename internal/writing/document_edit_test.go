package writing

import (
	"strings"
	"testing"
)

func TestSelectionUsesCodePointsAndPreservesOtherText(t *testing.T) {
	run := Run{Result: "🙂第一句。重复句。\n第二段🙂重复句。[1.1]结尾", Evidence: []EvidenceParagraph{{ID: "1.1", Text: "依据"}}}
	runes := []rune(run.Result)
	start := strings.LastIndex(run.Result, "重复句。")
	start = len([]rune(run.Result[:start]))
	selection := Selection{Start: start, End: start + 4, Text: "重复句。"}
	result, err := ReplaceSelection(run, selection, "改写句。")
	if err != nil || result != "🙂第一句。重复句。\n第二段🙂改写句。[1.1]结尾" {
		t.Fatalf("replacement %q, %v", result, err)
	}
	if string(runes[:start])+string(runes[start+4:]) != strings.Replace(result, "改写句。", "", 1) {
		t.Fatal("text outside selection changed")
	}
	cross := Selection{Start: 2, End: 13, Text: string(runes[2:13])}
	if _, err := ReplaceSelection(run, cross, "跨段修改"); err != nil {
		t.Fatal("cross-paragraph selection", err)
	}
}

func TestSelectionRejectsInvalidRangesAndCitations(t *testing.T) {
	run := Run{Result: "说明[1.1]和[W1]。", Evidence: []EvidenceParagraph{{ID: "1.1"}}}
	for _, selection := range []Selection{
		{Start: -1, End: 2, Text: "说明"},
		{Start: 0, End: 2, Text: "错误"},
		{Start: 2, End: 4, Text: "[1"},
		{Start: 0, End: 100, Text: "说明"},
	} {
		if ValidateSelection(run.Result, selection) == nil {
			t.Fatalf("accepted %+v", selection)
		}
	}
	selection := Selection{Start: 0, End: 7, Text: "说明[1.1]"}
	for _, replacement := range []string{"", "说明[1.1]", "改写", "改写[9.9]", "改写[W1]"} {
		if _, err := ReplaceSelection(run, selection, replacement); err == nil {
			t.Fatalf("accepted %q", replacement)
		}
	}
	if result, err := ReplaceSelection(run, selection, "改写[1.1]"); err != nil || result != "改写[1.1]和[W1]。" {
		t.Fatalf("citation replacement %q, %v", result, err)
	}
	if refs := SelectionReferences(run, selection); !strings.Contains(refs, "[1.1]") || strings.Contains(refs, "W1") {
		t.Fatal("wrong references", refs)
	}
	if _, err := ReplaceSelection(Run{Result: "[W1x]"}, Selection{Start: 3, End: 4, Text: "x"}, "]"); err == nil {
		t.Fatal("created a citation across the selection boundary")
	}
	cross := Run{Result: "第一段\n第二段[1.1]结尾", Evidence: []EvidenceParagraph{{ID: "1.1"}}}
	selected := "段\n第二段[1.1]"
	if result, err := ReplaceSelection(cross, Selection{Start: 2, End: 2 + len([]rune(selected)), Text: selected}, "部分[1.1]"); err != nil || result != "第一部分[1.1]结尾" {
		t.Fatalf("cross-paragraph citation: %q, %v", result, err)
	}
}
