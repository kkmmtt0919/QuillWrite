package model

import "testing"

func TestParseIntentDecisionMaterialRoles(t *testing.T) {
	decision, err := parseIntentDecision(`{"intent":"rewrite","base_material":1,"reference_materials":[2],"clarification":""}`, 2)
	if err != nil || decision.Intent != "rewrite" || decision.BaseMaterial != 1 || len(decision.ReferenceMaterials) != 1 || decision.ReferenceMaterials[0] != 2 {
		t.Fatalf("材料角色解析错误：%+v，%v", decision, err)
	}
	if _, err := parseIntentDecision(`{"intent":"rewrite","base_material":3}`, 2); err == nil {
		t.Fatal("应拒绝不存在的底稿编号")
	}
}
