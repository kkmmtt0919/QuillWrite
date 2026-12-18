package webresearch

import (
	"context"
	"strings"
	"sync"
	"time"
)

type readResult struct {
	article articleText
	err     error
	elapsed time.Duration
	cached  bool
}

// readCandidates starts at most eight checks, including checks still in flight.
// Results are applied in the original ranking order, regardless of completion order.
func (c *Client) readCandidates(ctx context.Context, result *Session, question string, recent bool, report func(string, int, int)) map[string]bool {
	workCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	indices := make([]int, 0, 8)
	for i, source := range result.Sources {
		if source.RelevanceScore >= 0.2 {
			indices = append(indices, i)
		}
		if len(indices) == 8 {
			break
		}
	}
	futures := make([]chan readResult, len(indices))
	started, consumed, readCount, usable, rateLimits := 0, 0, 0, 0, 0
	limit := boundedWorkers(c.ReadConcurrency, 3)
	defer func() {
		cancel()
		workers.Wait()
		for i := consumed; i < started; i++ {
			r := <-futures[i]
			if !r.cached {
				c.timing("fetch_discarded", indices[i], r.elapsed, 0, r.err != nil)
			}
		}
	}()
	readURLs := map[string]bool{}
	report("reading", len(result.Sources), 0)
	for consumed < len(indices) && usable < 5 && ctx.Err() == nil {
		for started < len(indices) && started-consumed < limit && ctx.Err() == nil {
			index := indices[started]
			source := result.Sources[index]
			out := make(chan readResult, 1)
			futures[started] = out
			started++
			if source.ReadStatus == "read" {
				out <- readResult{cached: true}
				continue
			}
			workers.Add(1)
			go func(source Source, out chan<- readResult) {
				defer workers.Done()
				begin := time.Now()
				var article articleText
				var err error
				if c.DeepSeekAPIKey != "" {
					article, err = c.fetchDeepSeek(workCtx, source.URL, source.Query)
				} else {
					article, err = readArticle(workCtx, source.URL, source.Query)
				}
				out <- readResult{article: article, err: err, elapsed: time.Since(begin)}
			}(source, out)
		}
		if consumed == started {
			break
		}
		var r readResult
		select {
		case r = <-futures[consumed]:
		case <-ctx.Done():
			return readURLs
		}
		index := indices[consumed]
		consumed++
		if r.cached {
			c.timing("body_cached", index, 0, readCount, false)
		} else {
			c.timing("fetch", index, r.elapsed, readCount, r.err != nil)
		}
		item := &result.Sources[index]
		if r.err != nil {
			item.ReadStatus = "unavailable"
			if isRateLimited(r.err) {
				limit = 1
				rateLimits++
				if rateLimits >= 2 {
					break
				}
			}
			continue
		}
		if !r.cached {
			if r.article.URL != "" {
				parsed, err := publicURL(r.article.URL)
				if err != nil {
					item.ReadStatus = "unavailable"
					continue
				}
				item.URL, item.Domain = parsed.String(), strings.ToLower(parsed.Hostname())
			}
			if r.article.Title != "" {
				item.Title = r.article.Title
			}
			item.Excerpt = r.article.Excerpt
			if r.article.PublishedAt != "" {
				item.PublishedAt = r.article.PublishedAt
			}
			item.ReadStatus = "read"
			item.RecentConfirmed = isRecent(item.PublishedAt, recent)
			item.RetrievedAt = time.Now().UTC().Format(time.RFC3339)
			score(item, question, recent)
		}
		key := strings.TrimSuffix(item.URL, "/")
		if !readURLs[key] {
			readURLs[key] = true
			readCount++
			if len([]rune(strings.TrimSpace(item.Excerpt))) >= 120 && item.RelevanceScore >= 0.2 && (!recent || item.RecentConfirmed) {
				usable++
			}
		}
		report("reading", len(result.Sources), readCount)
	}
	report("reading", len(result.Sources), readCount)
	return readURLs
}

// Redirects may lead different candidates to the same original page.
func uniqueFinalSources(sources []Source) []Source {
	indices := map[string]int{}
	unique := make([]Source, 0, len(sources))
	for _, source := range sources {
		key := strings.TrimSuffix(source.URL, "/")
		if index, exists := indices[key]; exists {
			previous := unique[index]
			previousUsable := previous.ReadStatus == "read" && len([]rune(strings.TrimSpace(previous.Excerpt))) >= 120 && previous.RelevanceScore >= 0.2
			currentUsable := source.ReadStatus == "read" && len([]rune(strings.TrimSpace(source.Excerpt))) >= 120 && source.RelevanceScore >= 0.2
			if !previousUsable && currentUsable || previous.ReadStatus != "read" && source.ReadStatus == "read" {
				unique[index] = source
			}
			continue
		}
		indices[key] = len(unique)
		unique = append(unique, source)
	}
	return unique
}
