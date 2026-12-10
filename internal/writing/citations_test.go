package writing

import "testing"

func TestParagraphCitations(t *testing.T) {
	evidence := CollectEvidence([]Material{
		{Name: "报告A.txt", Text: "范围\r\n\r\n预计同比增长 10%\r\n\r\n依据"},
		{Name: "报告B.txt", Text: "范围\n\n依据\n\n预计同比增长 4%"},
	})
	if len(evidence) != 6 || evidence[1].ID != "1.2" || evidence[1].Text != "预计同比增长 10%" || evidence[5].ID != "2.3" || evidence[5].Text != "预计同比增长 4%" {
		t.Fatalf("分段或编号不正确: %+v", evidence)
	}
	if warnings := citationWarnings("A 预计增长 10%[1.2]，B 预计增长 4%[2.3]。", evidence); len(warnings) != 0 {
		t.Fatalf("有效引用被拒绝: %v", warnings)
	}
	if warnings := citationWarnings("A 预计增长 10%[1.2]，未知[3.9]。", evidence); len(warnings) != 1 || warnings[0] != "找不到引用 [3.9]" {
		t.Fatalf("无效引用未被正确标记: %v", warnings)
	}
}
