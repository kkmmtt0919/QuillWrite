package model

import (
	"encoding/json"
	"strings"

	"writing-workbench/internal/webresearch"
)

// PlanResearch decides whether external facts are useful and proposes a small
// set of distinct queries. The backend still owns the search budget.
func (m Moonshot) PlanResearch(request, intent string) (webresearch.Plan, error) {
	const prompt = `你是写作资料检索规划助手。只返回 JSON：{"need_search":true,"recent":false,"queries":["关键词1","关键词2"]}。
用户要求最新消息、电影/产品/事件/人物等可核查事实、外部观点或资料时，need_search=true；纯闲聊、虚构创作、只修改现有文字且不要求新增事实时为 false。
需要近期消息时 recent=true。查询词简短、不同角度，最多5个，包含事件或实体名；前三个用于初搜，其余用于结果不足时补搜。不要生成网址、网页标题或搜索结果。`
	input, _ := json.Marshal(map[string]string{"request": request, "intent": intent})
	answer, err := m.callWithEffort(prompt, string(input), "low")
	if err != nil {
		return webresearch.Plan{}, err
	}
	answer = strings.TrimSpace(answer)
	answer = strings.TrimSuffix(strings.TrimPrefix(answer, "```json"), "```")
	var plan webresearch.Plan
	if err := json.Unmarshal([]byte(strings.TrimSpace(answer)), &plan); err != nil {
		return webresearch.Plan{}, err
	}
	if plan.NeedSearch && len(plan.Queries) == 0 {
		plan.Queries = []string{request}
	}
	return plan, nil
}
