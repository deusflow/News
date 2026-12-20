package news

import (
	"context"
	"sort"
	"time"

	"github.com/deusflow/News/internal/ai"
	"github.com/deusflow/News/internal/config"
	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/rss"
)

// prefilterResult holds the candidate pool and AI budget produced by Stage 1.
type prefilterResult struct {
	candidates      []preScored
	maxAICandidates int
	totalUnique     int
}

// runPrefilterStage filters recent unique RSS items, applies pre-AI dedup, scores by
// keywords + cross-source boost, picks the 50/50 + oversampled scrape pool, and rescues
// overlooked headlines via cheap AI triage.
func runPrefilterStage(ctx context.Context, items []*rss.FeedItem, opts Options) prefilterResult {
	minKeywordScoreForAI := getMinKeywordScoreForAI()
	maxAICandidates := resolveMaxAICandidates(opts)

	candidates := filterAndSortRecentUnique(items, opts.MaxAge, opts.Dedupe)
	totalUnique := len(candidates)

	scored := scoreCandidatesByKeywords(candidates, opts.Keywords)
	applyCrossSourceBoost(scored)
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].kwScore > scored[j].kwScore
	})

	topCandidates, primaryLen, picked, sourceCounts := selectCandidatePool(
		scored,
		opts.PerSource,
		maxAICandidates,
		minKeywordScoreForAI,
	)

	logger.Info("keyword pre-filter done",
		"total_candidates", totalUnique,
		"passed_filter", len(topCandidates),
		"ai_budget", maxAICandidates,
		"rejected", totalUnique-len(topCandidates),
		"primary_used", primaryLen,
		"min_keyword_score", minKeywordScoreForAI)

	if opts.AI != nil {
		topCandidates = rescueWithTriage(
			ctx,
			candidates,
			scored,
			topCandidates,
			picked,
			sourceCounts,
			primaryLen,
			maxAICandidates,
			opts.PerSource,
			opts.AI,
		)
	}

	return prefilterResult{
		candidates:      topCandidates,
		maxAICandidates: maxAICandidates,
		totalUnique:     totalUnique,
	}
}

func resolveMaxAICandidates(opts Options) int {
	maxAICandidates := opts.ScrapeMaxArticles
	if maxAICandidates <= 0 {
		maxAICandidates = 5
	}
	// Never scrape/send more articles than the free AI run quota (leaving 1 slot for triage).
	if opts.Config != nil && opts.Config.AI.MaxGeminiRequests > 1 {
		budget := opts.Config.AI.MaxGeminiRequests - 1
		if maxAICandidates > budget {
			maxAICandidates = budget
		}
	}
	return maxAICandidates
}

func itemPublishTime(item *rss.FeedItem) *time.Time {
	if item == nil {
		return nil
	}
	if item.PublishedParsed != nil {
		return item.PublishedParsed
	}
	return item.UpdatedParsed
}

func filterAndSortRecentUnique(items []*rss.FeedItem, maxAge time.Duration, dedupe DedupeChecker) []*rss.FeedItem {
	cutoff := time.Now().Add(-maxAge)
	unique := make(map[string]*rss.FeedItem)
	for _, item := range items {
		pubTime := itemPublishTime(item)
		if pubTime != nil && pubTime.After(cutoff) {
			unique[item.Link] = item
		}
	}

	candidates := make([]*rss.FeedItem, 0, len(unique))
	for _, item := range unique {
		candidates = append(candidates, item)
	}

	sort.Slice(candidates, func(i, j int) bool {
		ti := itemPublishTime(candidates[i])
		tj := itemPublishTime(candidates[j])
		if ti == nil || tj == nil {
			return false
		}
		if !ti.Equal(*tj) {
			return ti.After(*tj)
		}
		return candidates[i].Source.Priority > candidates[j].Source.Priority
	})
	logger.Info("unique items after dedup", "count", len(candidates))

	if dedupe == nil {
		return candidates
	}

	filtered := candidates[:0]
	for _, item := range candidates {
		if dedupe.IsSourceURLSent(item.Link) {
			logger.Info("pre-AI dedup: source URL already sent", "title", item.Title, "source", item.Source.Name)
			continue
		}
		hash := dedupe.GenerateNewsHash(item.Title, item.Link)
		if dedupe.IsAlreadySent(hash) {
			logger.Info("pre-AI dedup: hash already sent", "title", item.Title, "source", item.Source.Name)
			continue
		}
		filtered = append(filtered, item)
	}
	if len(filtered) < len(candidates) {
		logger.Info("pre-AI dedup applied", "before", len(candidates), "after", len(filtered))
	}
	return filtered
}

func applySourceWeight(rawScore int, source *rss.FeedSource) int {
	if source == nil {
		return rawScore
	}
	multiplier := 1.0 + (float64(source.Weight) * 0.05)
	if multiplier < 0.5 {
		multiplier = 0.5
	}
	return int(float64(rawScore) * multiplier)
}

func scoreCandidatesByKeywords(candidates []*rss.FeedItem, keywords *config.KeywordsConfig) []preScored {
	scored := make([]preScored, 0, len(candidates))
	for _, item := range candidates {
		kwScore := 0
		kwCat := ""
		kwCategoryWeights := map[string]int{}
		var kwMatches []config.KeywordMatch
		if keywords != nil {
			// Cap RSS teaser at 280 runes so verbose feeds (Kristeligt Dagblad) don't drown short DR/TV2 teasers.
			text := item.Title
			if item.Description != "" {
				text += " " + truncateContentRunes(item.Description, 280)
			}
			kwScore, kwCat, kwCategoryWeights, kwMatches = keywords.CalculateScoreDetailedWithMatches(text)
		}

		kwScore = applySourceWeight(kwScore, item.Source)
		scored = append(scored, preScored{
			item:              item,
			kwScore:           kwScore,
			kwCat:             kwCat,
			kwCategoryWeights: kwCategoryWeights,
			kwMatches:         kwMatches,
		})
	}
	return scored
}

func canPickCandidate(s preScored, picked map[string]bool, sourceCounts map[string]int, perSource int) bool {
	if picked[s.item.Link] {
		return false
	}
	if perSource > 0 && s.item.Source != nil {
		if sourceCounts[s.item.Source.Name] >= perSource {
			return false
		}
		sourceCounts[s.item.Source.Name]++
	}
	picked[s.item.Link] = true
	return true
}

func selectCandidatePool(scored []preScored, perSource, maxAICandidates, minKeywordScore int) ([]preScored, int, map[string]bool, map[string]int) {
	primarySlots := maxAICandidates
	reserveSlots := 0
	if maxAICandidates >= 4 {
		primarySlots = maxAICandidates / 2
		reserveSlots = maxAICandidates - primarySlots
	}

	primary := make([]preScored, 0, primarySlots)
	reserve := make([]preScored, 0, reserveSlots)
	picked := make(map[string]bool, maxAICandidates)
	sourceCounts := make(map[string]int)

	for _, s := range scored {
		if s.kwScore >= minKeywordScore && len(primary) < primarySlots {
			if canPickCandidate(s, picked, sourceCounts, perSource) {
				primary = append(primary, s)
			}
		}
	}

	if reserveSlots > 0 {
		for _, s := range scored {
			if len(reserve) >= reserveSlots {
				break
			}
			if s.kwScore < minKeywordScore && isVIPKeywordMatch(s.kwMatches) {
				if canPickCandidate(s, picked, sourceCounts, perSource) {
					reserve = append(reserve, s)
				}
			}
		}
		for _, s := range scored {
			if len(reserve) >= reserveSlots {
				break
			}
			if s.kwScore < minKeywordScore && !isVIPKeywordMatch(s.kwMatches) &&
				isBorderlineKeywordScore(s.kwScore, minKeywordScore) &&
				(hasDenmarkContext(s.kwCategoryWeights, s.kwMatches) || hasUkraineContext(s.kwMatches)) {
				if canPickCandidate(s, picked, sourceCounts, perSource) {
					reserve = append(reserve, s)
				}
			}
		}
	}

	// Oversample up to maxAICandidates + 14 so paywalled stubs filtered in Stage 3 don't waste AI slots.
	maxScrapeCandidates := maxAICandidates + 14
	topCandidates := append(primary, reserve...)
	for _, s := range scored {
		if len(topCandidates) >= maxScrapeCandidates {
			break
		}
		if s.kwScore >= minKeywordScore {
			if canPickCandidate(s, picked, sourceCounts, perSource) {
				topCandidates = append(topCandidates, s)
			}
		}
	}

	return topCandidates, len(primary), picked, sourceCounts
}

func rescueWithTriage(
	ctx context.Context,
	candidates []*rss.FeedItem,
	scored, topCandidates []preScored,
	picked map[string]bool,
	sourceCounts map[string]int,
	primaryLen, maxAICandidates, perSource int,
	provider ai.Provider,
) []preScored {
	rejected := collectRejectedHeadlines(candidates, picked)
	if len(rejected) == 0 {
		return topCandidates
	}

	triageSlots := 2
	if rem := maxAICandidates - len(topCandidates); rem > triageSlots {
		triageSlots = min(3, rem)
	}

	rescued := runTriage(ctx, rejected, provider)
	if len(rescued) == 0 {
		return topCandidates
	}

	rejectedItems := make([]*rss.FeedItem, 0, len(rejected))
	for _, item := range candidates {
		if !picked[item.Link] {
			rejectedItems = append(rejectedItems, item)
		}
	}

	scoredByLink := make(map[string]preScored, len(scored))
	for _, s := range scored {
		scoredByLink[s.item.Link] = s
	}

	var triagePicked []preScored
	for _, rIdx := range rescued {
		if len(triagePicked) >= triageSlots || rIdx >= len(rejectedItems) {
			break
		}
		item := rejectedItems[rIdx]
		if s, ok := scoredByLink[item.Link]; ok {
			if canPickCandidate(s, picked, sourceCounts, perSource) {
				triagePicked = append(triagePicked, s)
			}
		}
	}

	if len(triagePicked) == 0 {
		return topCandidates
	}

	// Splice rescued items immediately after primary slots so they fall inside the AI budget.
	insertPos := min(primaryLen, len(topCandidates))
	merged := make([]preScored, 0, len(topCandidates)+len(triagePicked))
	merged = append(merged, topCandidates[:insertPos]...)
	merged = append(merged, triagePicked...)
	merged = append(merged, topCandidates[insertPos:]...)

	logger.Info("AI triage added candidates",
		"rescued", len(triagePicked),
		"total_after_triage", len(merged))
	return merged
}
