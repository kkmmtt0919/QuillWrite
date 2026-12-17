package webresearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	readability "github.com/go-shiori/go-readability"
)

// The search provider supplies candidates; only a successfully read article can
// become a writing source. Scores are ordering hints, never fact verification.
type Source struct {
	ID              string   `json:"id,omitempty"`
	Title           string   `json:"title"`
	Provider        string   `json:"provider,omitempty"`
	Query           string   `json:"query,omitempty"`
	URL             string   `json:"url"`
	Domain          string   `json:"domain"`
	Snippet         string   `json:"snippet,omitempty"`
	Summary         string   `json:"summary,omitempty"`
	RecentConfirmed bool     `json:"recent_confirmed"`
	Excerpt         string   `json:"excerpt,omitempty"`
	PublishedAt     string   `json:"published_at,omitempty"`
	RetrievedAt     string   `json:"retrieved_at,omitempty"`
	ReadStatus      string   `json:"read_status"` // unread | read | unavailable
	RelevanceScore  float64  `json:"relevance_score"`
	FreshnessScore  float64  `json:"freshness_score"`
	RerankScore     *float64 `json:"rerank_score,omitempty"`
	Authority       *int     `json:"authority,omitempty"`
	RankScore       float64  `json:"rank_score"`
	Used            bool     `json:"used"`
}

type Session struct {
	Status         string   `json:"status"` // disabled | unavailable | searching | complete | empty | failed
	Queries        []string `json:"queries,omitempty"`
	SearchCount    int      `json:"search_count"`
	CandidateCount int      `json:"candidate_count"`
	Sources        []Source `json:"sources,omitempty"`
	Message        string   `json:"message,omitempty"`
	Provider       string   `json:"provider,omitempty"`
}

type Plan struct {
	NeedSearch bool     `json:"need_search"`
	Recent     bool     `json:"recent"`
	Queries    []string `json:"queries"`
}

func Clone(session *Session) *Session {
	if session == nil {
		return nil
	}
	copy := *session
	copy.Queries = append([]string(nil), session.Queries...)
	copy.Sources = append([]Source(nil), session.Sources...)
	for i := range copy.Sources {
		copy.Sources[i].Used = false
	}
	return &copy
}

type Client struct {
	BaseURL         string
	HTTP            *http.Client
	bingRSSURL      string
	DeepSeekAPIKey  string
	deepSeekBaseURL string
}

func NewClient(baseURL string) *Client {
	return &Client{BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), HTTP: &http.Client{Timeout: 8 * time.Second}, bingRSSURL: "https://www.bing.com/search"}
}

func (c *Client) Available() bool { return c != nil }

func (c *Client) Search(ctx context.Context, query string, recent bool, limit int) ([]Source, error) {
	if !c.Available() {
		return nil, errors.New("联网搜索服务不可用")
	}
	if c.DeepSeekAPIKey != "" {
		return c.searchDeepSeek(ctx, query, recent, limit)
	}
	if c.BaseURL != "" {
		results, err := c.searchSearXNG(ctx, query, recent, limit)
		if err == nil && len(results) > 0 {
			return results, nil
		}
	}
	return c.searchBingRSS(ctx, query, limit)
}

func (c *Client) searchSearXNG(ctx context.Context, query string, recent bool, limit int) ([]Source, error) {
	base, err := url.Parse(c.BaseURL)
	if err != nil || base.Scheme != "http" && base.Scheme != "https" || base.Hostname() == "" {
		return nil, errors.New("联网搜索服务地址无效")
	}
	endpoint := base.ResolveReference(&url.URL{Path: strings.TrimRight(base.Path, "/") + "/search"})
	params := endpoint.Query()
	params.Set("q", query)
	params.Set("format", "json")
	params.Set("language", "zh-CN")
	if recent {
		params.Set("time_range", "month")
	}
	endpoint.RawQuery = params.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("搜索服务返回 HTTP %d", response.StatusCode)
	}
	var payload struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 8 {
		limit = 8
	}
	results := make([]Source, 0, limit)
	for _, item := range payload.Results {
		parsed, err := publicURL(item.URL)
		if err != nil || strings.TrimSpace(item.Title) == "" {
			continue
		}
		results = append(results, Source{Title: clean(item.Title, 200), Provider: "searxng", URL: parsed.String(), Domain: strings.ToLower(parsed.Hostname()), Snippet: clean(item.Content, 500), ReadStatus: "unread"})
		if len(results) == limit {
			break
		}
	}
	return results, nil
}

// Progress contains displayable counts only. Candidates are deduplicated and
// Read counts successfully fetched original pages.
type Progress struct {
	Stage      string `json:"stage"`
	Candidates int    `json:"candidates"`
	Read       int    `json:"read"`
}

// Research searches at most five queries and selects up to five read sources.
func (c *Client) Research(ctx context.Context, question string, plan Plan, updates ...func(Progress)) Session {
	report := func(stage string, candidates, read int) {
		for _, update := range updates {
			if update != nil {
				update(Progress{Stage: stage, Candidates: candidates, Read: read})
			}
		}
	}
	if !plan.NeedSearch {
		return Session{Status: "disabled"}
	}
	if !c.Available() {
		return Session{Status: "unavailable", Message: "联网搜索不可用；本轮未检索网页。"}
	}
	queries := uniqueQueries(plan.Queries, question)
	if len(queries) > 5 {
		queries = queries[:5]
	}
	result := Session{Status: "empty"}
	if c.DeepSeekAPIKey != "" {
		result.Provider = "deepseek"
	}
	seen := map[string]bool{}
	for i, query := range queries {
		if ctx.Err() != nil {
			break
		}
		if len(result.Sources) >= 20 {
			break
		}
		if i >= 3 && len(result.Sources) >= 6 {
			break
		}
		result.Queries = append(result.Queries, query)
		result.SearchCount++
		candidates, err := c.Search(ctx, query, plan.Recent, 8)
		if err != nil {
			result.Message = "搜索请求失败：" + err.Error()
			continue
		}
		for _, item := range candidates {
			if len(result.Sources) >= 20 {
				break
			}
			key := strings.TrimSuffix(item.URL, "/")
			if seen[key] {
				continue
			}
			seen[key] = true
			item.Query = query
			item.RecentConfirmed = isRecent(item.PublishedAt, plan.Recent)
			score(&item, question, plan.Recent)
			result.Sources = append(result.Sources, item)
		}
		report("searching", len(result.Sources), 0)
	}
	if len(result.Sources) == 0 {
		if result.Message != "" {
			result.Status = "failed"
		} else {
			result.Message = "没有找到可用的网页结果。"
		}
		return result
	}
	result.CandidateCount = len(result.Sources)
	sort.SliceStable(result.Sources, func(i, j int) bool { return result.Sources[i].RankScore > result.Sources[j].RankScore })
	readCount, attempts := 0, 0
	report("reading", len(result.Sources), readCount)
	for i := 0; i < len(result.Sources) && attempts < 8 && readCount < 5; i++ {
		if result.Sources[i].RelevanceScore < 0.2 || ctx.Err() != nil {
			continue
		}
		attempts++
		if result.Sources[i].ReadStatus == "read" {
			readCount++
			report("reading", len(result.Sources), readCount)
			continue
		}
		var article articleText
		var err error
		if c.DeepSeekAPIKey != "" {
			article, err = c.fetchDeepSeek(ctx, result.Sources[i].URL, result.Sources[i].Query)
		} else {
			article, err = readArticle(ctx, result.Sources[i].URL, result.Sources[i].Query)
		}
		if err != nil {
			result.Sources[i].ReadStatus = "unavailable"
			continue
		}
		item := &result.Sources[i]
		item.ReadStatus = "read"
		readCount++
		if article.URL != "" {
			item.URL = article.URL
			if parsed, err := url.Parse(article.URL); err == nil {
				item.Domain = strings.ToLower(parsed.Hostname())
			}
		}
		if article.Title != "" {
			item.Title = article.Title
		}
		item.Excerpt = article.Excerpt
		if article.PublishedAt != "" {
			item.PublishedAt = article.PublishedAt
		}
		item.RecentConfirmed = isRecent(item.PublishedAt, plan.Recent)
		item.RetrievedAt = time.Now().UTC().Format(time.RFC3339)
		score(item, question, plan.Recent)
		report("reading", len(result.Sources), readCount)
	}
	report("reading", len(result.Sources), readCount)
	sort.SliceStable(result.Sources, func(i, j int) bool { return result.Sources[i].RankScore > result.Sources[j].RankScore })
	used := 0
	for i := range result.Sources {
		item := &result.Sources[i]
		if item.ReadStatus != "read" || len([]rune(strings.TrimSpace(item.Excerpt))) < 120 || item.RelevanceScore < 0.2 || used >= 5 {
			continue
		}
		used++
		item.ID = fmt.Sprintf("W%d", used)
	}
	result.Status = "complete"
	if used == 0 {
		result.Message = "找到了网页，但未能读取足够相关的原文；本轮没有可引用的网络材料。"
	}
	return result
}

func isRecent(date string, requested bool) bool {
	if !requested || date == "" {
		return false
	}
	when, err := time.Parse(time.RFC3339, date)
	if err != nil {
		return false
	}
	now := time.Now().UTC()
	return !when.After(now) && !when.Before(now.AddDate(0, 0, -30))
}

func uniqueQueries(input []string, fallback string) []string {
	seen := map[string]bool{}
	var result []string
	for _, q := range append(append([]string{}, input...), fallback) {
		q = strings.TrimSpace(q)
		if len([]rune(q)) > 80 {
			q = string([]rune(q)[:80])
		}
		key := strings.ToLower(q)
		if q == "" || seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, q)
	}
	return result
}

func score(item *Source, question string, recent bool) {
	body := item.Snippet + " " + item.Excerpt
	local := relevance(question, item.Title, body)
	if item.Query != "" {
		local = 0.6*local + 0.4*relevance(item.Query, item.Title, body)
	}
	item.RelevanceScore = local
	item.FreshnessScore = 0
	if item.PublishedAt != "" {
		if when, err := time.Parse(time.RFC3339, item.PublishedAt); err == nil {
			age := time.Since(when)
			if age >= 0 {
				item.FreshnessScore = math.Exp(-age.Hours() / (24 * 30))
			}
		}
	}
	// DeepSeek relevance is the primary signal when provided. Authority is a
	// small ordering hint about the source, never a factual verification score.
	if item.RerankScore != nil && *item.RerankScore >= 0 && *item.RerankScore <= 3 {
		provider := *item.RerankScore / 3
		item.RelevanceScore = 0.7*provider + 0.3*local
		authority := 0.0
		if item.Authority != nil && *item.Authority >= 0 && *item.Authority <= 4 {
			authority = float64(*item.Authority) / 4
		}
		if recent {
			item.RankScore = 0.55*provider + 0.20*local + 0.20*item.FreshnessScore + 0.05*authority
		} else {
			item.RankScore = 0.65*provider + 0.25*local + 0.05*item.FreshnessScore + 0.05*authority
		}
	} else if recent {
		item.RankScore = 0.7*local + 0.3*item.FreshnessScore
	} else {
		item.RankScore = 0.9*local + 0.1*item.FreshnessScore
	}
}

func relevance(question, title, body string) float64 {
	terms := make([]rune, 0, 64)
	for _, r := range strings.ToLower(question) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			terms = append(terms, r)
		}
	}
	if len(terms) < 2 {
		return 0.5
	}
	title = strings.ToLower(title)
	body = strings.ToLower(body)
	seen := map[string]bool{}
	var count, titleCount float64
	for i := 0; i+1 < len(terms); i++ {
		term := string(terms[i : i+2])
		if seen[term] {
			continue
		}
		seen[term] = true
		if strings.Contains(title, term) {
			titleCount++
		}
		if strings.Contains(title+" "+body, term) {
			count++
		}
	}
	return math.Min(1, (0.6*titleCount+0.4*count)/float64(len(seen)))
}

func clean(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > max {
		return string(runes[:max])
	}
	return text
}

func publicURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("网页地址无效")
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate()) || strings.EqualFold(parsed.Hostname(), "localhost") {
		return nil, errors.New("不允许读取本地地址")
	}
	parsed.Fragment = ""
	query := parsed.Query()
	for key := range query {
		lower := strings.ToLower(key)
		if strings.HasPrefix(lower, "utm_") || lower == "fbclid" || lower == "gclid" {
			query.Del(key)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed, nil
}

var webCitation = regexp.MustCompile(`\[W([0-9]+)\]`)

func citable(item Source) bool {
	return item.ID != "" && item.ReadStatus == "read" && len([]rune(strings.TrimSpace(item.Excerpt))) >= 120
}

// Merge preserves the identifiers already present in a draft so a follow-up
// cannot silently make an old [W1] refer to a different article.
func Merge(previous, additional *Session) *Session {
	if previous == nil {
		return Clone(additional)
	}
	merged := Clone(previous)
	if additional == nil {
		return merged
	}
	merged.Status = additional.Status
	merged.Message = additional.Message
	merged.Provider = additional.Provider
	merged.Queries = append(merged.Queries, additional.Queries...)
	merged.SearchCount += additional.SearchCount
	merged.CandidateCount += additional.CandidateCount
	seen := map[string]bool{}
	lastID := 0
	for _, item := range merged.Sources {
		seen[item.URL] = true
		if len(item.ID) == 2 && item.ID[0] == 'W' && int(item.ID[1]-'0') > lastID {
			lastID = int(item.ID[1] - '0')
		}
	}
	for _, item := range additional.Sources {
		if seen[item.URL] {
			continue
		}
		seen[item.URL] = true
		if item.ID != "" {
			if lastID >= 9 {
				item.ID = ""
			} else {
				lastID++
				item.ID = fmt.Sprintf("W%d", lastID)
			}
		}
		item.Used = false
		merged.Sources = append(merged.Sources, item)
	}
	return merged
}

// ApplyCitations marks only references that appear in the generated reply as
// used. It never upgrades unread search snippets into citable sources.
func ApplyCitations(session *Session, reply string) []string {
	if session == nil {
		return nil
	}
	for i := range session.Sources {
		session.Sources[i].Used = false
	}
	var warnings []string
	seen := map[string]bool{}
	for _, marker := range webCitation.FindAllStringSubmatch(reply, -1) {
		id := "W" + marker[1]
		found := false
		for i := range session.Sources {
			if session.Sources[i].ID == id && citable(session.Sources[i]) {
				session.Sources[i].Used = true
				found = true
				break
			}
		}
		if !found && !seen[id] {
			warnings = append(warnings, "找不到网页引用 ["+id+"]")
		}
		seen[id] = true
	}
	if len(seen) == 0 {
		for _, item := range session.Sources {
			if citable(item) {
				warnings = append(warnings, "已读取联网资料，但回复未标注网页引用")
				break
			}
		}
	}
	return warnings
}

// ContextText contains bounded excerpts of pages the server actually read.
func ContextText(session *Session) string {
	if session == nil {
		return ""
	}
	var b strings.Builder
	for _, item := range session.Sources {
		if !citable(item) {
			continue
		}
		fmt.Fprintf(&b, "[%s] %s\nURL: %s\n", item.ID, item.Title, item.URL)
		if item.PublishedAt != "" {
			fmt.Fprintf(&b, "发布时间: %s\n", item.PublishedAt)
		} else {
			b.WriteString("发布时间: 未确认\n")
		}
		fmt.Fprintf(&b, "已读取原文摘录: %s\n\n", clean(item.Excerpt, 600))
	}
	return b.String()
}

type articleText struct {
	Title       string
	URL         string
	Excerpt     string
	PublishedAt string
}

func readArticle(ctx context.Context, rawURL, question string) (articleText, error) {
	parsed, err := publicURL(rawURL)
	if err != nil {
		return articleText{}, err
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if ip.IP.IsGlobalUnicast() && !ip.IP.IsPrivate() {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			}
		}
		return nil, errors.New("网页地址指向非公网地址")
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 8 * time.Second, Transport: transport, CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("网页跳转次数过多")
		}
		_, err := publicURL(request.URL.String())
		return err
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return articleText{}, err
	}
	request.Header.Set("User-Agent", "QuillWrite/1.0 (article research)")
	response, err := client.Do(request)
	if err != nil {
		return articleText{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "html") {
		return articleText{}, errors.New("网页不是可读取的 HTML 文章")
	}
	article, err := readability.FromReader(io.LimitReader(response.Body, 2<<20), response.Request.URL)
	if err != nil {
		return articleText{}, err
	}
	if len([]rune(strings.TrimSpace(article.TextContent))) < 120 {
		return articleText{}, errors.New("网页正文不足")
	}
	result := articleText{Title: clean(article.Title, 200), URL: response.Request.URL.String(), Excerpt: relevantExcerpt(article.TextContent, question)}
	if article.PublishedTime != nil {
		result.PublishedAt = article.PublishedTime.UTC().Format(time.RFC3339)
	}
	if result.Title == "" || result.Excerpt == "" {
		return articleText{}, errors.New("网页正文提取失败")
	}
	return result, nil
}

func relevantExcerpt(text, question string) string {
	paragraphs := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	type ranked struct {
		text  string
		score float64
		index int
	}
	var choices []ranked
	for i, paragraph := range paragraphs {
		paragraph = strings.TrimSpace(paragraph)
		runes := []rune(paragraph)
		for start := 0; start < len(runes); start += 400 {
			end := start + 400
			if end > len(runes) {
				end = len(runes)
			}
			part := clean(string(runes[start:end]), 400)
			if len([]rune(part)) < 30 {
				continue
			}
			choices = append(choices, ranked{part, relevance(question, "", part), i*100000 + start})
		}
	}
	sort.SliceStable(choices, func(i, j int) bool { return choices[i].score > choices[j].score })
	if len(choices) > 3 {
		choices = choices[:3]
	}
	sort.Slice(choices, func(i, j int) bool { return choices[i].index < choices[j].index })
	var selected []string
	for _, paragraph := range choices {
		selected = append(selected, paragraph.text)
	}
	if len(selected) == 0 {
		return clean(text, 1200)
	}
	return clean(strings.Join(selected, "\n"), 1200)
}
