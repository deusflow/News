package news

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/rss"
	"github.com/deusflow/News/internal/scraper"
)

// translatedCandidate carries a translated & validated News item together with its
// pre-score metadata and scraped body into Stage 4 ranking.
type translatedCandidate struct {
	news    News
	pre     preScored
	item    *rss.FeedItem
	content string
}

// runTranslateStage sequentially filters paywalls/stubs and same-run duplicate headlines,
// then runs AI translation/verification (or dry-run simulation) up to maxAICandidates.
func runTranslateStage(
	ctx context.Context,
	scraped []scrapedCandidate,
	maxAICandidates int,
	opts Options,
) ([]translatedCandidate, error) {
	logger.Info("phase 2: sequential AI processing", "scraped_items", len(scraped), "max_ai_candidates", maxAICandidates)

	maxAIAttempts := resolveMaxAIAttempts(maxAICandidates, opts)
	ready := make([]translatedCandidate, 0, maxAICandidates)
	var processedTitles []string
	aiAttempts := 0
	aiErrors := 0

	for idx, s := range scraped {
		if len(ready) >= maxAICandidates || aiAttempts >= maxAIAttempts {
			logger.Info("reached max AI candidates budget after skipping stubs/paywalls",
				"ready_items", len(ready),
				"processed_ai_items", aiAttempts,
				"remaining_scraped_skipped", len(scraped)-idx)
			break
		}
		if ctx.Err() != nil {
			logger.Warn("context cancelled, stopping early", "completed", len(ready)+aiErrors)
			break
		}

		if shouldSkipBeforeAI(s, processedTitles) {
			continue
		}

		aiAttempts++
		n, err := translateSingleCandidate(ctx, s, opts)
		if err != nil {
			logger.Error("AI failed for item", "index", s.index+1, "title", s.item.Title, "error", err)
			if opts.Metrics != nil {
				opts.Metrics.IncrementFailedTranslations()
			}
			aiErrors++
			continue
		}
		if n == nil {
			continue
		}

		processedTitles = append(processedTitles, s.item.Title)
		if opts.AI != nil && opts.Metrics != nil {
			opts.Metrics.IncrementSuccessfulTranslations()
		}

		if opts.AI != nil && n.AudienceScore < 3 {
			logger.Info("audience_score below threshold, skipping",
				"title", n.Title,
				"source", n.SourceName,
				"audience_score", n.AudienceScore)
			continue
		}

		ready = append(ready, translatedCandidate{
			news:    *n,
			pre:     s.pre,
			item:    s.item,
			content: s.content,
		})
	}

	logger.Info("phase 2 done", "ready", len(ready), "errors", aiErrors)

	if len(ready) == 0 && aiAttempts > 0 && aiErrors >= aiAttempts {
		return nil, fmt.Errorf("all AI candidates failed processing (%d AI errors out of %d candidates attempted, check AI quota/API keys)", aiErrors, aiAttempts)
	}

	return ready, nil
}

func resolveMaxAIAttempts(maxAICandidates int, opts Options) int {
	maxAIAttempts := maxAICandidates + 2
	if opts.Config != nil && opts.Config.AI.MaxGeminiRequests > 1 {
		if capByQuota := opts.Config.AI.MaxGeminiRequests - 1; capByQuota > 0 && maxAIAttempts > capByQuota {
			maxAIAttempts = capByQuota
		}
	}
	return maxAIAttempts
}

func shouldSkipBeforeAI(s scrapedCandidate, processedTitles []string) bool {
	if s.item == nil {
		return true
	}
	sourceName := ""
	if s.item.Source != nil {
		sourceName = s.item.Source.Name
	}

	if s.isPaywalled {
		logger.Warn("Skipping paywalled or stub article before AI",
			"index", s.index+1,
			"title", s.item.Title,
			"source", sourceName,
			"url", s.item.Link,
			"reason", s.paywallReason)
		return true
	}
	if isPay, reason := scraper.IsPaywalledOrStub(s.content, s.item.Link); isPay {
		logger.Warn("Skipping paywalled or stub article before AI",
			"index", s.index+1,
			"title", s.item.Title,
			"source", sourceName,
			"url", s.item.Link,
			"reason", reason)
		return true
	}
	if dup, matchedTitle := isSameRunDuplicateTitle(s.item.Title, processedTitles); dup {
		logger.Info("Skipping same-run duplicate headline before AI",
			"index", s.index+1,
			"title", s.item.Title,
			"matched_title", matchedTitle,
			"source", sourceName)
		return true
	}
	return false
}

func translateSingleCandidate(ctx context.Context, s scrapedCandidate, opts Options) (*News, error) {
	if opts.AI == nil {
		return buildDryRunNewsWithoutAI(s.item, s.content, s.scrapeImageURL), nil
	}
	return processItemWithContent(ctx, s.item, s.index, s.content, s.scrapeImageURL, opts)
}

func isSameRunDuplicateTitle(title string, processedTitles []string) (bool, string) {
	normNew := strings.ToLower(strings.Join(strings.Fields(title), " "))
	if normNew == "" {
		return false, ""
	}
	newBigrams := titleBigrams(normNew)
	for _, prev := range processedTitles {
		normPrev := strings.ToLower(strings.Join(strings.Fields(prev), " "))
		if normNew == normPrev || jaccardBigrams(newBigrams, titleBigrams(normPrev)) >= 0.55 {
			return true, prev
		}
	}
	return false, ""
}

func buildDryRunNewsWithoutAI(item *rss.FeedItem, content, scrapeImageURL string) *News {
	if item == nil {
		return nil
	}
	published := time.Now()
	if pubTime := itemPublishTime(item); pubTime != nil {
		published = *pubTime
	}
	imgURL := scrapeImageURL
	if imgURL == "" && item.Image != nil {
		imgURL = item.Image.URL
	}
	sourceName := ""
	sourceLang := ""
	if item.Source != nil {
		sourceName = item.Source.Name
		sourceLang = item.Source.Lang
	}
	n := &News{
		Title:            item.Title,
		Link:             item.Link,
		Published:        published,
		Category:         string(CategoryDefault),
		SourceName:       sourceName,
		SourceLang:       sourceLang,
		Content:          content,
		TitleDanish:      item.Title,
		TitleUkrainian:   item.Title,
		SummaryDanish:    "(dry-run without AI key: only RSS/scraper/keyword scoring ran)",
		SummaryUkrainian: "(dry-run без AI-ключа: виконано збір RSS, скрапінг, фільтр paywall та скоринг)",
		TLDR:             "🧪 DRY-RUN (без AI-ключа)",
		Mood:             "neutral",
		ImageURL:         imgURL,
	}
	n.Score = calculateScore(*n)
	return n
}
