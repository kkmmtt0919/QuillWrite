package webresearch

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var rssTags = regexp.MustCompile(`<[^>]*>`)

// Bing's public RSS response is a best-effort fallback when a local SearXNG
// instance is absent or returns no candidates. It does not promise a time
// filter, so freshness still depends on publication metadata from the page.
func (c *Client) searchBingRSS(ctx context.Context, query string, limit int) ([]Source, error) {
	endpoint, err := url.Parse(c.bingRSSURL)
	if err != nil || endpoint.Scheme == "" || endpoint.Host == "" {
		return nil, fmt.Errorf("Bing RSS 地址无效")
	}
	params := endpoint.Query()
	params.Set("q", query)
	params.Set("format", "rss")
	params.Set("setlang", "zh-Hans")
	endpoint.RawQuery = params.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/rss+xml, application/xml")
	request.Header.Set("User-Agent", "QuillWrite/1.0 (article research)")
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &providerStatusError{Provider: "Bing RSS", Status: response.StatusCode}
	}
	var feed struct {
		Channel struct {
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
				PubDate     string `xml:"pubDate"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&feed); err != nil {
		return nil, fmt.Errorf("Bing RSS 内容无法解析: %w", err)
	}
	if limit <= 0 || limit > 8 {
		limit = 8
	}
	results := make([]Source, 0, limit)
	for _, item := range feed.Channel.Items {
		parsed, err := publicURL(strings.TrimSpace(item.Link))
		if err != nil || strings.TrimSpace(item.Title) == "" {
			continue
		}
		snippet := html.UnescapeString(rssTags.ReplaceAllString(item.Description, " "))
		result := Source{Title: clean(html.UnescapeString(item.Title), 200), Provider: "bing_rss", URL: parsed.String(), Domain: strings.ToLower(parsed.Hostname()), Snippet: clean(snippet, 500), ReadStatus: "unread"}
		if published, err := time.Parse(time.RFC1123Z, strings.TrimSpace(item.PubDate)); err == nil {
			result.PublishedAt = published.UTC().Format(time.RFC3339)
		} else if published, err := time.Parse(time.RFC1123, strings.TrimSpace(item.PubDate)); err == nil {
			result.PublishedAt = published.UTC().Format(time.RFC3339)
		}
		results = append(results, result)
		if len(results) == limit {
			break
		}
	}
	return results, nil
}
