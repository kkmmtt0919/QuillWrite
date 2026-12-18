package webresearch

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

type ResearchTiming struct {
	Stage   string
	Index   int
	Elapsed time.Duration
	Count   int
	Failed  bool
}

func (c *Client) timing(stage string, index int, elapsed time.Duration, count int, failed bool) {
	event := ResearchTiming{stage, index, elapsed, count, failed}
	log.Printf("research_timing stage=%s index=%d elapsed=%s count=%d failed=%t", stage, index, elapsed, count, failed)
	if c != nil && c.OnTiming != nil {
		c.OnTiming(event)
	}
}

type providerStatusError struct {
	Provider string
	Status   int
}

func (e *providerStatusError) Error() string {
	return fmt.Sprintf("%s 返回 HTTP %d", e.Provider, e.Status)
}
func isRateLimited(err error) bool {
	var status *providerStatusError
	return errors.As(err, &status) && status.Status == 429
}

func boundedWorkers(value, maximum int) int {
	if value < 1 {
		return 1
	}
	if value > maximum {
		return maximum
	}
	return value
}

type searchResult struct {
	sources []Source
	err     error
	elapsed time.Duration
}

// searchCandidates consumes results in query order. Work already started counts
// against the five-query budget, including work discarded after an early stop.
func (c *Client) searchCandidates(ctx context.Context, queries []string, question string, recent bool, result *Session, report func(string, int, int)) {
	workCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workersLimit := boundedWorkers(c.QueryConcurrency, 2)
	futures := make([]chan searchResult, len(queries))
	started, consumed := 0, 0
	defer func() {
		cancel()
		workers.Wait()
		for i := consumed; i < started; i++ {
			r := <-futures[i]
			c.timing("search_discarded", i, r.elapsed, len(r.sources), r.err != nil)
		}
	}()
	seen := map[string]bool{}
	rateLimits := 0
	for consumed < len(queries) && ctx.Err() == nil {
		for started < len(queries) && started-consumed < workersLimit && ctx.Err() == nil {
			index, query := started, queries[started]
			futures[index] = make(chan searchResult, 1)
			result.Queries = append(result.Queries, query)
			result.SearchCount++
			started++
			workers.Add(1)
			go func(out chan<- searchResult) {
				defer workers.Done()
				begin := time.Now()
				sources, err := c.Search(workCtx, query, recent, 8)
				out <- searchResult{sources, err, time.Since(begin)}
			}(futures[index])
		}
		if consumed == started {
			break
		}
		var item searchResult
		select {
		case item = <-futures[consumed]:
		case <-ctx.Done():
			return
		}
		index := consumed
		consumed++
		c.timing("search", index, item.elapsed, len(item.sources), item.err != nil)
		if item.err != nil {
			result.Message = "搜索请求失败：" + item.err.Error()
			if isRateLimited(item.err) {
				workersLimit = 1
				rateLimits++
				if rateLimits >= 2 {
					break
				}
			}
		} else {
			for _, source := range item.sources {
				if len(result.Sources) >= 20 {
					break
				}
				key := strings.TrimSuffix(source.URL, "/")
				if seen[key] {
					continue
				}
				seen[key] = true
				source.Query = queries[index]
				source.RecentConfirmed = isRecent(source.PublishedAt, recent)
				score(&source, question, recent)
				result.Sources = append(result.Sources, source)
			}
			report("searching", len(result.Sources), 0)
		}
		if len(result.Sources) >= 20 || consumed >= 3 && enoughEvidence(result.Sources, recent) {
			break
		}
	}
}

// Search snippets alone cannot justify an early stop. Require usable original text.
func enoughEvidence(sources []Source, recent bool) bool {
	ranked := append([]Source(nil), sources...)
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].RankScore > ranked[j].RankScore })
	count, checked := 0, 0
	for _, source := range ranked {
		if source.RelevanceScore < 0.2 {
			continue
		}
		checked++
		if source.ReadStatus == "read" && len([]rune(strings.TrimSpace(source.Excerpt))) >= 120 && source.RelevanceScore >= 0.2 && (!recent || source.RecentConfirmed) {
			count++
		}
		if checked == 8 {
			break
		}
	}
	return count >= 5
}
