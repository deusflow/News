package news

import (
	"context"
	"sync"
	"time"

	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/rss"
	"github.com/deusflow/News/internal/scraper"
)

// scrapedCandidate pairs the Stage 1 keyword pre-score with the fetched article body and paywall check.
type scrapedCandidate struct {
	index          int
	pre            preScored
	item           *rss.FeedItem
	content        string // scraped body -> RSS description -> ""
	scrapeImageURL string
	isPaywalled    bool
	paywallReason  string
}

type articleFetcherFunc func(ctx context.Context, url string) (*scraper.ArticleContent, error)

// runScrapeStage fetches article text and og:image concurrently using pure HTTP (no AI calls),
// returning results in the exact candidate priority order produced by Stage 1.
func runScrapeStage(ctx context.Context, candidates []preScored, concurrency int) []scrapedCandidate {
	return runScrapeStageWithFetcher(ctx, candidates, concurrency, scraper.ExtractFullArticle)
}

func runScrapeStageWithFetcher(
	ctx context.Context,
	candidates []preScored,
	concurrency int,
	fetch articleFetcherFunc,
) []scrapedCandidate {
	if len(candidates) == 0 {
		return nil
	}
	if concurrency <= 0 {
		concurrency = 1
	}

	logger.Info("phase 1: parallel scraping", "workers", concurrency, "candidates", len(candidates))

	type scrapeJob struct {
		index int
		pre   preScored
	}

	jobs := make(chan scrapeJob, len(candidates))
	results := make(chan scrapedCandidate, len(candidates))

	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				results <- scrapeSingleCandidate(ctx, j.index, j.pre, fetch)
			}
		}()
	}

	for i, cand := range candidates {
		jobs <- scrapeJob{index: i, pre: cand}
	}
	close(jobs)

	wg.Wait()
	close(results)

	byIndex := make(map[int]scrapedCandidate, len(candidates))
	for r := range results {
		byIndex[r.index] = r
	}

	ordered := make([]scrapedCandidate, 0, len(byIndex))
	for i := 0; i < len(candidates); i++ {
		if r, ok := byIndex[i]; ok {
			ordered = append(ordered, r)
		}
	}
	logger.Info("phase 1 done", "scraped", len(ordered))
	return ordered
}

func scrapeSingleCandidate(ctx context.Context, index int, pre preScored, fetch articleFetcherFunc) scrapedCandidate {
	out := scrapedCandidate{
		index: index,
		pre:   pre,
		item:  pre.item,
	}
	if ctx.Err() != nil || pre.item == nil {
		return out
	}

	scrapeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ac, err := fetch(scrapeCtx, pre.item.Link)
	cancel()

	switch {
	case err == nil && ac != nil && ac.Content != "":
		out.content = ac.Content
		out.scrapeImageURL = ac.ImageURL
		out.isPaywalled = ac.IsPaywalled
		out.paywallReason = ac.PaywallReason
	case pre.item.Description != "":
		out.content = pre.item.Description
		logger.Warn("scrape failed, using RSS description", "url", pre.item.Link, "error", err)
		out.isPaywalled, out.paywallReason = scraper.IsPaywalledOrStub(out.content, pre.item.Link)
	default:
		logger.Warn("no content for item", "url", pre.item.Link, "error", err)
	}

	return out
}
