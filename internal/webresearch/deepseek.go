package webresearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const deepSeekToolsURL = "https://api.deepseek.com/v1/tools"

func (c *Client) deepSeekRequest(ctx context.Context, path string, input any, output any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base := c.deepSeekBaseURL
	if base == "" {
		base = deepSeekToolsURL
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.DeepSeekAPIKey)
	request.Header.Set("Content-Type", "application/json")
	response, err := c.HTTP.Do(request)
	if err != nil {
		return fmt.Errorf("DeepSeek %s 请求失败: %w", path, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return &providerStatusError{Provider: "DeepSeek " + path, Status: response.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(output)
}

func (c *Client) searchDeepSeek(ctx context.Context, query string, recent bool, limit int) ([]Source, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("搜索词为空")
	}
	if len([]rune(query)) > 100 {
		query = string([]rune(query)[:100])
	}
	if recent {
		query += " after:" + time.Now().AddDate(0, 0, -30).Format("2006-01-02")
	}
	if limit <= 0 || limit > 8 {
		limit = 8
	}
	var response struct {
		Results []struct {
			Title       string   `json:"title"`
			URL         string   `json:"url"`
			Snippet     string   `json:"snippet"`
			Summary     string   `json:"summary"`
			Content     string   `json:"content"`
			Date        string   `json:"date"`
			RerankScore *float64 `json:"rerank_score"`
			Authority   *int     `json:"authority"`
		} `json:"results"`
	}
	if err := c.deepSeekRequest(ctx, "/search", map[string]any{"query": query, "count": limit, "need_content": true}, &response); err != nil {
		return nil, err
	}
	results := make([]Source, 0, limit)
	for _, hit := range response.Results {
		parsed, err := publicURL(hit.URL)
		if err != nil || strings.TrimSpace(hit.Title) == "" {
			continue
		}
		item := Source{Title: clean(hit.Title, 200), Provider: "deepseek", URL: parsed.String(), Domain: strings.ToLower(parsed.Hostname()), Snippet: clean(hit.Snippet, 500), Summary: clean(hit.Summary, 1000), ReadStatus: "unread"}
		if hit.RerankScore != nil && *hit.RerankScore >= 0 && *hit.RerankScore <= 3 {
			item.RerankScore = hit.RerankScore
		}
		if hit.Authority != nil && *hit.Authority >= 0 && *hit.Authority <= 4 {
			item.Authority = hit.Authority
		}
		if item.Snippet == "" {
			item.Snippet = clean(hit.Summary, 500)
		}
		if date, err := time.Parse(time.RFC3339, hit.Date); err == nil {
			item.PublishedAt = date.UTC().Format(time.RFC3339)
		}
		if len([]rune(strings.TrimSpace(hit.Content))) >= 120 {
			item.Excerpt = relevantExcerpt(hit.Content, query)
			if len([]rune(strings.TrimSpace(item.Excerpt))) >= 120 {
				item.ReadStatus = "read"
				item.RetrievedAt = time.Now().UTC().Format(time.RFC3339)
			} else {
				item.Excerpt = ""
			}
		}
		results = append(results, item)
		if len(results) == limit {
			break
		}
	}
	return results, nil
}

func (c *Client) fetchDeepSeek(ctx context.Context, target, query string) (articleText, error) {
	if _, err := publicURL(target); err != nil {
		return articleText{}, err
	}
	var response struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := c.deepSeekRequest(ctx, "/fetch", map[string]string{"url": target}, &response); err != nil {
		return articleText{}, err
	}
	if len([]rune(strings.TrimSpace(response.Content))) < 120 {
		return articleText{}, errors.New("DeepSeek 未返回足够的网页正文")
	}
	excerpt := relevantExcerpt(response.Content, query)
	if len([]rune(strings.TrimSpace(excerpt))) < 120 {
		return articleText{}, errors.New("DeepSeek 未返回足够的网页正文摘录")
	}
	return articleText{Title: clean(response.Title, 200), URL: target, Excerpt: excerpt}, nil
}
