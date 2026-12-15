package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Anonymous first-party hot-word feeds. Do not mix in ad_search_list,
// trending/upward lists, or video/music billboards.
var douyinTrendFeeds = []string{
	"https://aweme.snssdk.com/aweme/v1/hot/search/list/",
	"https://www.iesdouyin.com/web/api/v2/hotsearch/billboard/word/",
}

type douyinTrend struct {
	Rank  int    `json:"rank"`
	Title string `json:"title"`
	URL   string `json:"url"`
}
type douyinTrendSnapshot struct {
	Items           []douyinTrend `json:"items"`
	FetchedAt       time.Time     `json:"fetched_at"`
	SourceUpdatedAt string        `json:"source_updated_at,omitempty"`
	Stale           bool          `json:"stale"`
}
type douyinWord struct {
	Word       string          `json:"word"`
	Position   int             `json:"position"`
	SentenceID json.RawMessage `json:"sentence_id"`
	IsAd       json.RawMessage `json:"is_ad"`
	IsTop      json.RawMessage `json:"is_top"`
}

func douyinFlag(value json.RawMessage) bool {
	value = bytes.TrimSpace(value)
	return bytes.Equal(value, []byte("1")) || bytes.Equal(value, []byte("true")) || bytes.Equal(value, []byte(`"1"`))
}
func douyinTopicURL(word string, id json.RawMessage) string {
	var text string
	if json.Unmarshal(id, &text) != nil {
		text = string(bytes.TrimSpace(id))
	}
	valid := text != "" && len(text) <= 30
	for _, r := range text {
		if r < '0' || r > '9' {
			valid = false
			break
		}
	}
	if valid {
		return "https://www.douyin.com/hot/" + text
	}
	return "https://www.douyin.com/search/" + url.PathEscape(word)
}
func decodeDouyinTrends(body io.Reader) ([]douyinTrend, string, error) {
	raw, err := io.ReadAll(io.LimitReader(body, (2<<20)+1))
	if err != nil {
		return nil, "", err
	}
	if len(raw) > 2<<20 {
		return nil, "", errors.New("抖音热榜响应过大")
	}
	var feed struct {
		StatusCode *int `json:"status_code"`
		Data       struct {
			WordList   []douyinWord `json:"word_list"`
			ActiveTime string       `json:"active_time"`
		} `json:"data"`
		WordList   []douyinWord `json:"word_list"`
		ActiveTime string       `json:"active_time"`
	}
	if err := json.Unmarshal(raw, &feed); err != nil {
		return nil, "", err
	}
	if feed.StatusCode == nil || *feed.StatusCode != 0 {
		return nil, "", errors.New("抖音热榜返回无效状态")
	}
	words, activeTime := feed.Data.WordList, feed.Data.ActiveTime
	if len(words) == 0 {
		words, activeTime = feed.WordList, feed.ActiveTime
	}
	items := []douyinTrend{}
	seen := map[string]bool{}
	for index, word := range words {
		title := strings.TrimSpace(word.Word)
		if title == "" || utf8.RuneCountInString(title) > 200 || seen[title] || word.Position < 0 || douyinFlag(word.IsAd) || douyinFlag(word.IsTop) {
			continue
		}
		rank := word.Position
		if rank == 0 {
			rank = index + 1
		}
		seen[title] = true
		items = append(items, douyinTrend{Rank: rank, Title: title, URL: douyinTopicURL(title, word.SentenceID)})
		if len(items) == 10 {
			break
		}
	}
	if len(items) == 0 {
		return nil, "", errors.New("抖音热榜为空")
	}
	sourceTime := ""
	if stamp, err := time.ParseInLocation("2006-01-02 15:04:05", activeTime, time.FixedZone("Asia/Shanghai", 8*3600)); err == nil {
		sourceTime = stamp.UTC().Format(time.RFC3339)
	}
	return items, sourceTime, nil
}

func fetchDouyinTrends(ctx context.Context, client *http.Client) ([]douyinTrend, string, error) {
	var last error
	for _, endpoint := range douyinTrendFeeds {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("User-Agent", "QuillWrite/1.0")
		req.Header.Set("Accept", "application/json")
		response, err := client.Do(req)
		if err != nil {
			last = err
			continue
		}
		if response.StatusCode != http.StatusOK {
			last = fmt.Errorf("抖音热榜返回HTTP %d", response.StatusCode)
			response.Body.Close()
			continue
		}
		items, sourceTime, err := decodeDouyinTrends(response.Body)
		response.Body.Close()
		if err == nil {
			return items, sourceTime, nil
		}
		last = err
	}
	return nil, "", last
}
func douyinTrendsHandler() http.HandlerFunc {
	return newDouyinTrendsHandler(&http.Client{Timeout: 8 * time.Second}, time.Now)
}
func newDouyinTrendsHandler(client *http.Client, now func() time.Time) http.HandlerFunc {
	var mu sync.Mutex
	var cached douyinTrendSnapshot
	var nextAttempt time.Time
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if !now().Before(nextAttempt) {
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			items, sourceTime, err := fetchDouyinTrends(ctx, client)
			cancel()
			delay := 5 * time.Minute
			if err != nil {
				log.Printf("抖音热榜读取失败：%v", err)
				cached.Stale = true
				delay = 30 * time.Second
			} else {
				cached = douyinTrendSnapshot{Items: items, FetchedAt: now(), SourceUpdatedAt: sourceTime}
			}
			nextAttempt = now().Add(delay)
		}
		snapshot := cached
		mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		if len(snapshot.Items) == 0 {
			http.Error(w, "暂时无法读取抖音热榜，请等30秒再刷新。", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(snapshot)
	}
}
