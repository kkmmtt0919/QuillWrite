package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/model"
	"writing-workbench/internal/writing"
)

type douyinTestTransport func(*http.Request) (*http.Response, error)

func (f douyinTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func douyinResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestDouyinDecodingOnlyHotWordsAndSafeLinks(t *testing.T) {
	input := `{"status_code":0,"data":{"active_time":"2026-12-14 17:11:25","word_list":[
 {"word":"置顶","is_top":true},
 {"word":"推广","is_ad":1},
 {"word":"第一条","position":1,"sentence_id":"2804101"},
 {"word":"第一条","position":2,"sentence_id":"duplicate"},
 {"word":"中文 / #?","position":3,"sentence_id":"../../evil.example"},
 {"word":"数值编号","position":4,"sentence_id":7718039568046429494}
 ],"trending_list":[{"word":"不能混入上升榜"}]},"ad_search_list":[{"word":"不能混入广告"}]}`
	items, stamp, err := decodeDouyinTrends(strings.NewReader(input))
	if err != nil || len(items) != 3 || stamp != "2026-12-14T09:11:25Z" {
		t.Fatal(items, stamp, err)
	}
	if items[0].Rank != 1 || items[0].URL != "https://www.douyin.com/hot/2804101" || items[2].URL != "https://www.douyin.com/hot/7718039568046429494" {
		t.Fatal("rank/ID lost", items)
	}
	link, err := url.Parse(items[1].URL)
	if err != nil || link.Host != "www.douyin.com" || link.RawQuery != "" || !strings.HasPrefix(items[1].URL, "https://www.douyin.com/search/") {
		t.Fatal("unsafe fallback", items[1])
	}
	if text, _ := url.PathUnescape(strings.TrimPrefix(items[1].URL, "https://www.douyin.com/search/")); text != "中文 / #?" {
		t.Fatal("search title changed", text)
	}
	// Legacy first-party feed has a top-level list and no IDs or positions.
	items, _, err = decodeDouyinTrends(strings.NewReader(`{"status_code":0,"word_list":[{"word":"旧接口词"}]}`))
	if err != nil || len(items) != 1 || items[0].Rank != 1 {
		t.Fatal(items, err)
	}
	var words []map[string]any
	for i := 1; i <= 15; i++ {
		words = append(words, map[string]any{"word": strings.Repeat("词", i), "position": i})
	}
	payload, _ := json.Marshal(map[string]any{"status_code": 0, "data": map[string]any{"word_list": words}})
	items, _, err = decodeDouyinTrends(strings.NewReader(string(payload)))
	if err != nil || len(items) != 10 || items[9].Rank != 10 {
		t.Fatal("not top ten", items, err)
	}
	for _, bad := range []string{`{}`, `{"status_code":1,"data":{"word_list":[{"word":"失效"}]}}`, `{"status_code":0,"data":{"word_list":[]}}`, `<html>登录或验证</html>`, strings.Repeat("x", (2<<20)+1)} {
		if _, _, err := decodeDouyinTrends(strings.NewReader(bad)); err == nil {
			t.Fatal("invalid feed accepted")
		}
	}
}

func TestDouyinCacheFallbackStaleAndRecovery(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	calls := 0
	fail := false
	client := &http.Client{Transport: douyinTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("User-Agent") != "QuillWrite/1.0" {
			t.Fatal("unexpected request headers")
		}
		if fail {
			return douyinResponse(503, "unavailable"), nil
		}
		return douyinResponse(200, `{"status_code":0,"data":{"word_list":[{"word":"实时榜单","sentence_id":"12"}]}}`), nil
	})}
	handler := newDouyinTrendsHandler(client, func() time.Time { return now })
	request := func() douyinTrendSnapshot {
		t.Helper()
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", "/api/trends/douyin", nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		var s douyinTrendSnapshot
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := request()
	request()
	if calls != 1 {
		t.Fatal("cache did not avoid duplicate calls", calls)
	}
	now = now.Add(6 * time.Minute)
	fail = true
	stale := request()
	if calls != 3 || !stale.Stale || !stale.FetchedAt.Equal(first.FetchedAt) || stale.Items[0].Title != first.Items[0].Title {
		t.Fatal("failed refresh lost previous snapshot", calls, stale)
	}
	request()
	if calls != 3 {
		t.Fatal("failure cooldown ignored")
	}
	now = now.Add(31 * time.Second)
	fail = false
	fresh := request()
	if fresh.Stale || !fresh.FetchedAt.After(first.FetchedAt) || calls != 4 {
		t.Fatal("recovery failed", calls, fresh)
	}
	fallbackCalls := 0
	fallback := newDouyinTrendsHandler(&http.Client{Transport: douyinTestTransport(func(r *http.Request) (*http.Response, error) {
		fallbackCalls++
		if r.URL.Host == "aweme.snssdk.com" {
			return douyinResponse(403, "forbidden"), nil
		}
		return douyinResponse(200, `{"status_code":0,"word_list":[{"word":"备用源"}]}`), nil
	})}, func() time.Time { return now })
	w := httptest.NewRecorder()
	fallback(w, httptest.NewRequest("GET", "/api/trends/douyin", nil))
	if w.Code != 200 || fallbackCalls != 2 || !strings.Contains(w.Body.String(), "备用源") {
		t.Fatal("fallback failed", w.Code, w.Body)
	}
	// An initial failure is explicit; it never invents a current ranking.
	failed := newDouyinTrendsHandler(&http.Client{Transport: douyinTestTransport(func(r *http.Request) (*http.Response, error) { return douyinResponse(200, `{}`), nil })}, func() time.Time { return now })
	w = httptest.NewRecorder()
	failed(w, httptest.NewRequest("GET", "/api/trends/douyin", nil))
	if w.Code != 502 {
		t.Fatal("empty failure not surfaced", w.Code)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := calls
	if _, _, err := fetchDouyinTrends(ctx, client); err == nil || calls != before {
		t.Fatal("cancelled request reached network")
	}
}

func TestDouyinEndpointUsesExistingIdentityBoundary(t *testing.T) {
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	calls := 0
	http.DefaultTransport = douyinTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return douyinResponse(200, `{"status_code":0,"data":{"word_list":[{"word":"游客也能看","sentence_id":"12"}]}}`), nil
	})
	accounts, err := auth.Open(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler := accounts.Handler(NewHandler(map[string]writing.Run{}, 1, model.Moonshot{}, func(map[string]writing.Run, int) error { return nil }))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/trends/douyin", nil))
	if w.Code != 401 || calls != 0 {
		t.Fatal("unauthenticated request reached upstream")
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/auth/guest", nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	cookie := w.Result().Cookies()[0]
	request := httptest.NewRequest("GET", "/api/trends/douyin", nil)
	request.AddCookie(cookie)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, request)
	if w.Code != 200 || calls != 1 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "游客也能看") {
		t.Fatal(w.Code, w.Body)
	}
}
