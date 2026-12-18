package webresearch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fixture controls response order, source quality, duplicate URLs and read latency.
type researchFixture struct {
	mu                                                                sync.Mutex
	searches, fetches, activeSearch, activeFetch, maxSearch, maxFetch int
	searchOrder, fetchOrder                                           []string
	failSearch, failFetch                                             bool
	rateSearch, rateFetch, blockFetch, cachedAll, wide                bool
	omitDate                                                          bool
	shortBody                                                         bool
	delay                                                             bool
	started                                                           chan string
	block                                                             bool
}

func (f *researchFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	var input struct {
		Query string `json:"query"`
		URL   string `json:"url"`
		Count int    `json:"count"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		return nil, err
	}
	search := r.URL.Path == "/search"
	key := input.URL
	if search {
		key = strings.Fields(input.Query)[0]
	}
	f.mu.Lock()
	if search {
		f.searches++
		f.activeSearch++
		f.searchOrder = append(f.searchOrder, key)
		if f.activeSearch > f.maxSearch {
			f.maxSearch = f.activeSearch
		}
	} else {
		f.fetches++
		f.activeFetch++
		f.fetchOrder = append(f.fetchOrder, key)
		if f.activeFetch > f.maxFetch {
			f.maxFetch = f.activeFetch
		}
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		if search {
			f.activeSearch--
		} else {
			f.activeFetch--
		}
		f.mu.Unlock()
	}()
	if f.started != nil {
		select {
		case f.started <- r.URL.Path:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	if f.block || !search && f.blockFetch {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	if f.delay {
		delay := 12 * time.Millisecond
		if strings.Contains(key, "甲") || strings.HasSuffix(key, "/high") {
			delay = 35 * time.Millisecond
		}
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	if search && f.failSearch || !search && f.failFetch {
		return nil, fmt.Errorf("fixture failure")
	}
	if search && f.rateSearch || !search && f.rateFetch {
		return &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("limited")), Request: r}, nil
	}
	var payload any
	if search {
		label := []rune(key)
		suffix := string(label[len(label)-1])
		date := time.Now().UTC().Truncate(24 * time.Hour).Add(-time.Hour).Format(time.RFC3339)
		if f.omitDate {
			date = ""
		}
		body := strings.Repeat("城市交通规划的原文资料，包含线路调整和实施情况。", 12)
		if f.shortBody {
			body = "仅有搜索摘要"
		}
		results := []map[string]any{
			{"title": "城市交通共同来源", "url": "https://example.com/shared?utm_source=" + suffix, "content": body, "date": date, "rerank_score": 3.0},
			{"title": "城市交通规划" + suffix, "url": "https://example.com/" + suffix + "/high", "snippet": "城市交通规划", "date": date, "rerank_score": 2.9},
			{"title": "城市交通情况" + suffix, "url": "https://example.com/" + suffix + "/low", "snippet": "城市交通情况", "date": date, "rerank_score": 1.5},
		}
		if f.cachedAll {
			results[1]["content"], results[2]["content"] = body, body
		}
		if f.wide {
			results = nil
			for i := 0; i < 8; i++ {
				results = append(results, map[string]any{"title": "城市交通规划", "url": fmt.Sprintf("https://example.com/%s/%d", suffix, i), "snippet": "城市交通规划", "date": date, "rerank_score": 2.8})
			}
		}
		payload = map[string]any{"results": results}
	} else {
		body := strings.Repeat("城市交通规划的原文资料，包含线路调整和实施情况。", 12)
		if f.shortBody {
			body = "正文不足"
		}
		payload = map[string]any{"title": "城市交通规划", "content": body}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data))), Request: r}, nil
}

func fixtureClient(f *researchFixture) *Client {
	c := NewClient("")
	c.DeepSeekAPIKey, c.deepSeekBaseURL = "test-only", "https://fixture.example"
	c.HTTP = &http.Client{Transport: f, Timeout: 2 * time.Second}
	return c
}

func fixturePlan() Plan {
	return Plan{NeedSearch: true, Recent: true, Queries: []string{"城市交通甲", "城市交通乙", "城市交通丙", "城市交通丁", "城市交通戊"}}
}

func TestResearchSerialFixtureBaseline(t *testing.T) {
	f := &researchFixture{delay: true}
	started := time.Now()
	client := fixtureClient(f)
	client.QueryConcurrency, client.ReadConcurrency = 1, 1
	result := client.Research(context.Background(), "城市交通", fixturePlan())
	t.Logf("serial total=%s searches=%d fetches=%d max_search=%d max_fetch=%d candidates=%d", time.Since(started), f.searches, f.fetches, f.maxSearch, f.maxFetch, result.CandidateCount)
	if result.Status != "complete" || f.maxSearch != 1 || f.maxFetch != 1 || f.searches != 5 || result.CandidateCount != 11 || f.fetches != 4 {
		t.Fatalf("unexpected serial result: %+v, searches=%d fetches=%d", result, f.searches, f.fetches)
	}
	used := 0
	for _, s := range result.Sources {
		if s.ID != "" {
			used++
			if !citable(s) || !s.RecentConfirmed {
				t.Fatal("invalid citation", s)
			}
		}
	}
	if used != 5 {
		t.Fatalf("expected five citations, got %d", used)
	}
}

func citationOrder(s Session) []string {
	var result []string
	for _, source := range s.Sources {
		if source.ID != "" {
			result = append(result, source.ID+" "+source.URL+" "+source.Query)
		}
	}
	return result
}

func TestQueryConcurrencyMatchesSerialCitations(t *testing.T) {
	serialFixture := &researchFixture{delay: true}
	serial := fixtureClient(serialFixture)
	serial.QueryConcurrency, serial.ReadConcurrency = 1, 1
	start := time.Now()
	baseline := serial.Research(context.Background(), "城市交通", fixturePlan())
	serialTime := time.Since(start)
	parallelFixture := &researchFixture{delay: true}
	parallel := fixtureClient(parallelFixture)
	parallel.QueryConcurrency, parallel.ReadConcurrency = 2, 1
	start = time.Now()
	actual := parallel.Research(context.Background(), "城市交通", fixturePlan())
	t.Logf("query-only serial=%s parallel=%s queries=%d fetches=%d max_search=%d max_fetch=%d", serialTime, time.Since(start), actual.SearchCount, parallelFixture.fetches, parallelFixture.maxSearch, parallelFixture.maxFetch)
	if strings.Join(citationOrder(baseline), "\n") != strings.Join(citationOrder(actual), "\n") || parallelFixture.maxSearch != 2 || parallelFixture.maxFetch != 1 || actual.SearchCount > 5 || actual.CandidateCount != baseline.CandidateCount {
		t.Fatalf("parallel citations differ: serial=%v parallel=%v", citationOrder(baseline), citationOrder(actual))
	}
}

func TestParallelReadsMatchSerialCitations(t *testing.T) {
	serialFixture := &researchFixture{delay: true}
	serial := fixtureClient(serialFixture)
	serial.QueryConcurrency, serial.ReadConcurrency = 1, 1
	start := time.Now()
	baseline := serial.Research(context.Background(), "城市交通", fixturePlan())
	serialTime := time.Since(start)
	parallelFixture := &researchFixture{delay: true}
	parallel := fixtureClient(parallelFixture)
	parallel.QueryConcurrency, parallel.ReadConcurrency = 2, 3
	start = time.Now()
	actual := parallel.Research(context.Background(), "城市交通", fixturePlan())
	t.Logf("parallel-read serial=%s parallel=%s searches=%d fetches=%d max_search=%d max_fetch=%d", serialTime, time.Since(start), actual.SearchCount, parallelFixture.fetches, parallelFixture.maxSearch, parallelFixture.maxFetch)
	if strings.Join(citationOrder(baseline), "\n") != strings.Join(citationOrder(actual), "\n") || parallelFixture.maxSearch != 2 || parallelFixture.maxFetch != 3 || parallelFixture.fetches > 8 || actual.SearchCount > 5 {
		t.Fatalf("citations or budgets differ: serial=%v parallel=%v", citationOrder(baseline), citationOrder(actual))
	}
	for _, citation := range citationOrder(actual) {
		if strings.Contains(citation, "/low") {
			t.Fatal("fast low-quality source displaced higher-ranked source", citation)
		}
	}
	for _, url := range parallelFixture.fetchOrder {
		if strings.Contains(url, "/shared") {
			t.Fatal("cached body fetched again")
		}
	}
}

func TestResearchModeTiming(t *testing.T) {
	if testing.Short() {
		t.Skip("timing comparison")
	}
	modes := []struct {
		name           string
		queries, reads int
	}{{"serial", 1, 1}, {"queries", 2, 1}, {"queries-and-reads", 2, 3}}
	var expected string
	for _, mode := range modes {
		var samples []time.Duration
		maxSearch, maxFetch := 0, 0
		for i := 0; i < 5; i++ {
			f := &researchFixture{delay: true}
			client := fixtureClient(f)
			client.QueryConcurrency, client.ReadConcurrency = mode.queries, mode.reads
			start := time.Now()
			result := client.Research(context.Background(), "城市交通", fixturePlan())
			samples = append(samples, time.Since(start))
			order := strings.Join(citationOrder(result), "\n")
			if expected == "" {
				expected = order
			}
			if order != expected || len(citationOrder(result)) != 5 {
				t.Fatal("citations changed", order, expected)
			}
			if f.searches > maxSearch {
				maxSearch = f.searches
			}
			if f.fetches > maxFetch {
				maxFetch = f.fetches
			}
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		t.Logf("mode=%s samples=5 median=%s max=%s max_searches=%d max_fetches=%d", mode.name, samples[2], samples[4], maxSearch, maxFetch)
	}
}

func TestInsufficientBodiesAndTiming(t *testing.T) {
	f := &researchFixture{shortBody: true}
	client := fixtureClient(f)
	var stages []string
	client.OnTiming = func(event ResearchTiming) { stages = append(stages, event.Stage) }
	result := client.Research(context.Background(), "城市交通", fixturePlan())
	if len(citationOrder(result)) != 0 || result.Message == "" || f.fetches != 8 {
		t.Fatalf("short bodies cited: %+v, fetches=%d", result, f.fetches)
	}
	for _, stage := range []string{"search", "fetch", "rank", "total"} {
		if !strings.Contains(strings.Join(stages, ","), stage) {
			t.Fatal("missing timing", stage, stages)
		}
	}
}

func TestPublicURLNormalizationAndLocalRejection(t *testing.T) {
	for _, raw := range []string{"http://localhost./", "http://a.localhost/", "http://machine.local/", "http://127.0.0.1/", "http://10.0.0.1/", "file:///tmp/a", "https://user@example.com/"} {
		if _, err := publicURL(raw); err == nil {
			t.Fatalf("accepted local or invalid URL %s", raw)
		}
	}
	parsed, err := publicURL("https://EXAMPLE.COM:443/a?utm_source=x&b=2#fragment")
	if err != nil || parsed.String() != "https://example.com/a?b=2" {
		t.Fatal("normalization failed", parsed, err)
	}
}

func TestResearchBudgetsAndRateLimits(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		fixture                         *researchFixture
		status                          string
		maxSearch, maxFetch, candidates int
	}{
		{"wide", &researchFixture{wide: true, failFetch: true}, "complete", 5, 8, 20},
		{"search-rate-limit", &researchFixture{rateSearch: true}, "failed", 2, 0, 0},
		{"read-rate-limit", &researchFixture{rateFetch: true}, "complete", 5, 3, 11},
		{"search-failure", &researchFixture{failSearch: true}, "failed", 5, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.fixture
			client := fixtureClient(f)
			client.QueryConcurrency, client.ReadConcurrency = 99, 99
			result := client.Research(context.Background(), "城市交通", fixturePlan())
			if result.Status != tc.status || result.SearchCount > tc.maxSearch || f.fetches > tc.maxFetch || result.CandidateCount != tc.candidates || f.maxSearch > 2 || f.maxFetch > 3 {
				t.Fatalf("budget/status: status=%s searches=%d fetches=%d candidates=%d max=%d/%d", result.Status, result.SearchCount, f.fetches, result.CandidateCount, f.maxSearch, f.maxFetch)
			}
			for _, source := range result.Sources {
				if source.ID != "" && !citable(source) {
					t.Fatal("unread source cited", source)
				}
			}
			if tc.name == "wide" && (f.fetches != 8 || len(citationOrder(result)) != 0 || result.Message == "") {
				t.Fatal("missing bodies were treated as evidence", result)
			}
		})
	}
}

func TestUnknownDatesDoNotStopRecentReadsEarly(t *testing.T) {
	f := &researchFixture{wide: true, omitDate: true}
	client := fixtureClient(f)
	client.QueryConcurrency, client.ReadConcurrency = 2, 3
	result := client.Research(context.Background(), "城市交通", fixturePlan())
	if f.fetches != 8 || len(citationOrder(result)) != 5 {
		t.Fatalf("fetches=%d citations=%v", f.fetches, citationOrder(result))
	}
	for _, source := range result.Sources {
		if source.RecentConfirmed {
			t.Fatal("unknown date marked recent")
		}
	}
}

func TestResearchCancelsInflightWork(t *testing.T) {
	for _, stage := range []string{"/search", "/fetch", "deadline"} {
		t.Run(stage, func(t *testing.T) {
			f := &researchFixture{started: make(chan string, 30), block: stage != "/fetch", blockFetch: stage == "/fetch"}
			client := fixtureClient(f)
			client.QueryConcurrency, client.ReadConcurrency = 2, 3
			ctx, cancel := context.WithCancel(context.Background())
			if stage == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 40*time.Millisecond)
			}
			defer cancel()
			done := make(chan Session, 1)
			go func() { done <- client.Research(ctx, "城市交通", fixturePlan()) }()
			if stage != "deadline" {
				deadline := time.After(3 * time.Second)
				for {
					select {
					case path := <-f.started:
						if path == stage {
							cancel()
							goto stopped
						}
					case <-deadline:
						t.Fatal("stage did not start")
					}
				}
			}
		stopped:
			select {
			case result := <-done:
				if result.Status != "cancelled" {
					t.Fatal("cancel reported success", result.Status)
				}
				for _, source := range result.Sources {
					if source.ID != "" {
						t.Fatal("cancelled result cited")
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("workers did not stop")
			}
			if f.activeSearch != 0 || f.activeFetch != 0 {
				t.Fatal("workers still active")
			}
		})
	}
}

func TestEarlyStopRequiresVerifiedEvidence(t *testing.T) {
	f := &researchFixture{cachedAll: true, delay: true}
	client := fixtureClient(f)
	client.QueryConcurrency, client.ReadConcurrency = 2, 3
	result := client.Research(context.Background(), "城市交通", fixturePlan())
	if result.Status != "complete" || result.CandidateCount != 7 || result.SearchCount < 3 || result.SearchCount > 4 || f.fetches != 0 || len(citationOrder(result)) != 5 {
		t.Fatalf("unexpected early stop: %+v, fetches=%d", result, f.fetches)
	}
	for i := range result.Sources {
		result.Sources[i].PublishedAt = ""
		result.Sources[i].RecentConfirmed = false
	}
	if enoughEvidence(result.Sources, true) {
		t.Fatal("unknown dates justified a recent-search stop")
	}
	for i := range result.Sources {
		result.Sources[i].ReadStatus = "unread"
	}
	if enoughEvidence(result.Sources, false) {
		t.Fatal("snippets justified an early stop")
	}
	dupes := uniqueFinalSources([]Source{{URL: "https://example.com/a", ReadStatus: "unread"}, {URL: "https://example.com/a/", ReadStatus: "read", Excerpt: strings.Repeat("原文", 80)}})
	if len(dupes) != 1 || dupes[0].ReadStatus != "read" {
		t.Fatal("redirect dedup failed", dupes)
	}
	dupes = uniqueFinalSources([]Source{
		{URL: "https://example.com/a", ReadStatus: "read", Excerpt: "短文", RelevanceScore: 0.8},
		{URL: "https://example.com/a/", ReadStatus: "read", Excerpt: strings.Repeat("原文", 80), RelevanceScore: 0.7},
	})
	if len(dupes) != 1 || len([]rune(dupes[0].Excerpt)) < 120 {
		t.Fatal("redirect dedup discarded usable text", dupes)
	}
}

func TestDisabledResearchDoesNotRequestAnything(t *testing.T) {
	f := &researchFixture{}
	result := fixtureClient(f).Research(context.Background(), "城市交通", Plan{})
	if result.Status != "disabled" || f.searches != 0 || f.fetches != 0 {
		t.Fatal("disabled search made requests")
	}
}
