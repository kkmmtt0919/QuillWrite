package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const baiduTrendFeed = "https://top.baidu.com/api/board?platform=wise&tab=realtime"

type baiduTrend struct {
	Rank  int    `json:"rank"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type baiduTrendSnapshot struct {
	Items     []baiduTrend `json:"items"`
	FetchedAt time.Time    `json:"fetched_at"`
	Stale     bool         `json:"stale"`
}

func decodeBaiduTrends(body io.Reader) ([]baiduTrend, error) {
	var feed struct {
		Data struct {
			Cards []struct {
				Content []struct {
					Content []struct {
						Word  string `json:"word"`
						URL   string `json:"url"`
						Index int    `json:"index"`
						IsTop bool   `json:"isTop"`
					} `json:"content"`
				} `json:"content"`
			} `json:"cards"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(&feed); err != nil {
		return nil, err
	}
	for _, card := range feed.Data.Cards {
		var items []baiduTrend
		for _, group := range card.Content {
			for _, entry := range group.Content {
				title := strings.TrimSpace(entry.Word)
				if title == "" || entry.IsTop || entry.Index < 1 {
					continue
				}
				link, err := url.Parse(entry.URL)
				if err != nil || link.Scheme != "https" || link.User != nil ||
					(link.Hostname() != "baidu.com" && !strings.HasSuffix(link.Hostname(), ".baidu.com")) {
					link, _ = url.Parse("https://www.baidu.com/s?wd=" + url.QueryEscape(title))
				}
				items = append(items, baiduTrend{Rank: entry.Index, Title: title, URL: link.String()})
				if len(items) == 10 {
					break
				}
			}
			if len(items) == 10 {
				break
			}
		}
		if len(items) > 0 {
			return items, nil
		}
	}
	return nil, errors.New("百度热榜为空")
}

func baiduTrendsHandler() http.HandlerFunc {
	client := &http.Client{Timeout: 8 * time.Second}
	var mu sync.Mutex
	var cached baiduTrendSnapshot
	var nextAttempt time.Time
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if time.Now().After(nextAttempt) {
			if res, err := client.Get(baiduTrendFeed); err == nil {
				if res.StatusCode == http.StatusOK {
					if items, err := decodeBaiduTrends(res.Body); err == nil {
						cached = baiduTrendSnapshot{Items: items, FetchedAt: time.Now()}
					} else {
						log.Printf("百度热榜解析失败：%v", err)
						cached.Stale = true
					}
				} else {
					log.Printf("百度热榜返回 HTTP %d", res.StatusCode)
					cached.Stale = true
				}
				res.Body.Close()
			} else {
				log.Printf("百度热榜请求失败：%v", err)
				cached.Stale = true
			}
			delay := 5 * time.Minute
			if cached.Stale {
				delay = 30 * time.Second
			}
			nextAttempt = time.Now().Add(delay)
		}
		snapshot := cached
		mu.Unlock()
		if len(snapshot.Items) == 0 {
			http.Error(w, "暂时无法读取百度热榜，请稍后刷新。", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(snapshot)
	}
}
