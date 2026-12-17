package httpapi

import "strings"

// A question about supplied material stays local unless the user asks for
// external verification. Explicit opt-outs take precedence.
func materialWebRequested(request string) bool {
	request = strings.ToLower(request)
	for _, phrase := range []string{"不要联网", "不联网", "无需联网", "不用联网", "不要上网", "不要搜索", "不必搜索"} {
		if strings.Contains(request, phrase) {
			return false
		}
	}
	for _, phrase := range []string{"联网", "上网", "网上查", "外部核实", "外部验证", "查证", "核查", "搜索", "检索", "web search"} {
		if strings.Contains(request, phrase) {
			return true
		}
	}
	return false
}
