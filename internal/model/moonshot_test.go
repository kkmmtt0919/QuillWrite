package model

import (
	"strings"
	"testing"
)

func TestParseIntentDecisionMaterialRoles(t *testing.T) {
	decision, err := parseIntentDecision(`{"intent":"rewrite","base_material":1,"reference_materials":[2],"clarification":""}`, 2)
	if err != nil || decision.Intent != "rewrite" || decision.BaseMaterial != 1 || len(decision.ReferenceMaterials) != 1 || decision.ReferenceMaterials[0] != 2 {
		t.Fatalf("材料角色解析错误：%+v，%v", decision, err)
	}
	if _, err := parseIntentDecision(`{"intent":"rewrite","base_material":3}`, 2); err == nil {
		t.Fatal("应拒绝不存在的底稿编号")
	}
}

func TestParseRewriteMaterials(t *testing.T) {
	for _, tc := range []struct {
		name, response               string
		hasSource                    bool
		wantBase                     int
		wantClarification, wantError bool
	}{
		{"attachment base", `{"base_material":1,"reference_materials":[2],"clarification":""}`, false, 1, false, false},
		{"independent source", `{"base_material":0,"reference_materials":[2],"clarification":""}`, true, 0, false, false},
		{"explicit override", `{"base_material":1,"reference_materials":[2],"clarification":""}`, true, 1, false, false},
		{"ask", `{"base_material":0,"reference_materials":[],"clarification":"  改哪份？  "}`, false, 0, true, false},
		{"missing base without question", `{"base_material":0,"reference_materials":[],"clarification":""}`, false, 0, true, false},
		{"invalid base", `{"base_material":3,"reference_materials":[],"clarification":""}`, false, 0, false, true},
		{"negative base", `{"base_material":-1,"reference_materials":[],"clarification":""}`, false, 0, false, true},
		{"invalid reference", `{"base_material":1,"reference_materials":[3],"clarification":""}`, false, 0, false, true},
		{"zero reference", `{"base_material":1,"reference_materials":[0],"clarification":""}`, false, 0, false, true},
		{"base also reference", `{"base_material":1,"reference_materials":[1],"clarification":""}`, false, 0, false, true},
		{"missing fields", `{}`, true, 0, false, true},
		{"null references", `{"base_material":0,"reference_materials":null,"clarification":""}`, true, 0, false, true},
		{"wrong type", `{"base_material":"1","reference_materials":[],"clarification":""}`, false, 0, false, true},
		{"malformed", `not JSON`, false, 0, false, true},
		{"fenced", "```json\n{\"base_material\":1,\"reference_materials\":[2],\"clarification\":\"\"}\n```", false, 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roles, err := parseRewriteMaterials(tc.response, tc.hasSource, 2)
			if (err != nil) != tc.wantError {
				t.Fatalf("error=%v", err)
			}
			if err != nil {
				return
			}
			if roles.BaseMaterial != tc.wantBase || (roles.Clarification != "") != tc.wantClarification || roles.Clarification != strings.TrimSpace(roles.Clarification) {
				t.Fatalf("unexpected roles: %+v", roles)
			}
		})
	}
}

func TestLocalizedIntentLabels(t *testing.T) {
	for _, label := range []string{"create", "rewrite", "synthesize", "chat", "unclear", "writing", "polish", "shorten", "expand", "extract_points"} {
		t.Run(label, func(t *testing.T) {
			_, err := parseIntentDecision(`{"intent":"`+label+`","base_material":0,"reference_materials":[]}`, 0)
			valid := label == "create" || label == "rewrite" || label == "synthesize" || label == "chat" || label == "unclear"
			if (err == nil) != valid {
				t.Fatalf("label=%s, err=%v", label, err)
			}
		})
	}
}
