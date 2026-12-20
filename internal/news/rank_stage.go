package news

import "github.com/deusflow/News/internal/logger"

// runRankStage enriches translated items with full-text keyword scores, Denmark/Ukraine context,
// editorial impact signals, and returns them sorted by publish priority (strongest first).
func runRankStage(candidates []translatedCandidate, opts Options) []News {
	if len(candidates) == 0 {
		return nil
	}

	result := make([]News, 0, len(candidates))
	for _, c := range candidates {
		result = append(result, enrichAndScoreCandidate(c, opts))
	}

	// Stage 4 ordering: public-impact news first, then final combined Score descending.
	sortByPublishPriority(result)
	return result
}

func enrichAndScoreCandidate(c translatedCandidate, opts Options) News {
	n := c.news
	kwScore := c.pre.kwScore
	kwCat := c.pre.kwCat
	kwCategoryWeights := c.pre.kwCategoryWeights
	kwMatches := c.pre.kwMatches

	// Re-score on full text (title + scraped content) for final ranking precision.
	if opts.Keywords != nil && c.item != nil {
		fullText := c.item.Title
		if c.content != "" {
			fullText += " " + c.content
		}
		fullKwScore, fullKwCat, fullKwWeights, fullMatches := opts.Keywords.CalculateScoreDetailedWithMatches(fullText)
		fullKwScore = applySourceWeight(fullKwScore, c.item.Source)

		if fullKwScore > kwScore {
			kwScore = fullKwScore
			kwCat = fullKwCat
			kwCategoryWeights = fullKwWeights
			kwMatches = fullMatches
		}
	}

	n.KeywordCategoryWeights = kwCategoryWeights
	n.KeywordMatches = kwMatches
	n.HasDenmarkContext = hasDenmarkContext(kwCategoryWeights, kwMatches)
	n.HasUkraineContext = hasUkraineContext(kwMatches)

	// Auto-DK context: ONLY for domestic/regional Danish feeds or explicit domestic sections
	// (/indland/, etc.), so international /udland/ stories on Danish media are not misclassified.
	if !n.HasDenmarkContext && c.item != nil && c.item.Source != nil &&
		hasDomesticDanishSourceContext(c.item.Source.Name, c.item.Source.Categories, c.item.Link) {
		n.HasDenmarkContext = true
	}

	impactScore := calculateImpactScore(kwCategoryWeights)
	coreImpact, softScore, editorialAdjustment := calculateEditorialSignals(kwCategoryWeights)

	// AudienceScore (1..12) from AI is integrated strongly alongside keyword & impact signals.
	impactScore += n.AudienceScore * 5

	n.KeywordScore = kwScore
	n.ImpactScore = impactScore
	n.CoreImpactScore = coreImpact
	n.SoftScore = softScore
	n.EditorialAdjustment = editorialAdjustment
	n.Score += kwScore + impactScore + editorialAdjustment

	// Only fall back to keyword category if AI returned an unknown/default category.
	if n.Category == "" || n.Category == string(CategoryDefault) {
		if kwCat != "" && kwCat != "spam" {
			if coerced, ok := CoerceCategory(kwCat); ok {
				n.Category = string(coerced)
			}
		}
	}

	if opts.Config != nil && opts.Config.Feature.EnableDecisionLog {
		logger.Info("candidate decision",
			"title", n.Title,
			"source", n.SourceName,
			"category", n.Category,
			"keyword_score", n.KeywordScore,
			"impact_score", n.ImpactScore,
			"core_impact_score", n.CoreImpactScore,
			"soft_score", n.SoftScore,
			"editorial_adjustment", n.EditorialAdjustment,
			"audience_score", n.AudienceScore,
			"final_score", n.Score,
			"passes_public_impact_gate", PassesPublicImpactGate(n),
			"has_denmark_context", n.HasDenmarkContext,
			"has_ukraine_context", n.HasUkraineContext,
			"keyword_top_matches", topKeywordMatchesForLog(kwMatches, 8),
			"category_weights", formatCategoryWeightsForLog(kwCategoryWeights))
	}

	return n
}
