package webresearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeepSeekResearchFetchAndFailure(t *testing.T) {
	fail := false
	searches, fetches := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			searches++
			var body struct {
				Query   string `json:"query"`
				Count   int    `json:"count"`
				Content bool   `json:"need_content"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || !strings.Contains(body.Query, "after:") || body.Count != 8 || !body.Content {
				t.Error("invalid search request")
			}
			if fail {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{{"title": "电影新闻", "url": "https://example.com/news", "summary": "电影新闻报道"}}})
		case "/fetch":
			fetches++
			json.NewEncoder(w).Encode(map[string]string{"title": "电影新闻", "content": strings.Repeat("电影新闻报道介绍影片上映时间和制作背景。", 12)})
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer server.Close()
	client := NewClient("")
	client.DeepSeekAPIKey = "test-key"
	client.deepSeekBaseURL = server.URL
	plan := Plan{NeedSearch: true, Recent: true, Queries: []string{"电影新闻"}}
	var progress []Progress
	result := client.Research(context.Background(), "电影新闻", plan, func(p Progress) { progress = append(progress, p) })
	if result.Status != "complete" || len(result.Sources) == 0 || result.Sources[0].ID == "" || result.Sources[0].RecentConfirmed || fetches == 0 {
		t.Fatalf("unexpected research result: %+v", result)
	}
	if len(progress) < 3 || progress[0].Stage != "searching" || progress[0].Candidates != 1 || progress[0].Read != 0 ||
		progress[len(progress)-1] != (Progress{Stage: "reading", Candidates: 1, Read: 1}) {
		t.Fatalf("incorrect progress: %+v", progress)
	}
	fail = true
	result = client.Research(context.Background(), "电影新闻", plan)
	if result.Status != "failed" || len(result.Sources) != 0 || searches == 0 {
		t.Fatalf("failure was not surfaced: %+v", result)
	}
	if isRecent("", true) || isRecent(time.Now().AddDate(0, 0, -40).Format(time.RFC3339), true) || !isRecent(time.Now().Add(-time.Hour).Format(time.RFC3339), true) {
		t.Error("incorrect recent date classification")
	}
}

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
	var count, fallbackCount atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rss" {
			fallbackCount.Add(1)
			w.Header().Set("Content-Type", "application/rss+xml")
			w.Write([]byte(`<rss><channel></channel></rss>`))
			return
		}
		count.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"results":[]}`))
	}))
	defer provider.Close()
	client := NewClient(provider.URL)
	client.bingRSSURL = provider.URL + "/rss"
	result := client.Research(context.Background(), "电影", Plan{NeedSearch: true, Queries: []string{"a", "b", "c", "d", "e", "f"}})
	if count.Load() != 5 || fallbackCount.Load() != 5 || result.SearchCount != 5 || result.Status != "empty" {
		t.Fatalf("budget not enforced: calls=%d, fallback calls=%d, session=%+v", count.Load(), fallbackCount.Load(), result)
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

func TestDeepSeekSearchUsesServerContentAndDate(t *testing.T) {
	searchCalls, fetchCalls := 0, 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("missing DeepSeek authentication")
		}
		switch r.URL.Path {
		case "/search":
			searchCalls++
			var input struct {
				Query       string `json:"query"`
				NeedContent bool   `json:"need_content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || !input.NeedContent || input.Query == "" {
				t.Errorf("bad search input: %+v, %v", input, err)
			}
			json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"title": "电影报道", "url": "https://example.com/article", "snippet": "电影新闻", "content": "电影新闻。" + strings.Repeat("这是一篇完整的电影报道，内容包括上映时间与相关背景。", 8), "date": "2026-12-15T08:00:00Z"}}})
		case "/fetch":
			fetchCalls++
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer provider.Close()
	client := NewClient("")
	client.DeepSeekAPIKey = "test-key"
	client.deepSeekBaseURL = provider.URL
	items, err := client.Search(context.Background(), "电影新闻", true, 8)
	if err != nil || len(items) != 1 || items[0].Provider != "deepseek" || items[0].ReadStatus != "read" || items[0].PublishedAt == "" || searchCalls != 1 || fetchCalls != 0 {
		t.Fatalf("DeepSeek results = %+v, err=%v, search=%d, fetch=%d", items, err, searchCalls, fetchCalls)
	}
}

func TestCitationUsesOnlyReadSourceAndKeepsOldIDs(t *testing.T) {
	old := &Session{Status: "complete", Sources: []Source{{ID: "W1", URL: "https://example.com/old", ReadStatus: "read", Excerpt: strings.Repeat("原文内容", 40)}}}
	newer := &Session{Status: "complete", Sources: []Source{{ID: "W1", URL: "https://example.com/new", ReadStatus: "read", Excerpt: strings.Repeat("原文内容", 40)}}}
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
