package httpapi

import (
	"strings"
	"testing"
)

func TestDecodeBaiduTrends(t *testing.T) {
	feed := `{"data":{"cards":[{"content":[{"content":[
		{"isTop":true,"word":"置顶"},
		{"index":1,"word":"第一条","url":"https://m.baidu.com/s?word=first"},
		{"index":2,"word":"第二条","url":"javascript:alert(1)"}
	]}]}]}}`
	items, err := decodeBaiduTrends(strings.NewReader(feed))
	if err != nil || len(items) != 2 {
		t.Fatalf("items=%v, err=%v", items, err)
	}
	if items[0].Title != "第一条" || items[0].Rank != 1 || items[0].URL != "https://m.baidu.com/s?word=first" ||
		items[1].Rank != 2 || !strings.HasPrefix(items[1].URL, "https://www.baidu.com/s?wd=") {
		t.Fatalf("unexpected entries: %v", items)
	}
}
