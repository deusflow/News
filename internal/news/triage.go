package news

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/deusflow/News/internal/ai"
	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/rss"
)

// triageHeadline is a lightweight representation for AI triage.
type triageHeadline struct {
	Index int
	Title string
	Source string
}

// triageResponse is what the AI returns: a list of selected headline indices.
type triageResponse struct {
	Selected []int `json:"selected"`
}

// triageSystemPrompt is a minimal prompt for the cheap headline triage call.
const triageSystemPrompt = `You are a news editor for a bilingual Telegram channel targeting Ukrainians living in Denmark.
You receive a numbered list of news headlines.
Your task: pick up to 3 headlines that would be MOST important or interesting for your audience.

Criteria for selection:
- Direct impact on daily life in Denmark (laws, taxes, housing, transport, healthcare)
- Schools, kindergartens, vocational schools, teenagers, and education in Denmark (folkeskole, erhvervsskole, EUD/EUX, gymnasium, børnehave, vuggestue, daginstitution, SFO, family/børnepenge)
- Labor market, jobs, apprenticeships (lærling/læreplads), worker rights, wages, and practical living/renting in Denmark
- Major positive national developments (tax relief/skattelettelser, free public services, major student/family benefits, high job growth, medical/tech breakthroughs)
- Major national events with lasting consequences (political/legal crises, large-scale emergencies) — NOT routine isolated crime unless it changes a law or policy
- Topics relevant to foreigners/immigrants in Denmark
- Warm, funny, uplifting, or fascinating Danish stories that brighten the feed (e.g. Christmas traditions, fighter jets in Christmas-tree formation, clever city/nature projects, Danish games/culture, free festivals)

Do NOT pick: interactive Q&A widgets ("Spørg ..."), foreign local crimes/shootings/traffic accidents outside Denmark, sports results, celebrity gossip, weather, minor local incidents, routine municipal budgets, foreign internal party debates, or paywalled stubs.

Return ONLY valid JSON: {"selected": [0, 5, 12]}
If none are worth selecting, return: {"selected": []}
No explanations, no markdown.`

// runTriage sends a single cheap AI request to evaluate rejected headlines
// and rescue potentially interesting ones that keyword scoring missed.
//
// It returns the indices (into the rejected slice) of headlines the AI selected.
// The caller is responsible for merging them into topCandidates.
func runTriage(ctx context.Context, rejected []triageHeadline, provider ai.Provider) []int {
	if len(rejected) == 0 {
		return nil
	}

	// Build the headline list
	var sb strings.Builder
	sb.WriteString("Headlines:\n")
	for i, h := range rejected {
		fmt.Fprintf(&sb, "%d: [%s] %s\n", i, h.Source, h.Title)
	}

	userPrompt := sb.String()

	var (
		rawJSON string
		err     error
	)
	if rp, ok := provider.(ai.RoutineProvider); ok {
		rawJSON, err = rp.GenerateRoutine(ctx, triageSystemPrompt, userPrompt)
	} else {
		rawJSON, err = provider.GenerateRaw(ctx, triageSystemPrompt, userPrompt)
	}
	if err != nil {
		logger.Warn("AI triage failed, skipping rescue", "error", err)
		return nil
	}

	cleanedJSON := ai.SanitizeJSON(rawJSON)
	if cleanedJSON == "" {
		logger.Warn("AI triage returned no parseable JSON", "raw", rawJSON)
		return nil
	}

	var result triageResponse
	if err := json.Unmarshal([]byte(cleanedJSON), &result); err != nil {
		logger.Warn("AI triage JSON parse failed", "error", err, "raw", rawJSON, "sanitized", cleanedJSON)
		return nil
	}

	// Validate indices
	valid := make([]int, 0, len(result.Selected))
	for _, idx := range result.Selected {
		if idx >= 0 && idx < len(rejected) {
			valid = append(valid, idx)
		}
	}

	if len(valid) > 0 {
		titles := make([]string, len(valid))
		for i, idx := range valid {
			titles[i] = rejected[idx].Title
		}
		logger.Info("AI triage rescued candidates",
			"count", len(valid),
			"titles", strings.Join(titles, " | "))
	}

	return valid
}



// collectRejectedHeadlines builds the list of headlines that did NOT pass
// the keyword pre-filter, for AI triage evaluation.
func collectRejectedHeadlines(items []*rss.FeedItem, picked map[string]bool) []triageHeadline {
	var rejected []triageHeadline
	for _, item := range items {
		if picked[item.Link] {
			continue
		}
		rejected = append(rejected, triageHeadline{
			Index:  len(rejected),
			Title:  item.Title,
			Source: item.Source.Name,
		})
	}
	return rejected
}
