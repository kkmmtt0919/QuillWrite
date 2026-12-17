package webresearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDeepSeekRankingSignals(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"title": "电影新闻", "url": "https://example.com/low", "rerank_score": 0.2, "authority": 4},
			{"title": "电影新闻", "url": "https://example.com/high", "rerank_score": 2.8, "authority": 0},
			{"title": "电影新闻", "url": "https://example.com/unknown", "authority": -1},
		}})
	}))
	defer server.Close()
	client := NewClient("")
	client.DeepSeekAPIKey = "test"
	client.deepSeekBaseURL = server.URL
	items, err := client.Search(context.Background(), "电影新闻", true, 8)
	if err != nil || len(items) != 3 {
		t.Fatalf("search: %v, %+v", err, items)
	}
	if items[1].RerankScore == nil || items[1].Authority == nil || items[2].Authority != nil || items[2].RerankScore != nil {
		t.Fatal("provider signals not mapped correctly")
	}
	for i := range items {
		score(&items[i], "电影新闻", true)
	}
	if items[1].RankScore <= items[0].RankScore {
		t.Fatal("authority outweighed relevance")
	}
	if items[1].RecentConfirmed || isRecent(time.Now().AddDate(0, 0, -31).Format(time.RFC3339), true) {
		t.Fatal("unknown or old dates must not be marked recent")
	}
}

func TestCitationsRequireBodyAndReflectCurrentReply(t *testing.T) {
	session := &Session{Sources: []Source{
		{ID: "W1", ReadStatus: "read", Excerpt: strings.Repeat("正文", 80), Used: true},
		{ID: "W2", ReadStatus: "read", Excerpt: "搜索摘要"},
	}}
	warnings := ApplyCitations(session, "引用 [W2]")
	if session.Sources[0].Used || session.Sources[1].Used || len(warnings) != 1 || ContextText(session) == "" {
		t.Fatal("invalid citation or stale used flag")
	}
	if strings.Contains(ContextText(session), "[W2]") {
		t.Fatal("short excerpt entered context")
	}
}
