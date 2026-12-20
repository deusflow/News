package news

import (
	"context"
	"time"

	"github.com/deusflow/News/internal/ai"
	"github.com/deusflow/News/internal/config"
	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/metrics"
	"github.com/deusflow/News/internal/rss"
)

// News - основная структура новости
type News struct {
	Title     string
	Content   string
	Link      string
	Published time.Time
	Category  string
	Score     int

	// KeywordScore and ImpactScore are explicit ranking signals.
	// Score remains the final combined value used for ordering.
	KeywordScore           int
	ImpactScore            int
	CoreImpactScore        int
	SoftScore              int
	EditorialAdjustment    int
	AudienceScore          int
	KeywordCategoryWeights map[string]int
	KeywordMatches         []config.KeywordMatch
	HasDenmarkContext      bool
	HasUkraineContext      bool

	SourceName string
	SourceLang string

	Summary          string    `json:"summary"`
	SummaryDanish    string    `json:"danish"`
	SummaryUkrainian string    `json:"ukrainian"`
	TitleDanish      string    `json:"title_danish"`
	TitleUkrainian   string    `json:"title_ukrainian"`
	StoryClusterKey  string    `json:"story_cluster_key,omitempty"`
	ConcreteAnchor   string    `json:"concrete_anchor,omitempty"`
	Embedding        []float32 `json:"-"`
	Mood             string    `json:"mood"`
	Tags             []string  `json:"tags"`
	TLDR             string    `json:"tldr"`
	FunFact          string    `json:"fun_fact"`
	WhyItMatters     string    `json:"why_it_matters"`
	IsExclusive      bool      `json:"is_exclusive"`
	IsLongread       bool      `json:"is_longread"`

	ImageURL string
	ImageAlt string
	VideoURL string `json:"video_url,omitempty"`

	ReplyToMessageID int `json:"reply_to_message_id,omitempty"`
}

type Options struct {
	MaxAge            time.Duration
	PerSource         int
	ScrapeMaxArticles int
	ScrapeConcurrency int

	// Dedupe allows skipping already-sent items before AI.
	Dedupe DedupeChecker

	// AICache allows caching AI translations to avoid paying AI twice on retries or delivery errors.
	AICache AICacheChecker

	// ГЛАВНОЕ ИЗМЕНЕНИЕ: Используем интерфейс, а не конкретные клиенты
	AI       ai.Provider
	Config   *config.Config
	Metrics  *metrics.Metrics
	Keywords *config.KeywordsConfig
}

// AICacheChecker provides access to cached AI translations.
type AICacheChecker interface {
	GetCachedAITranslation(hash string) (string, error)
	SaveCachedAITranslation(hash, link, title, responseJSON string) error
}

// DedupeChecker provides pre-AI duplicate checks without importing app.
type DedupeChecker interface {
	GenerateNewsHash(title, link string) string
	IsAlreadySent(hash string) bool
	IsSourceURLSent(sourceURL string) bool
}

// preScored holds a candidate after cheap keyword evaluation but before AI.
// Package-level so helpers like applyCrossSourceBoost can operate on it.
type preScored struct {
	item              *rss.FeedItem
	kwScore           int
	kwCat             string
	kwCategoryWeights map[string]int
	kwMatches         []config.KeywordMatch
}

// FilterAndTranslateWithOptions executes the 4-stage news processing pipeline:
//  1. Prefilter: age, URL/history dedup, keyword scoring, cross-source boost, pool selection & triage
//  2. Scrape: concurrent HTTP article extraction and paywall/stub checks (no AI)
//  3. Translate: sequential AI translation, Ukrainian/number verification, and stub/duplicate skips
//  4. Rank: full-text re-scoring, DK/UA context enrichment, and priority ordering
func FilterAndTranslateWithOptions(ctx context.Context, items []*rss.FeedItem, opts Options) ([]News, error) {
	logger.Info("starting news fetch cycle")
	logger.Info("received raw items from RSS", "count", len(items))

	pre := runPrefilterStage(ctx, items, opts)
	if len(pre.candidates) == 0 {
		logger.Info("no candidates passed keyword pre-filter or AI triage")
		return nil, nil
	}

	scraped := runScrapeStage(ctx, pre.candidates, opts.ScrapeConcurrency)

	translated, err := runTranslateStage(ctx, scraped, pre.maxAICandidates, opts)
	if err != nil {
		return nil, err
	}

	return runRankStage(translated, opts), nil
}
