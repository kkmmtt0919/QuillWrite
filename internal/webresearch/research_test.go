package webresearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchAndBudgetKeepOnlyRealWebCandidates(t *testing.T) {
	var queries []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("q"))
		if r.URL.Path != "/search" || r.URL.Query().Get("format") != "json" || r.URL.Query().Get("time_range") != "month" {
			t.Errorf("unexpected provider request: %s", r.URL.String())
		}
		json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{
			{"title": "Valid", "url": "https://example.com/article", "content": "新闻摘要"},
			{"title": "Unsafe", "url": "http://127.0.0.1/private", "content": "should be rejected"},
		}})
	}))
	defer provider.Close()
	client := NewClient(provider.URL)
	items, err := client.Search(context.Background(), "电影新闻", true, 8)
	if err != nil || len(items) != 1 || items[0].URL != "https://example.com/article" {
		t.Fatalf("search results = %+v, error = %v", items, err)
	}
	if len(queries) != 1 || queries[0] != "电影新闻" {
		t.Fatalf("unexpected queries: %v", queries)
	}
}

func TestResearchNeverExceedsFiveSearchCalls(t *testing.T) {
	count, fallbackCount := 0, 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rss" {
			fallbackCount++
			w.Header().Set("Content-Type", "application/rss+xml")
			w.Write([]byte(`<rss><channel></channel></rss>`))
			return
		}
		count++
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"results":[]}`))
	}))
	defer provider.Close()
	client := NewClient(provider.URL)
	client.bingRSSURL = provider.URL + "/rss"
	result := client.Research(context.Background(), "电影", Plan{NeedSearch: true, Queries: []string{"a", "b", "c", "d", "e", "f"}}, nil)
	if count != 5 || fallbackCount != 5 || result.SearchCount != 5 || result.Status != "empty" {
		t.Fatalf("budget not enforced: calls=%d, fallback calls=%d, session=%+v", count, fallbackCount, result)
	}
}

func TestBingRSSFallbackKeepsPublicCandidates(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		w.Write([]byte(`<rss><channel><item><title>电影新闻</title><link>https://example.com/article</link><description>新片上映</description></item><item><title>Private</title><link>http://127.0.0.1/private</link></item></channel></rss>`))
	}))
	defer provider.Close()
	client := NewClient("")
	client.bingRSSURL = provider.URL
	items, err := client.Search(context.Background(), "电影新闻", true, 8)
	if err != nil || len(items) != 1 || items[0].Provider != "bing_rss" || items[0].URL != "https://example.com/article" {
		t.Fatalf("fallback results = %+v, error = %v", items, err)
	}
}

func TestCitationUsesOnlyReadSourceAndKeepsOldIDs(t *testing.T) {
	old := &Session{Status: "complete", Sources: []Source{{ID: "W1", URL: "https://example.com/old", ReadStatus: "read"}}}
	newer := &Session{Status: "complete", Sources: []Source{{ID: "W1", URL: "https://example.com/new", ReadStatus: "read"}}}
	merged := Merge(old, newer)
	if len(merged.Sources) != 2 || merged.Sources[0].ID != "W1" || merged.Sources[1].ID != "W2" {
		t.Fatalf("citation identifiers changed: %+v", merged.Sources)
	}
	merged.Sources[1].ReadStatus = "unavailable"
	warnings := ApplyCitations(merged, "旧资料 [W1]，错误来源 [W2]，不存在 [W10]")
	if !merged.Sources[0].Used || merged.Sources[1].Used || len(warnings) != 2 {
		t.Fatalf("citation validation failed: sources=%+v warnings=%v", merged.Sources, warnings)
	}
}
