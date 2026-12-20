package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/deusflow/News/internal/ai/embedding"
	"github.com/deusflow/News/internal/config"
	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/metrics"
	"github.com/deusflow/News/internal/news"
	"github.com/deusflow/News/internal/publisher"
	"github.com/deusflow/News/internal/storage"
	"github.com/deusflow/News/internal/telegram"
)

// getPublishLimit returns the maximum number of news items to publish per run.
// Defaults to 1 (single post per run). Can be overridden via PUBLISH_LIMIT or MAX_NEWS_LIMIT env vars.
func getPublishLimit() int {
	if val := os.Getenv("PUBLISH_LIMIT"); val != "" {
		if limit, err := strconv.Atoi(val); err == nil && limit > 0 {
			return limit
		}
	}
	if val := os.Getenv("MAX_NEWS_LIMIT"); val != "" {
		if limit, err := strconv.Atoi(val); err == nil && limit > 0 {
			return limit
		}
	}
	return 1
}

const scheduleAntiBurstWindow = 45 * time.Minute

// ShouldSkipDelayedScheduleRun prevents a delayed GitHub Actions `schedule` cron
// from double-posting right after an on-time Cloudflare Worker (`repository_dispatch`) run.
func ShouldSkipDelayedScheduleRun(triggerEvent string, recentStories []storage.SentStoryRecord, now time.Time) (bool, time.Duration) {
	if !strings.EqualFold(strings.TrimSpace(triggerEvent), "schedule") {
		return false, 0
	}
	for _, st := range recentStories {
		if st.SentAt.IsZero() {
			continue
		}
		elapsed := now.Sub(st.SentAt)
		if elapsed >= 0 && elapsed < scheduleAntiBurstWindow {
			return true, elapsed
		}
	}
	return false, 0
}

// validCandidate represents a candidate vetted for publication
type validCandidate struct {
	news news.News
	hash string
	rank int // 1-based original rank in candidates list
}

// sendBestNews publishes up to publishPerRunLimit news items — the highest-scored non-duplicates.
// newsList MUST already be sorted by score descending (done by FilterAndTranslateWithOptions).
func sendBestNews(ctx context.Context, newsList []news.News, cfg *config.Config, cacheAdapter CacheAdapter, m *metrics.Metrics, supabase *storage.SupabaseClient, embedder embedding.Embedder) {
	candidates := newsList
	if cfg.Feature.EnablePublicImpactGate {
		impactCandidates := make([]news.News, 0, len(newsList))
		for _, n := range newsList {
			if news.PassesAudienceRelevanceGate(n) {
				impactCandidates = append(impactCandidates, n)
			}
		}
		if len(impactCandidates) > 0 {
			logger.Info("Public impact gate enabled: using only relevance-checked candidates",
				"before", len(newsList),
				"after", len(impactCandidates))
			candidates = impactCandidates
		} else {
			logger.Info("Public impact gate enabled: NO candidates passed the audience relevance gate, returning to avoid publishing noise",
				"candidates", len(newsList))
			return
		}
	}

	publishLimit := getPublishLimit()

	// In-memory session deduplication guard for this run
	sessionHashes := make(map[string]bool)
	sessionUrls := make(map[string]bool)

	// Embedding budget: per-run cap on Gemini embedding calls (sentinel -1 = unlimited)
	embeddingBudget := -1
	if cfg.SemanticDedup.MaxEmbeddingRequests > 0 {
		embeddingBudget = cfg.SemanticDedup.MaxEmbeddingRequests
	}

	var valid []validCandidate

	recentStories, err := cacheAdapter.GetRecentStories(24 * time.Hour)
	if err != nil {
		logger.Warn("Failed to fetch recent stories for fatigue and developing checks", "error", err)
	}

	if skip, elapsed := ShouldSkipDelayedScheduleRun(os.Getenv("TRIGGER_EVENT"), recentStories, time.Now()); skip {
		logger.Info("Skipping delayed schedule publication: recent post already published within anti-burst window",
			"last_post_age", elapsed.Round(time.Minute),
			"window", scheduleAntiBurstWindow)
		return
	}

	// 1. Category Anti-Fatigue check:
	// If the last published post was politics, war, or crime, penalize candidates in that same category
	// by -15 points so the channel naturally rotates topics (family, schools, society, work, lifestyle).
	var lastCategory news.Category
	if len(recentStories) > 0 {
		lastCategory = news.ValidateCategory(recentStories[0].Category)
		logger.Info("Last published story detected",
			"title", recentStories[0].Title,
			"category", lastCategory,
			"sent_at", recentStories[0].SentAt)
	}

	for i, n := range candidates {
		if len(valid) >= publishLimit+4 {
			break // Collect publishLimit (#1) + delayed slot (#2) + remaining positive/school/hit gems for admin DM
		}

		// Apply category anti-fatigue penalty if repeating politics/war/crime
		if ApplyCategoryAntiFatigue(&n, lastCategory) {
			logger.Info("Applied category anti-fatigue penalty (-15)",
				"candidate_title", n.Title,
				"category", n.Category,
				"adjusted_score", n.Score)
		}

		// Apply mood/topic balance boost so positive Danish stories & school/kindergarten/erhvervsskole
		// updates can compete fairly against gloomy crime/politics headlines.
		if ApplyPositiveAndSchoolBoost(&n, lastCategory) {
			logger.Info("Applied positive/school balance boost (+15 impact, +25 score)",
				"candidate_title", n.Title,
				"category", n.Category,
				"mood", n.Mood,
				"adjusted_impact", n.ImpactScore,
				"adjusted_score", n.Score)
		}

		hash := cacheAdapter.GenerateNewsHash(n.Title, n.Link)
		if sessionHashes[hash] || (n.Link != "" && sessionUrls[n.Link]) {
			logger.Info("⏭️ Skipping session in-memory duplicate", "title", n.Title, "link", n.Link)
			continue
		}

		// In-session cluster deduplication guard: never select two articles of the same story cluster in the same run
		isSameSessionCluster := false
		for _, v := range valid {
			if n.StoryClusterKey != "" && v.news.StoryClusterKey != "" {
				sim := embedding.ClusterKeySimilarity(n.StoryClusterKey, v.news.StoryClusterKey)
				if sim >= cfg.SemanticDedup.ClusterKeyThreshold {
					isSameSessionCluster = true
					break
				}
			}
		}
		if isSameSessionCluster {
			logger.Info("⏭️ Skipping candidate with same story cluster as already selected candidate in this run",
				"title", n.Title, "cluster_key", n.StoryClusterKey)
			continue
		}
		logger.Info("evaluating publish candidate",
			"rank", i+1,
			"title", n.Title,
			"score", n.Score,
			"impact_score", n.ImpactScore,
			"keyword_score", n.KeywordScore,
			"category", n.Category,
			"source", n.SourceName,
			"hash", hash,
			"link", n.Link,
			"content_len", len([]rune(strings.TrimSpace(n.Content))),
			"core_impact_score", n.CoreImpactScore,
			"soft_score", n.SoftScore,
			"editorial_adjustment", n.EditorialAdjustment,
			"passes_public_impact_gate", news.PassesPublicImpactGate(n),
			"passes_audience_gate", news.PassesAudienceRelevanceGate(n))

		// ═══ Duplicate-policy gates ═══
		// Policy: fail-CLOSED for cheap exact identifiers (hash, source_url) — on DB
		// error these gates assume "already sent" to prevent duplicate spam in Telegram.
		// fail-OPEN for fuzzy heuristics (title/content/semantic) — on DB error they
		// assume "not duplicate" so one DB glitch cannot silence the whole feed.
		if cacheAdapter.IsAlreadySent(hash) {
			logger.Info("⏭️ Skipping already-sent hash", "title", n.Title, "hash", hash)
			continue
		}
		if cacheAdapter.IsSourceURLSent(n.Link) {
			logger.Info("⏭️ Skipping already-sent source_url (Neon dedup)", "title", n.Title, "source_url", n.Link)
			m.IncrementDuplicatesFiltered()
			continue
		}
		if isDuplicate, existingTitle := cacheAdapter.IsTitleNearDuplicate(n.Title); isDuplicate {
			logger.Info("⏭️ Skipping near-duplicate title (same story, different source)",
				"new_title", n.Title,
				"existing_title", existingTitle)
			m.IncrementDuplicatesFiltered()
			continue
		}
		if isDuplicate, existingTitle := cacheAdapter.IsContentDuplicate(n.Content); isDuplicate {
			logger.Info("⏭️ Skipping duplicate news (same content found)",
				"new_title", n.Title,
				"existing_title", existingTitle,
				"content_len", len([]rune(strings.TrimSpace(n.Content))))
			m.IncrementDuplicatesFiltered()
			continue
		}

		// Two-Tier Semantic Deduplication (Tier 1: story_cluster_key, Tier 2: text-embedding-004)
		if cfg.SemanticDedup.Enable {
			lookback := time.Duration(cfg.SemanticDedup.LookbackDays) * 24 * time.Hour
			if lookback <= 0 {
				lookback = 7 * 24 * time.Hour
			}

			// Generate embedding for candidate if embedder is available, budget allows, and vector not yet computed
			if embedder != nil && len(n.Embedding) == 0 && embeddingBudget != 0 {
				textToEmbed := n.TitleUkrainian
				if n.TLDR != "" {
					textToEmbed += ". " + n.TLDR
				}
				emb, err := embedder.Embed(ctx, textToEmbed)
				if err != nil {
					logger.Warn("Failed to generate embedding for candidate (falling back to Tier 1 cluster key)",
						"title", n.TitleUkrainian,
						"error", err)
				} else {
					n.Embedding = emb
					if embeddingBudget > 0 {
						embeddingBudget--
						if embeddingBudget == 0 {
							logger.Warn("Embedding request budget exhausted for this run, further dedup falls back to Tier 1 cluster key",
								"budget", cfg.SemanticDedup.MaxEmbeddingRequests)
						}
					}
				}
			} else if embedder != nil && len(n.Embedding) == 0 {
				logger.Info("Embedding budget exhausted, skipping embedding (Tier 1 cluster key only)",
					"title", n.TitleUkrainian)
			}

			semRes, err := cacheAdapter.CheckSemanticDuplicate(
				n.StoryClusterKey,
				n.Embedding,
				n.TitleUkrainian,
				lookback,
				cfg.SemanticDedup.ClusterKeyThreshold,
				cfg.SemanticDedup.Threshold,
				cfg.SemanticDedup.ShadowMode,
			)
			if err == nil {
				if semRes.ShadowMode && semRes.WouldReject && !semRes.IsDuplicate {
					logger.Info("🔍 [SHADOW DEDUP] High semantic similarity detected (would reject if shadow mode was false)",
						"new_title", n.TitleUkrainian,
						"cluster_key", n.StoryClusterKey,
						"matched_title", semRes.MatchedTitle,
						"cosine_similarity", semRes.CosineSimilarity,
						"cluster_similarity", semRes.ClusterSimilarity,
						"trigger", semRes.Trigger,
						"threshold", cfg.SemanticDedup.Threshold)
				}

				if semRes.IsDuplicate {
					approved, replyToID, dropReason := EvaluateDevelopingStory(n, recentStories, cfg.SemanticDedup.ClusterKeyThreshold, cfg.SemanticDedup.Threshold, cfg.SemanticDedup.ShadowMode)
					if approved {
						n.ReplyToMessageID = replyToID
						logger.Info("🔄 Developing story update approved (+concrete decision)",
							"title", n.TitleUkrainian,
							"cluster_key", n.StoryClusterKey,
							"reply_to_msg_id", n.ReplyToMessageID,
							"anchor", n.ConcreteAnchor)
						// Proceed to add as valid candidate!
					} else {
						logger.Info("⏭️ Skipping story",
							"reason", dropReason,
							"new_title", n.TitleUkrainian,
							"cluster_key", n.StoryClusterKey,
							"matched_title", semRes.MatchedTitle,
							"trigger", semRes.Trigger,
							"cluster_similarity", semRes.ClusterSimilarity,
							"cosine_similarity", semRes.CosineSimilarity)
						m.IncrementDuplicatesFiltered()
						continue
					}
				}
			}
		}

		sessionHashes[hash] = true
		if n.Link != "" {
			sessionUrls[n.Link] = true
		}
		valid = append(valid, validCandidate{news: n, hash: hash, rank: i + 1})
	}

	if len(valid) == 0 {
		logger.Info("No publishable news found in this run")
		return
	}

	// Re-sort valid candidates using full editorial publish priority after anti-fatigue adjustments
	sort.SliceStable(valid, func(i, j int) bool {
		return news.ComparePublishPriority(valid[i].news, valid[j].news)
	})

	// Night quiet hours guard: skip publication to public Telegram channel between 23:00 and 07:00 Copenhagen time.
	if IsCopenhagenQuietHours(time.Now()) {
		logger.Info("🌙 Copenhagen quiet hours (23:00 - 07:00) active: skipping publication to avoid disturbing subscribers at night")
		return
	}

	// Safety: if only one low-score candidate, skip to avoid noise
	if len(valid) == 1 && valid[0].news.Score < 70 {
		logger.Info("Only one low-score candidate, skipping run to avoid publishing noise",
			"score", valid[0].news.Score, "title", valid[0].news.Title)
		return
	}

	// Determine how many to actually publish
	toPublish := min(publishLimit, len(valid))

	// Log winner vs runner-up diff
	diffLog := []interface{}{
		"winner_title", valid[0].news.Title,
		"winner_score", valid[0].news.Score,
		"winner_category", valid[0].news.Category,
		"winner_kw_score", valid[0].news.KeywordScore,
		"winner_original_rank", valid[0].rank,
		"total_to_publish", toPublish,
	}
	nextIdx := toPublish // first item NOT being published
	if nextIdx < len(valid) {
		diffLog = append(diffLog,
			"next_title", valid[nextIdx].news.Title,
			"next_score", valid[nextIdx].news.Score,
			"next_category", valid[nextIdx].news.Category,
			"score_diff", valid[0].news.Score-valid[nextIdx].news.Score)
	} else {
		diffLog = append(diffLog, "next_title", "none")
	}
	logger.Info("Winner reason & evaluation result", diffLog...)

	// Initialize publisher
	tgPublisher := publisher.NewTelegramPublisher(cfg, cacheAdapter, m)

	// Publish each item (or preview without sending in dry-run mode)
	for idx := 0; idx < toPublish; idx++ {
		vc := valid[idx]

		if vc.rank > 1 && idx == 0 {
			logger.Warn("Quality drop detected: first publication went to rank > 1 due to dedup of top candidates",
				"published_rank", vc.rank,
				"skipped_count", vc.rank-1,
				"published_title", vc.news.Title)
		}

		if cfg.Feature.DryRun {
			previewItem := vc.news
			if previewItem.ImageURL == "" {
				previewItem.ImageURL = news.GetCategoryImage(news.ValidateCategory(previewItem.Category))
			}
			videoURL := news.ExtractVideoURL(previewItem)
			usePhoto := videoURL == "" && news.ShouldUsePhoto(previewItem, cfg.Posting.PhotoTextLimit)
			mode := "preview_url"
			outText := news.FormatNewsWithImage(previewItem)
			if usePhoto {
				mode = "photo_caption"
				outText = news.FormatCaptionForPhoto(previewItem, cfg.Posting.PhotoTextLimit)
			} else if videoURL != "" {
				mode = "video"
			}
			buttons := publisher.BuildNewsButtons(cfg, previewItem, videoURL)
			logger.Info("🧪 [DRY-RUN] Winner selected (publication skipped)",
				"publish_index", idx+1,
				"of", toPublish,
				"title", previewItem.Title,
				"source", previewItem.SourceName,
				"score", previewItem.Score,
				"category", previewItem.Category,
				"rank", vc.rank,
				"render_mode", mode,
				"image_url", previewItem.ImageURL,
				"text_runes", utf8.RuneCountInString(outText))
			fmt.Printf("\n=== DRY-RUN POST PREVIEW #%d ===\nTitle: %s (%s)\nLink: %s\nImageURL: %s\nMode: %s | Runes: %d | Buttons: %d rows\n\n%s\n=== END DRY-RUN POST PREVIEW #%d ===\n\n",
				idx+1, previewItem.Title, previewItem.SourceName, previewItem.Link, previewItem.ImageURL, mode, utf8.RuneCountInString(outText), len(buttons), outText, idx+1)
			continue
		}

		logger.Info("Publishing news",
			"publish_index", idx+1,
			"of", toPublish,
			"title", vc.news.Title,
			"score", vc.news.Score,
			"category", vc.news.Category,
			"rank", vc.rank)

		_, success := tgPublisher.Publish(ctx, vc.news, vc.hash)
		if success {
			if supabase != nil {
				saveToSupabase(ctx, cacheAdapter, supabase, vc.hash, vc.news)
			}
		}

		// Brief pause between sends to avoid Telegram flood limits
		if idx < toPublish-1 {
			time.Sleep(5 * time.Second)
		}
	}

	if cfg.Feature.DryRun {
		return
	}

	// Adaptive High-Impact Queue: If there's a 2nd candidate with ImpactScore >= 85 or AudienceScore >= 9
	// that wasn't published in this run, enqueue it to delayed_posts with a 30m delay.
	enqueuedSecond := false
	if toPublish == 1 && len(valid) >= 2 {
		secondCandidate := valid[1]
		if (secondCandidate.news.ImpactScore >= 85 || secondCandidate.news.AudienceScore >= 9) && news.PassesAudienceRelevanceGate(secondCandidate.news) {
			isSameStory := false
			if valid[0].news.StoryClusterKey != "" && secondCandidate.news.StoryClusterKey != "" {
				sim := embedding.ClusterKeySimilarity(valid[0].news.StoryClusterKey, secondCandidate.news.StoryClusterKey)
				if sim >= 0.5 {
					isSameStory = true
				}
			}
			if !isSameStory {
				newsBytes, err := json.Marshal(secondCandidate.news)
				if err == nil {
					err = cacheAdapter.EnqueueDelayedPost(secondCandidate.hash, secondCandidate.news.Title, secondCandidate.news.Link, string(newsBytes), 30*time.Minute)
					if err == nil {
						enqueuedSecond = true
						logger.Info("🔥 High-Impact secondary news detected! Enqueued for delayed publication (+30m)",
							"title", secondCandidate.news.Title,
							"impact_score", secondCandidate.news.ImpactScore,
							"rank", secondCandidate.rank)
					} else {
						logger.Warn("Failed to enqueue high-impact secondary post", "error", err)
					}
				}
			} else {
				logger.Info("Secondary high-impact candidate is too similar to winning post, skipping delayed queue",
					"winner_key", valid[0].news.StoryClusterKey,
					"candidate_key", secondCandidate.news.StoryClusterKey)
			}
		}

		// Admin DM Review Pick: send at most 1 unpublished positive/fun/school/kindergarten/erhvervsskole
		// story (or 3rd-place high-impact overflow hit) to the admin's Telegram DM so the admin can review
		// and forward it to the channel in 2 taps.
		dmStartIdx := 1
		if enqueuedSecond {
			dmStartIdx = 2
		}
		if len(valid) > dmStartIdx {
			if pick, label, ok := pickAdminDMGem(valid[dmStartIdx:], valid[:dmStartIdx]); ok {
				sendOverflowGemToAdmin(cfg, cacheAdapter, pick, label)
			}
		}
	}
}

func isPositiveOrSchoolPick(candidate news.News) bool {
	if !news.PassesAudienceRelevanceGate(candidate) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(candidate.Mood), "positive") && candidate.AudienceScore >= 5 {
		return true
	}
	cat := news.ValidateCategory(candidate.Category)
	if (cat == news.CategoryEducation || cat == news.CategoryFamily || cat == news.CategoryLifestyle) && candidate.AudienceScore >= 7 {
		return true
	}
	return false
}

func isDistinctFromPrior(candidate news.News, prior []validCandidate) bool {
	for _, p := range prior {
		if candidate.StoryClusterKey != "" && p.news.StoryClusterKey != "" {
			if embedding.ClusterKeySimilarity(candidate.StoryClusterKey, p.news.StoryClusterKey) >= 0.5 {
				return false
			}
		}
	}
	return true
}

func isOverflowGemEligible(candidate news.News, prior []validCandidate) bool {
	if candidate.ImpactScore < 85 && candidate.AudienceScore < 9 {
		return false
	}
	if !news.PassesAudienceRelevanceGate(candidate) {
		return false
	}
	return isDistinctFromPrior(candidate, prior)
}

// pickAdminDMGem selects at most 1 unpublished candidate for manual admin review in Telegram DM.
// Priority 1: positive/warm/fun or school/kindergarten/erhvervsskole story that didn't win #1/#2.
// Priority 2: high-impact overflow hit (ImpactScore >= 85 or AudienceScore >= 9).
func pickAdminDMGem(remaining []validCandidate, prior []validCandidate) (validCandidate, string, bool) {
	for _, c := range remaining {
		if isPositiveOrSchoolPick(c.news) && isDistinctFromPrior(c.news, prior) {
			return c, "☀️ Позитив / Школа на твій вибір", true
		}
	}
	for _, c := range remaining {
		if isOverflowGemEligible(c.news, prior) {
			return c, "💎 Бонус-хіт №3", true
		}
	}
	return validCandidate{}, "", false
}

func sendOverflowGemToAdmin(cfg *config.Config, cacheAdapter CacheAdapter, candidate validCandidate, label string) {
	adminID := strings.TrimSpace(cfg.Telegram.AdminChatID)
	if adminID == "" || adminID == strings.TrimSpace(cfg.Telegram.ChatID) || cfg.Telegram.Token == "" {
		return
	}

	adminCfg := *cfg
	adminCfg.Telegram.ChatID = adminID

	// Save full translated draft in Neon so tapping "✅ Опублікувати в канал" publishes via -mode=approve without re-running AI.
	savedDraft := false
	if newsBytes, err := json.Marshal(candidate.news); err == nil {
		if saveErr := cacheAdapter.SaveAdminPendingPost(candidate.hash, candidate.news.Title, candidate.news.Link, string(newsBytes)); saveErr != nil {
			logger.Warn("Failed to save admin pending draft", "hash", candidate.hash, "error", saveErr)
		} else {
			savedDraft = true
		}
	}

	note := fmt.Sprintf("%s (оцінка %d/12, mood: %s) — не вмістився у випуск.\nНатисни кнопку під постом, щоб опублікувати в канал або пропустити:",
		label, candidate.news.AudienceScore, candidate.news.Mood)
	_ = telegram.SendAdminAlert(cfg.Telegram.Token, adminID, note)

	var buttons [][]telegram.InlineButton
	if cfg.Feature.EnableInlineButtons && candidate.news.Link != "" {
		buttons = append(buttons, []telegram.InlineButton{
			{Text: "🔗 Читати оригінал / Læs mere", URL: candidate.news.Link},
		})
	}
	if savedDraft && candidate.hash != "" {
		buttons = append(buttons, []telegram.InlineButton{
			{Text: "✅ Опублікувати в канал", CallbackData: "approve:" + candidate.hash},
			{Text: "❌ Пропустити", CallbackData: "skip:" + candidate.hash},
		})
	}

	_, outText, err := publisher.SendFormattedNews(&adminCfg, candidate.news, buttons)
	if err != nil {
		logger.Warn("Failed to send overflow gem to admin DM", "title", candidate.news.Title, "error", err)
		return
	}

	// Mark as handled in sent_news so the bot will never auto-post/duplicate a story handed over to admin decision
	_ = cacheAdapter.MarkAsSentWithContent(candidate.hash, candidate.news.Title, candidate.news.Link, outText, candidate.news.Category, "ADMIN_DM")
	logger.Info("💎 Sent unpublished gem to admin DM for manual decision",
		"label", label,
		"title", candidate.news.Title,
		"mood", candidate.news.Mood,
		"audience_score", candidate.news.AudienceScore,
		"impact_score", candidate.news.ImpactScore,
		"approve_buttons", savedDraft)
}

// ApplyPositiveAndSchoolBoost gives a fair lift to genuinely positive Danish stories and
// school/kindergarten/erhvervsskole updates whenever the previous published post wasn't already
// in a light/education/family category.
func ApplyPositiveAndSchoolBoost(candidate *news.News, lastCategory news.Category) bool {
	if lastCategory == news.CategoryEducation || lastCategory == news.CategoryFamily || lastCategory == news.CategoryLifestyle {
		return false
	}
	cat := news.ValidateCategory(candidate.Category)
	isPositive := strings.EqualFold(strings.TrimSpace(candidate.Mood), "positive") && candidate.AudienceScore >= 6
	isSchoolOrFamily := (cat == news.CategoryEducation || cat == news.CategoryFamily) && candidate.AudienceScore >= 8
	if isPositive || isSchoolOrFamily {
		candidate.ImpactScore += 15
		candidate.Score += 25
		return true
	}
	return false
}

// processReadyDelayedPosts checks the delayed posts queue and sends any ready posts to Telegram.
// Returns the number of delayed posts successfully published.
func processReadyDelayedPosts(ctx context.Context, cfg *config.Config, cacheAdapter CacheAdapter, m *metrics.Metrics, supabase *storage.SupabaseClient) int {
	ready, err := cacheAdapter.GetReadyDelayedPosts(ctx)
	if err != nil {
		logger.Warn("Failed to check delayed posts queue", "error", err)
		return 0
	}
	if len(ready) == 0 {
		return 0
	}

	logger.Info("Found ready delayed posts to publish", "count", len(ready))
	tgPublisher := publisher.NewTelegramPublisher(cfg, cacheAdapter, m)
	publishedCount := 0

	for _, dp := range ready {
		if !dp.CreatedAt.IsZero() && time.Since(dp.CreatedAt) > storage.DelayedPostMaxAge {
			logger.Info("Delayed post expired (>12h old), skipping stale publication", "title", dp.Title, "created_at", dp.CreatedAt)
			_ = cacheAdapter.MarkDelayedPostFailed(dp.ID, "expired (>12h old)")
			continue
		}

		var n news.News
		if err := json.Unmarshal([]byte(dp.NewsJSON), &n); err != nil {
			logger.Error("Failed to unmarshal delayed post news JSON", "id", dp.ID, "error", err)
			_ = cacheAdapter.MarkDelayedPostFailed(dp.ID, err.Error())
			continue
		}

		if cacheAdapter.IsAlreadySent(dp.Hash) || (dp.Link != "" && cacheAdapter.IsSourceURLSent(dp.Link)) {
			logger.Info("Delayed post was already sent, marking sent", "title", dp.Title, "hash", dp.Hash)
			_ = cacheAdapter.MarkDelayedPostSent(dp.ID)
			continue
		}

		logger.Info("Publishing delayed high-impact post", "title", dp.Title, "hash", dp.Hash)
		_, success := tgPublisher.Publish(ctx, n, dp.Hash)
		if success {
			publishedCount++
			_ = cacheAdapter.MarkDelayedPostSent(dp.ID)
			if supabase != nil {
				saveToSupabase(ctx, cacheAdapter, supabase, dp.Hash, n)
			}
			logger.Info("Delayed high-impact post published successfully", "title", dp.Title)
		} else {
			logger.Warn("Failed to publish delayed post", "title", dp.Title)
			_ = cacheAdapter.MarkDelayedPostFailed(dp.ID, "telegram publish failed")
		}
	}
	return publishedCount
}

// ApplyCategoryAntiFatigue penalizes candidate score by 15 if the last published story was in the same
// heavy category (politics, war, crime). Returns true if penalty was applied.
func ApplyCategoryAntiFatigue(candidate *news.News, lastCategory news.Category) bool {
	candidateCat := news.ValidateCategory(candidate.Category)
	if (lastCategory == news.CategoryPolitics || lastCategory == news.CategoryWar || lastCategory == news.CategoryCrime) && candidateCat == lastCategory {
		candidate.Score -= 15
		return true
	}
	return false
}

// EvaluateDevelopingStory assesses whether a candidate story that matches an existing cluster qualifies as
// an update to an earlier story today.
// Rules:
// 1. Max 2 posts per story cluster per day.
// 2. Second post MUST contain concrete new outcomes/decisions (anchor != empty/insufficient_substance) and AudienceScore >= 6.
// 3. Second post links to the morning post via ReplyToMessageID.
func EvaluateDevelopingStory(candidate news.News, recentStories []storage.SentStoryRecord, clusterThreshold, cosineThreshold float64, shadowMode bool) (approved bool, replyToMsgID int, reason string) {
	clusterCount := 0
	var firstStory *storage.SentStoryRecord
	for _, rec := range recentStories {
		simKey := 0.0
		if candidate.StoryClusterKey != "" && rec.StoryClusterKey != "" {
			simKey = embedding.ClusterKeySimilarity(candidate.StoryClusterKey, rec.StoryClusterKey)
		}
		simCos := 0.0
		if len(candidate.Embedding) > 0 && len(rec.Embedding) > 0 {
			simCos = embedding.CosineSimilarity(candidate.Embedding, rec.Embedding)
		}
		if simKey >= clusterThreshold || (simCos >= cosineThreshold && !shadowMode) {
			clusterCount++
			if firstStory == nil {
				recCopy := rec
				firstStory = &recCopy
			}
		}
	}

	hasSubstance := strings.TrimSpace(candidate.ConcreteAnchor) != "" &&
		!strings.EqualFold(strings.TrimSpace(candidate.ConcreteAnchor), "insufficient_substance")

	if clusterCount == 1 && hasSubstance && candidate.AudienceScore >= 6 {
		if firstStory != nil && firstStory.TelegramMessageID > 0 {
			replyToMsgID = firstStory.TelegramMessageID
		}
		return true, replyToMsgID, ""
	}

	reason = "semantic duplicate"
	if clusterCount >= 2 {
		reason = "daily cluster limit reached (>= 2 posts today)"
	} else if !hasSubstance {
		reason = "developing story update lacks concrete results/anchor"
	} else if candidate.AudienceScore < 6 {
		reason = "developing story update audience score too low (< 6)"
	}
	return false, 0, reason
}
