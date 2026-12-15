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

const weiboDirectFeed = "https://weibo.com/ajax/side/hotSearch"
const weiboAggregateFeed = "https://60s.okbaike.com/v2/weibo"
const weiboBackupFeed = "https://60s.crystelf.top/v2/weibo"

type weiboTrend struct {
	Rank  int    `json:"rank"`
	Title string `json:"title"`
	URL   string `json:"url"`
}
type weiboTrendSnapshot struct {
	Items      []weiboTrend `json:"items"`
	FetchedAt  time.Time    `json:"fetched_at"`
	Stale      bool         `json:"stale"`
	SourceName string       `json:"source_name"`
	SourceURL  string       `json:"source_url"`
}
type weiboWord struct {
	Word     string          `json:"word"`
	Note     string          `json:"note"`
	Title    string          `json:"title"`
	Rank     *int            `json:"rank"`
	BandRank int             `json:"band_rank"`
	IsAd     json.RawMessage `json:"is_ad"`
	IsTop    json.RawMessage `json:"is_top"`
}

func weiboFlag(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return bytes.Equal(raw, []byte("1")) || bytes.Equal(raw, []byte("true")) || bytes.Equal(raw, []byte(`"1"`))
}
func decodeWeiboTrends(body io.Reader, aggregate bool) ([]weiboTrend, error) {
	raw, err := io.ReadAll(io.LimitReader(body, (2<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 2<<20 {
		return nil, errors.New("微博热榜响应过大")
	}
	var words []weiboWord
	if aggregate {
		var feed struct {
			Code int         `json:"code"`
			Data []weiboWord `json:"data"`
		}
		if err := json.Unmarshal(raw, &feed); err != nil {
			return nil, err
		}
		if feed.Code != 200 {
			return nil, errors.New("微博聚合源返回无效状态")
		}
		words = feed.Data
	} else {
		var feed struct {
			OK   int `json:"ok"`
			Data struct {
				Realtime []weiboWord `json:"realtime"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &feed); err != nil {
			return nil, err
		}
		if feed.OK != 1 {
			return nil, errors.New("微博热榜返回无效状态")
		}
		words = feed.Data.Realtime
	}
	items := []weiboTrend{}
	seen := map[string]bool{}
	for index, word := range words {
		title := word.Word
		if aggregate {
			title = word.Title
		} else if title == "" {
			title = word.Note
		}
		title = strings.TrimSpace(title)
		if title == "" || utf8.RuneCountInString(title) > 200 || seen[title] || weiboFlag(word.IsAd) || weiboFlag(word.IsTop) {
			continue
		}
		rank := index + 1
		if !aggregate {
			if word.BandRank > 0 {
				rank = word.BandRank
			} else if word.Rank != nil {
				if *word.Rank < 0 {
					continue
				}
				rank = *word.Rank + 1
			}
		}
		seen[title] = true
		// Construct the original-site link; never trust URLs returned by a feed.
		link := "https://s.weibo.com/weibo?" + url.Values{"q": []string{title}}.Encode()
		items = append(items, weiboTrend{Rank: rank, Title: title, URL: link})
		if len(items) == 10 {
			break
		}
	}
	if len(items) == 0 {
		return nil, errors.New("微博热榜为空")
	}
	return items, nil
}

func fetchWeiboTrends(ctx context.Context, client *http.Client) (weiboTrendSnapshot, error) {
	sources := []struct {
		endpoint, name, url string
		aggregate           bool
		timeout             time.Duration
	}{
		{weiboDirectFeed, "微博", "https://s.weibo.com/top/summary?cate=realtimehot", false, 2 * time.Second},
		{weiboAggregateFeed, "60s 聚合（okbaike）", "https://60s.okbaike.com", true, 3 * time.Second},
		{weiboBackupFeed, "60s 聚合（crystelf）", "https://60s.crystelf.top", true, 3 * time.Second},
	}
	var last error
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return weiboTrendSnapshot{}, err
		}
		sourceCtx, cancel := context.WithTimeout(ctx, source.timeout)
		req, err := http.NewRequestWithContext(sourceCtx, http.MethodGet, source.endpoint, nil)
		if err != nil {
			cancel()
			return weiboTrendSnapshot{}, err
		}
		req.Header.Set("User-Agent", "QuillWrite/1.0")
		req.Header.Set("Accept", "application/json")
		response, err := client.Do(req)
		if err != nil {
			last = err
			cancel()
			continue
		}
		if response.StatusCode != http.StatusOK {
			last = fmt.Errorf("%s返回HTTP %d", source.name, response.StatusCode)
			response.Body.Close()
			cancel()
			continue
		}
		items, err := decodeWeiboTrends(response.Body, source.aggregate)
		response.Body.Close()
		cancel()
		if err != nil {
			last = err
			continue
		}
		return weiboTrendSnapshot{Items: items, SourceName: source.name, SourceURL: source.url}, nil
	}
	return weiboTrendSnapshot{}, last
}
func weiboTrendsHandler() http.HandlerFunc {
	return newWeiboTrendsHandler(&http.Client{Timeout: 8 * time.Second}, time.Now)
}
func newWeiboTrendsHandler(client *http.Client, now func() time.Time) http.HandlerFunc {
	var mu sync.Mutex
	var cached weiboTrendSnapshot
	var nextAttempt time.Time
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if !now().Before(nextAttempt) {
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			snapshot, err := fetchWeiboTrends(ctx, client)
			cancel()
			delay := 5 * time.Minute
			if err != nil {
				log.Printf("微博热榜读取失败：%v", err)
				cached.Stale = true
				delay = 30 * time.Second
			} else {
				snapshot.FetchedAt = now()
				cached = snapshot
			}
			nextAttempt = now().Add(delay)
		}
		snapshot := cached
		mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		if len(snapshot.Items) == 0 {
			http.Error(w, "暂时无法读取微博热榜，请等30秒再刷新。", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(snapshot)
	}
}
