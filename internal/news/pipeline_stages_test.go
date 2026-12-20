package news

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/deusflow/News/internal/config"
	"github.com/deusflow/News/internal/rss"
	"github.com/deusflow/News/internal/scraper"
	"github.com/mmcdole/gofeed"
)

type stubDedupe struct {
	sentURLs   map[string]bool
	sentHashes map[string]bool
}

func (d *stubDedupe) GenerateNewsHash(title, link string) string { return title + "|" + link }
func (d *stubDedupe) IsAlreadySent(hash string) bool             { return d.sentHashes[hash] }
func (d *stubDedupe) IsSourceURLSent(sourceURL string) bool      { return d.sentURLs[sourceURL] }

func loadRealKeywordsForTest(t *testing.T) *config.KeywordsConfig {
	t.Helper()
	kw, err := config.LoadKeywords("../../configs/keywords.yaml")
	if err != nil {
		t.Fatalf("LoadKeywords() failed: %v", err)
	}
	return kw
}

func TestRunPrefilterStage_FiltersExpiredDedupAndCapsPerSource(t *testing.T) {
	t.Setenv("MIN_KEYWORD_SCORE", "4")
	now := time.Now()
	old := now.Add(-48 * time.Hour)

	srcDR := &rss.FeedSource{Name: "DR Nyheder", Priority: 10, Weight: 4}
	items := []*rss.FeedItem{
		{
			Item:   &gofeed.Item{Title: "Old story", Link: "https://dr.dk/old", PublishedParsed: &old},
			Source: srcDR,
		},
		{
			Item:   &gofeed.Item{Title: "Already sent", Link: "https://dr.dk/sent", PublishedParsed: &now},
			Source: srcDR,
		},
		{
			Item:   &gofeed.Item{Title: "Regeringen indfører nye regler for folkeskole i Danmark", Link: "https://dr.dk/1", PublishedParsed: &now},
			Source: srcDR,
		},
		{
			Item:   &gofeed.Item{Title: "Nye regler for skat og løn på arbejdsmarkedet", Link: "https://dr.dk/2", PublishedParsed: &now},
			Source: srcDR,
		},
		{
			Item:   &gofeed.Item{Title: "Regeringen ændrer regler for SU og uddannelse i Danmark", Link: "https://dr.dk/3", PublishedParsed: &now},
			Source: srcDR,
		},
	}

	kw := loadRealKeywordsForTest(t)
	res := runPrefilterStage(context.Background(), items, Options{
		MaxAge:            24 * time.Hour,
		PerSource:         2,
		ScrapeMaxArticles: 5,
		Keywords:          kw,
		Dedupe:            &stubDedupe{sentURLs: map[string]bool{"https://dr.dk/sent": true}},
	})

	if res.totalUnique != 3 {
		t.Fatalf("totalUnique = %d, want 3 (expired + sent filtered)", res.totalUnique)
	}
	if len(res.candidates) != 2 {
		t.Fatalf("expected PerSource=2 to cap candidates at 2, got %d", len(res.candidates))
	}
}

func TestRunScrapeStageWithFetcher_PreservesOrderAndFallsBackToDescription(t *testing.T) {
	now := time.Now()
	cands := []preScored{
		{
			item: &rss.FeedItem{
				Item:   &gofeed.Item{Title: "First", Link: "https://dr.dk/a", PublishedParsed: &now},
				Source: &rss.FeedSource{Name: "DR"},
			},
			kwScore: 12,
		},
		{
			item: &rss.FeedItem{
				Item:   &gofeed.Item{Title: "Second", Link: "https://dr.dk/b", Description: "RSS fallback body", PublishedParsed: &now},
				Source: &rss.FeedSource{Name: "DR"},
			},
			kwScore: 8,
		},
	}

	fetcher := func(_ context.Context, url string) (*scraper.ArticleContent, error) {
		if url == "https://dr.dk/a" {
			return &scraper.ArticleContent{
				Content:  "Full scraped body",
				ImageURL: "https://dr.dk/img.jpg",
			}, nil
		}
		return nil, errors.New("network timeout")
	}

	scraped := runScrapeStageWithFetcher(context.Background(), cands, 2, fetcher)
	if len(scraped) != 2 {
		t.Fatalf("expected 2 scraped items, got %d", len(scraped))
	}
	if scraped[0].content != "Full scraped body" || scraped[0].scrapeImageURL != "https://dr.dk/img.jpg" {
		t.Errorf("unexpected first scraped item: %+v", scraped[0])
	}
	if scraped[1].content != "RSS fallback body" || scraped[1].pre.kwScore != 8 {
		t.Errorf("expected RSS description fallback and preserved preScore on second item, got %+v", scraped[1])
	}
}

func TestRunTranslateStage_SkipsPaywallAndSameRunDuplicates(t *testing.T) {
	now := time.Now()
	src := &rss.FeedSource{Name: "DR Nyheder", Lang: "da"}

	fullBody := strings.Repeat("Fuld tekst om ny lov om erhvervsskole og praktikpladser i hele Danmark for unge og familier. ", 4)
	scraped := []scrapedCandidate{
		{
			index: 0,
			item: &rss.FeedItem{
				Item:   &gofeed.Item{Title: "Paywalled story", Link: "https://berlingske.dk/paywall", PublishedParsed: &now},
				Source: src,
			},
			content:       fullBody,
			isPaywalled:   true,
			paywallReason: "subscriber only",
		},
		{
			index: 1,
			item: &rss.FeedItem{
				Item:   &gofeed.Item{Title: "Ny lov om erhvervsskole i hele Danmark", Link: "https://dr.dk/1", PublishedParsed: &now},
				Source: src,
			},
			content: fullBody,
		},
		{
			index: 2,
			item: &rss.FeedItem{
				Item:   &gofeed.Item{Title: "Ny lov om erhvervsskole i hele Danmark", Link: "https://tv2.dk/1", PublishedParsed: &now},
				Source: src,
			},
			content: fullBody,
		},
	}

	// opts.AI == nil triggers dry-run synthesis without network AI calls while still exercising all guards.
	translated, err := runTranslateStage(context.Background(), scraped, 5, Options{})
	if err != nil {
		t.Fatalf("runTranslateStage() error = %v", err)
	}
	if len(translated) != 1 {
		t.Fatalf("expected 1 translated candidate after paywall and same-run dedup skips, got %d", len(translated))
	}
	if translated[0].item.Link != "https://dr.dk/1" {
		t.Errorf("expected https://dr.dk/1, got %q", translated[0].item.Link)
	}
}

func TestRunRankStage_EnrichesFullTextAndSortsByImpact(t *testing.T) {
	kw := loadRealKeywordsForTest(t)

	cands := []translatedCandidate{
		{
			news: News{Title: "Fodboldkamp", Score: 50, AudienceScore: 5, Mood: "neutral"},
			pre:  preScored{kwScore: 10, kwCategoryWeights: map[string]int{"sport": 10}},
			item: &rss.FeedItem{
				Item:   &gofeed.Item{Title: "Fodboldkamp", Link: "https://dr.dk/sporten/kamp"},
				Source: &rss.FeedSource{Name: "DR Sporten"},
			},
			content: "Fodbold resultat",
		},
		{
			news: News{Title: "Regeringen vedtager lovforslag", Score: 40, AudienceScore: 9, Mood: "neutral"},
			pre:  preScored{kwScore: 5},
			item: &rss.FeedItem{
				Item:   &gofeed.Item{Title: "Regeringen vedtager lovforslag", Link: "https://dr.dk/nyheder/indland/lov"},
				Source: &rss.FeedSource{Name: "DR Nyheder"},
			},
			content: "Regeringen og Folketinget fremlægger nyt lovforslag om skat og arbejdsmarked i Danmark.",
		},
	}

	ranked := runRankStage(cands, Options{Keywords: kw})
	if len(ranked) != 2 {
		t.Fatalf("expected 2 ranked items, got %d", len(ranked))
	}
	if ranked[0].Title != "Regeringen vedtager lovforslag" {
		t.Fatalf("expected public-impact politics story to rank first, got %q", ranked[0].Title)
	}
	if !ranked[0].HasDenmarkContext {
		t.Errorf("expected HasDenmarkContext=true on domestic Danish story")
	}
	if ranked[0].KeywordScore <= 5 {
		t.Errorf("expected full-text keyword re-score > pre-score (5), got %d", ranked[0].KeywordScore)
	}
}
