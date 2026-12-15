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

type weiboTestTransport func(*http.Request) (*http.Response, error)

func (f weiboTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func weiboResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestWeiboDirectAndAggregateDecoding(t *testing.T) {
	direct := `{"ok":1,"data":{"realtime":[{"word":"置顶","is_top":true},{"word":"广告","is_ad":1},{"word":" 一条 #?& ","rank":0},{"word":"一条 #?&","rank":1},{"note":"备用标题","band_rank":3},{"word":"负序号","rank":-1}]}}`
	items, err := decodeWeiboTrends(strings.NewReader(direct), false)
	if err != nil || len(items) != 2 || items[0].Rank != 1 || items[1].Rank != 3 || items[1].Title != "备用标题" {
		t.Fatal(items, err)
	}
	for _, item := range items {
		u, err := url.Parse(item.URL)
		if err != nil || u.Scheme != "https" || u.Host != "s.weibo.com" || u.Query().Get("q") != item.Title {
			t.Fatal("unsafe search link", item)
		}
	}
	aggregate := `{"code":200,"data":[{"title":"广告","is_ad":true},{"title":" <script>不会执行</script> ","link":"javascript:alert(1)"},{"title":"<script>不会执行</script>"},{"title":"","link":"https://evil.example"}]}`
	items, err = decodeWeiboTrends(strings.NewReader(aggregate), true)
	if err != nil || len(items) != 1 || items[0].Rank != 2 || strings.Contains(items[0].URL, "javascript:") {
		t.Fatal(items, err)
	}
	var rows []map[string]any
	for i := 1; i <= 14; i++ {
		rows = append(rows, map[string]any{"title": strings.Repeat("词", i)})
	}
	payload, _ := json.Marshal(map[string]any{"code": 200, "data": rows})
	items, err = decodeWeiboTrends(strings.NewReader(string(payload)), true)
	if err != nil || len(items) != 10 || items[9].Rank != 10 {
		t.Fatal("not top ten", items, err)
	}
	for _, bad := range []string{`{}`, `{"ok":0,"data":{"realtime":[{"word":"错误状态"}]}}`, `{"ok":1,"data":{"realtime":[]}}`, `<html>登录验证</html>`, strings.Repeat("x", (2<<20)+1)} {
		if _, err := decodeWeiboTrends(strings.NewReader(bad), false); err == nil {
			t.Fatal("invalid direct response accepted")
		}
	}
	for _, bad := range []string{`{}`, `{"code":500,"data":[{"title":"不能显示"}]}`, `{"code":200,"data":[]}`, `{"code":200,"data":{"items":[]}}`} {
		if _, err := decodeWeiboTrends(strings.NewReader(bad), true); err == nil {
			t.Fatal("invalid aggregate response accepted")
		}
	}
}

func TestWeiboFallbackProvenanceCacheAndRecovery(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	calls := 0
	mode := "aggregate"
	client := &http.Client{Transport: weiboTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.Header.Get("User-Agent") != "QuillWrite/1.0" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected private data in public trend request")
		}
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > 5*time.Second {
			t.Fatal("request has no bounded deadline")
		}
		if mode == "failure" {
			return weiboResponse(503, "unavailable"), nil
		}
		if r.URL.Host == "weibo.com" {
			if mode == "direct" {
				return weiboResponse(200, `{"ok":1,"data":{"realtime":[{"word":"直连恢复","rank":0}]}}`), nil
			}
			return weiboResponse(403, "restricted"), nil
		}
		if r.URL.String() != weiboAggregateFeed {
			t.Fatal("unexpected third-party destination", r.URL)
		}
		return weiboResponse(200, `{"code":200,"data":[{"title":"聚合热词","link":"https://evil.example"}]}`), nil
	})}
	h := newWeiboTrendsHandler(client, func() time.Time { return now })
	request := func() weiboTrendSnapshot {
		t.Helper()
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("GET", "/api/trends/weibo", nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		var s weiboTrendSnapshot
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := request()
	if first.SourceName != "60s 聚合（okbaike）" || first.SourceURL != "https://60s.okbaike.com" || first.Stale || calls != 2 {
		t.Fatal("fallback provenance missing", first, calls)
	}
	request()
	if calls != 2 {
		t.Fatal("cache ignored")
	}
	now = now.Add(6 * time.Minute)
	mode = "failure"
	old := request()
	if !old.Stale || !old.FetchedAt.Equal(first.FetchedAt) || old.SourceName != first.SourceName || old.SourceURL != first.SourceURL || old.Items[0].Title != "聚合热词" || calls != 5 {
		t.Fatal("failed refresh changed cached provenance", old, calls)
	}
	request()
	if calls != 5 {
		t.Fatal("failure cooldown ignored")
	}
	now = now.Add(31 * time.Second)
	mode = "direct"
	fresh := request()
	if fresh.Stale || fresh.SourceName != "微博" || !fresh.FetchedAt.After(first.FetchedAt) || fresh.Items[0].Title != "直连恢复" || calls != 6 {
		t.Fatal("direct recovery failed", fresh, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := calls
	if _, err := fetchWeiboTrends(ctx, client); err == nil || calls != before {
		t.Fatal("cancelled request reached network")
	}
	// A successful HTTP response with invalid contents still falls back.
	invalid := &http.Client{Transport: weiboTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "weibo.com" {
			return weiboResponse(200, `{}`), nil
		}
		return weiboResponse(200, `{"code":200,"data":[{"title":"有效回退"}]}`), nil
	})}
	if data, err := fetchWeiboTrends(context.Background(), invalid); err != nil || data.SourceName != "60s 聚合（okbaike）" {
		t.Fatal(data, err)
	}
}

func TestWeiboInitialFailureAndIdentityBoundary(t *testing.T) {
	failed := newWeiboTrendsHandler(&http.Client{Transport: weiboTestTransport(func(r *http.Request) (*http.Response, error) { return weiboResponse(403, "restricted"), nil })}, time.Now)
	w := httptest.NewRecorder()
	failed(w, httptest.NewRequest("GET", "/api/trends/weibo", nil))
	if w.Code != 502 || strings.Contains(w.Body.String(), `"items"`) {
		t.Fatal("no-cache failure should be explicit", w.Code, w.Body)
	}
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	calls := 0
	http.DefaultTransport = weiboTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return weiboResponse(200, `{"ok":1,"data":{"realtime":[{"word":"可访问热词","rank":0}]}}`), nil
	})
	accounts, err := auth.Open(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := accounts.Handler(NewHandler(map[string]writing.Run{}, 1, model.Moonshot{}, func(map[string]writing.Run, int) error { return nil }))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/trends/weibo", nil))
	if w.Code != 401 || calls != 0 {
		t.Fatal("unauthenticated request reached upstream")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/auth/guest", nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	cookie := w.Result().Cookies()[0]
	r := httptest.NewRequest("GET", "/api/trends/weibo", nil)
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || calls != 1 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"source_name":"微博"`) {
		t.Fatal(w.Code, w.Body)
	}
}

func TestWeiboLimitedAggregateUsesIndependentPublicInstance(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: weiboTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.String() {
		case weiboDirectFeed:
			return weiboResponse(403, "restricted"), nil
		case weiboAggregateFeed:
			return weiboResponse(429, "limited"), nil
		case weiboBackupFeed:
			return weiboResponse(200, `{"code":200,"data":[{"title":"公共实例回退"}]}`), nil
		default:
			t.Fatal("unexpected destination", r.URL)
			return nil, nil
		}
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result, err := fetchWeiboTrends(ctx, client)
	if err != nil || calls != 3 || result.SourceName != "60s 聚合（crystelf）" || result.SourceURL != "https://60s.crystelf.top" {
		t.Fatal("public instance recovery failed", result, calls, err)
	}
}
