package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/deusflow/News/internal/ai/embedding"
	"github.com/deusflow/News/internal/logger"
)

// SentStoryRecord represents a published story with semantic metadata for deduplication.
type SentStoryRecord struct {
	Hash              string
	Title             string
	TitleUkrainian    string
	StoryClusterKey   string
	Embedding         []float32
	SentAt            time.Time
	Category          string
	TelegramMessageID int
}

// SemanticCheckResult contains details of two-tier deduplication check.
type SemanticCheckResult struct {
	IsDuplicate       bool    `json:"is_duplicate"`
	WouldReject       bool    `json:"would_reject"`
	Trigger           string  `json:"trigger"` // "tier1_cluster_key", "tier2_embedding", "tier1_and_tier2", "none"
	MatchedTitle      string  `json:"matched_title"`
	ClusterSimilarity float64 `json:"cluster_similarity"`
	CosineSimilarity  float64 `json:"cosine_similarity"`
	ShadowMode        bool    `json:"shadow_mode"`
}

// computeNewsHash generates the canonical 16-char SHA-256 prefix from normalized title + link domain.
func computeNewsHash(title, link string) string {
	normalizedTitle := strings.ToLower(strings.TrimSpace(title))
	normalizedTitle = strings.Join(strings.Fields(normalizedTitle), " ")
	domain := extractDomain(link)

	h := sha256.New()
	h.Write([]byte(normalizedTitle + "|" + domain))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// GenerateNewsHash creates a stable hash for news item (identical across PostgresCache and FileCache).
func (pc *PostgresCache) GenerateNewsHash(title, link string) string {
	return computeNewsHash(title, link)
}

// IsAlreadySent checks if news was already sent (or currently actively reserved by another runner).
func (pc *PostgresCache) IsAlreadySent(hash string) bool {
	cutoffTime := time.Now().Add(-time.Duration(pc.ttlHours) * time.Hour)

	var count int
	query := `
		SELECT COUNT(*) FROM sent_news 
		WHERE hash = $1 
		  AND (
		    (sent_at > $2 AND (content_hash IS NOT NULL OR reserved_at IS NULL))
		    OR
		    (content_hash IS NULL AND reserved_at IS NOT NULL AND reserved_at > (NOW() AT TIME ZONE 'UTC') - INTERVAL '15 minutes')
		  );
	`
	err := pc.db.QueryRow(query, hash, cutoffTime).Scan(&count)
	if err != nil {
		logger.Error("DB error checking duplicate by hash, assuming already sent to prevent duplicate spam", "hash", hash, "error", err)
		return true
	}

	return count > 0
}

// IsSourceURLSent checks whether a news item with this source_url was already sent.
func (pc *PostgresCache) IsSourceURLSent(sourceURL string) bool {
	if sourceURL == "" {
		return false
	}
	cutoffTime := time.Now().Add(-time.Duration(pc.ttlHours) * time.Hour)
	var count int
	err := pc.db.QueryRow(
		`SELECT COUNT(*) FROM sent_news WHERE source_url = $1 AND sent_at > $2`,
		sourceURL, cutoffTime,
	).Scan(&count)
	if err != nil {
		logger.Error("DB error checking duplicate by source_url, assuming already sent to prevent duplicate spam", "source_url", sourceURL, "error", err)
		return true
	}
	return count > 0
}

// IsContentDuplicate checks if content with similar hash already exists within the TTL window.
func (pc *PostgresCache) IsContentDuplicate(content string) (bool, string) {
	if len(content) < 100 {
		return false, ""
	}

	contentHash := generateContentHash(content)
	legacyHash := generateLegacyContentHash(content)
	cutoffTime := time.Now().Add(-time.Duration(pc.ttlHours) * time.Hour)

	var existingTitle string
	query := `SELECT title FROM sent_news WHERE content_hash IN ($1, $2) AND sent_at > $3 LIMIT 1`
	err := pc.db.QueryRow(query, contentHash, legacyHash, cutoffTime).Scan(&existingTitle)

	switch {
	case err == nil:
		logger.Info("Found duplicate content hash", "existing_title", existingTitle)
		return true, existingTitle
	case errors.Is(err, sql.ErrNoRows):
		return false, ""
	default:
		logger.Warn("DB error checking content duplicate, assuming NOT duplicate (fail-open)", "error", err)
		return false, ""
	}
}

// IsTitleNearDuplicate checks if a title is semantically similar to a recently sent title
// using the first 5 significant words overlap.
func (pc *PostgresCache) IsTitleNearDuplicate(title string) (bool, string) {
	norm := normalizeTitleForDedup(title)
	if norm == "" {
		return false, ""
	}
	cutoffTime := time.Now().Add(-time.Duration(pc.ttlHours) * time.Hour)

	var existingTitle string
	err := pc.db.QueryRow(
		`SELECT title FROM sent_news WHERE title_norm = $1 AND sent_at > $2 LIMIT 1`,
		norm, cutoffTime,
	).Scan(&existingTitle)
	switch {
	case err == nil:
		return true, existingTitle
	case errors.Is(err, sql.ErrNoRows):
		return false, ""
	default:
		logger.Warn("DB error checking near-duplicate title, assuming NOT duplicate (fail-open)", "title", title, "error", err)
		return false, ""
	}
}

// MarkAsSent marks news as sent with conflict handling to prevent race conditions.
func (pc *PostgresCache) MarkAsSent(hash, title, link, category, source string) error {
	query := `
		INSERT INTO sent_news (hash, title, link, source_url, category, source, sent_at, reserved_at)
		VALUES ($1, $2, $3, $3, $4, $5, NOW(), NULL)
		ON CONFLICT (hash) DO UPDATE SET
			sent_at = NOW(),
			category = EXCLUDED.category,
			source = EXCLUDED.source,
			reserved_at = NULL
	`
	if _, err := pc.db.Exec(query, hash, title, link, category, source); err != nil {
		return fmt.Errorf("failed to mark as sent: %v", err)
	}
	return nil
}

// MarkAsSentWithContent marks news as sent and stores content hash + source_url for dedup.
func (pc *PostgresCache) MarkAsSentWithContent(hash, title, link, content, category, source string) error {
	return pc.MarkAsSentWithSemanticData(hash, title, link, content, category, source, "", "", nil)
}

// MarkAsSentWithSemanticData marks news as sent with semantic metadata (Ukrainian title, cluster key, embedding).
func (pc *PostgresCache) MarkAsSentWithSemanticData(hash, title, link, content, category, source, titleUA, clusterKey string, emb []float32) error {
	contentHash := ""
	if strings.TrimSpace(content) != "" {
		contentHash = generateContentHash(content)
	} else {
		contentHash = "finalized_" + hash
	}
	titleNorm := normalizeTitleForDedup(title)

	var embeddingJSON interface{} = nil
	if len(emb) > 0 {
		if b, err := json.Marshal(emb); err == nil {
			embeddingJSON = string(b)
		}
	}

	query := `
		INSERT INTO sent_news (hash, title, link, source_url, content_hash, title_norm, category, source, sent_at, supabase_synced, title_ukrainian, story_cluster_key, embedding, reserved_at)
		VALUES ($1, $2, $3, $3, $4, $5, $6, $7, NOW(), FALSE, $8, $9, $10, NULL)
		ON CONFLICT (hash) DO UPDATE SET
			sent_at = NOW(),
			content_hash = EXCLUDED.content_hash,
			category = EXCLUDED.category,
			source = EXCLUDED.source,
			source_url = EXCLUDED.source_url,
			title_norm = EXCLUDED.title_norm,
			title_ukrainian = COALESCE(EXCLUDED.title_ukrainian, sent_news.title_ukrainian),
			story_cluster_key = COALESCE(EXCLUDED.story_cluster_key, sent_news.story_cluster_key),
			embedding = COALESCE(EXCLUDED.embedding, sent_news.embedding),
			reserved_at = NULL
	`
	if _, err := pc.db.Exec(query, hash, title, link, contentHash, titleNorm, category, source, titleUA, clusterKey, embeddingJSON); err != nil {
		return fmt.Errorf("failed to mark as sent with semantic data: %v", err)
	}
	return nil
}

// SaveTelegramMessageID updates the telegram_message_id column for a sent news item.
func (pc *PostgresCache) SaveTelegramMessageID(hash string, msgID int) error {
	if hash == "" || msgID <= 0 {
		return nil
	}
	if _, err := pc.db.Exec(`UPDATE sent_news SET telegram_message_id = $1 WHERE hash = $2`, msgID, hash); err != nil {
		return fmt.Errorf("failed to save telegram_message_id: %w", err)
	}
	return nil
}

// GetRecentStories returns sent news items from the last lookback duration for semantic duplicate checking.
func (pc *PostgresCache) GetRecentStories(lookback time.Duration) ([]SentStoryRecord, error) {
	if lookback <= 0 {
		lookback = 7 * 24 * time.Hour
	}
	cutoffTime := time.Now().Add(-lookback)

	query := `
		SELECT hash, title, COALESCE(title_ukrainian, ''), COALESCE(story_cluster_key, ''), embedding, sent_at, COALESCE(category, ''), COALESCE(telegram_message_id, 0)
		FROM sent_news
		WHERE sent_at > $1
		ORDER BY sent_at DESC
	`
	rows, err := pc.db.Query(query, cutoffTime)
	if err != nil {
		return nil, fmt.Errorf("failed to query recent stories: %w", err)
	}
	defer rows.Close()

	var records []SentStoryRecord
	for rows.Next() {
		var rec SentStoryRecord
		var embeddingRaw []byte
		if err := rows.Scan(&rec.Hash, &rec.Title, &rec.TitleUkrainian, &rec.StoryClusterKey, &embeddingRaw, &rec.SentAt, &rec.Category, &rec.TelegramMessageID); err != nil {
			logger.Warn("Failed to scan sent story record", "error", err)
			continue
		}
		if len(embeddingRaw) > 0 {
			var vec []float32
			if err := json.Unmarshal(embeddingRaw, &vec); err == nil {
				rec.Embedding = vec
			}
		}
		records = append(records, rec)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating recent stories: %w", err)
	}
	return records, nil
}

// CheckSemanticDuplicate performs two-tier deduplication against stories published in the lookback window.
func (pc *PostgresCache) CheckSemanticDuplicate(clusterKey string, candidateEmbedding []float32, titleUA string, lookback time.Duration, keyThreshold, cosineThreshold float64, shadowMode bool) (SemanticCheckResult, error) {
	recentStories, err := pc.GetRecentStories(lookback)
	if err != nil {
		logger.Warn("Failed to get recent stories for semantic dedup, degrading gracefully", "error", err)
		return SemanticCheckResult{ShadowMode: shadowMode, Trigger: "none"}, err
	}
	return evaluateSemanticDuplicates(recentStories, clusterKey, candidateEmbedding, keyThreshold, cosineThreshold, shadowMode), nil
}

// evaluateSemanticDuplicates runs the shared two-tier cluster-key + cosine similarity check
// across PostgresCache and FileCache.
func evaluateSemanticDuplicates(
	recentStories []SentStoryRecord,
	clusterKey string,
	candidateEmbedding []float32,
	keyThreshold, cosineThreshold float64,
	shadowMode bool,
) SemanticCheckResult {
	result := SemanticCheckResult{
		ShadowMode: shadowMode,
		Trigger:    "none",
	}

	for _, rec := range recentStories {
		if clusterKey != "" && rec.StoryClusterKey != "" {
			simKey := embedding.ClusterKeySimilarity(clusterKey, rec.StoryClusterKey)
			if simKey > result.ClusterSimilarity {
				result.ClusterSimilarity = simKey
				if simKey >= keyThreshold && result.MatchedTitle == "" {
					result.MatchedTitle = firstNonEmpty(rec.TitleUkrainian, rec.Title)
				}
			}
		}

		if len(candidateEmbedding) > 0 && len(rec.Embedding) > 0 {
			simCos := embedding.CosineSimilarity(candidateEmbedding, rec.Embedding)
			if simCos > result.CosineSimilarity {
				result.CosineSimilarity = simCos
				if simCos >= cosineThreshold {
					result.MatchedTitle = firstNonEmpty(rec.TitleUkrainian, rec.Title)
				}
			}
		}
	}

	tier1Fired := result.ClusterSimilarity >= keyThreshold && keyThreshold > 0
	tier2Fired := result.CosineSimilarity >= cosineThreshold && cosineThreshold > 0
	result.WouldReject = tier1Fired || tier2Fired

	switch {
	case tier1Fired && tier2Fired:
		result.Trigger = "tier1_and_tier2"
	case tier1Fired:
		result.Trigger = "tier1_cluster_key"
	case tier2Fired:
		result.Trigger = "tier2_embedding"
	default:
		result.Trigger = "none"
	}

	if shadowMode {
		result.IsDuplicate = tier1Fired
	} else {
		result.IsDuplicate = result.WouldReject
	}
	return result
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// TryReservePublish atomically claims a news hash prior to publishing to Telegram.
func (pc *PostgresCache) TryReservePublish(hash, title, url string) (bool, error) {
	query := `
		INSERT INTO sent_news (hash, title, link, source_url, sent_at, reserved_at)
		VALUES ($1, $2, $3, $3, (NOW() AT TIME ZONE 'UTC'), (NOW() AT TIME ZONE 'UTC'))
		ON CONFLICT (hash) DO UPDATE SET
			title = EXCLUDED.title,
			link = EXCLUDED.link,
			source_url = EXCLUDED.source_url,
			reserved_at = (NOW() AT TIME ZONE 'UTC')
		WHERE sent_news.content_hash IS NULL
		  AND sent_news.reserved_at IS NOT NULL
		  AND sent_news.reserved_at < (NOW() AT TIME ZONE 'UTC') - INTERVAL '15 minutes'
		RETURNING id;
	`
	var id int
	err := pc.db.QueryRow(query, hash, title, url).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// CancelPublishReservation releases the unfulfilled reservation if Telegram sending fails.
func (pc *PostgresCache) CancelPublishReservation(hash string) error {
	_, err := pc.db.Exec(`DELETE FROM sent_news WHERE hash = $1 AND content_hash IS NULL;`, hash)
	return err
}

// IsFunFactRecentlyUsed checks whether a similar fact was posted within TTL window.
func (pc *PostgresCache) IsFunFactRecentlyUsed(funFact string) bool {
	hash := generateFunFactHash(funFact)
	if hash == "" {
		return false
	}
	cutoffTime := time.Now().Add(-time.Duration(pc.ttlHours) * time.Hour)
	var count int
	err := pc.db.QueryRow(
		`SELECT COUNT(*) FROM fun_fact_cache WHERE fact_hash = $1 AND used_at > $2`,
		hash, cutoffTime,
	).Scan(&count)
	if err != nil {
		logger.Warn("Error checking fun_fact repeat", "error", err)
		return false
	}
	return count > 0
}

// MarkFunFactUsed stores/refreshes usage time for a fact hash.
func (pc *PostgresCache) MarkFunFactUsed(funFact string) error {
	hash := generateFunFactHash(funFact)
	if hash == "" {
		return nil
	}
	_, err := pc.db.Exec(`
		INSERT INTO fun_fact_cache (fact_hash, fact_text, used_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (fact_hash) DO UPDATE SET
			fact_text = EXCLUDED.fact_text,
			used_at = NOW()
	`, hash, strings.TrimSpace(funFact))
	return err
}

func generateContentHash(content string) string {
	normalized := normalizeContentForHash(content)
	numbers := extractSignificantNumbers(normalized)
	sort.Strings(numbers)

	signature := "t:" + normalized
	if len(numbers) > 0 {
		signature = "n:" + strings.Join(numbers, ",") + "|" + signature
	}

	sum := sha256.Sum256([]byte(signature))
	return hex.EncodeToString(sum[:16])
}

func generateLegacyContentHash(content string) string {
	normalized := strings.ToLower(content)
	numbers := extractSignificantNumbers(normalized)
	if len(numbers) == 0 {
		var textOnly strings.Builder
		for _, r := range normalized {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				textOnly.WriteRune(r)
			}
		}
		text := textOnly.String()
		if len(text) > 200 {
			text = text[:200]
		}
		h := fnv.New64a()
		_, _ = h.Write([]byte(text))
		return fmt.Sprintf("%016x", h.Sum64())
	}
	sort.Strings(numbers)
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(numbers, ",")))
	return fmt.Sprintf("%016x", h.Sum64())
}

func normalizeTitleForDedup(title string) string {
	title = strings.ToLower(title)
	var buf strings.Builder
	for _, r := range title {
		if unicode.IsLetter(r) || unicode.IsSpace(r) {
			buf.WriteRune(r)
		} else {
			buf.WriteRune(' ')
		}
	}
	stopWords := map[string]bool{
		"i": true, "er": true, "og": true, "en": true, "et": true,
		"af": true, "til": true, "med": true, "på": true, "for": true,
		"at": true, "de": true, "den": true, "det": true, "har": true,
		"fra": true, "om": true, "som": true, "efter": true, "ikke": true,
		"the": true, "a": true, "an": true, "in": true, "of": true,
		"to": true, "and": true, "is": true, "are": true,
	}
	var words []string
	for _, w := range strings.Fields(buf.String()) {
		if len([]rune(w)) < 3 || stopWords[w] {
			continue
		}
		words = append(words, w)
		if len(words) == 5 {
			break
		}
	}
	return strings.Join(words, " ")
}

func extractSignificantNumbers(normalized string) []string {
	var numbers []string
	var currentNum strings.Builder
	prevWasDigit := false

	for _, r := range normalized {
		if r >= '0' && r <= '9' {
			currentNum.WriteRune(r)
			prevWasDigit = true
		} else if (r == '.' || r == ',') && prevWasDigit {
			// keep separators inside numbers (e.g. 55.000 -> 55000)
		} else {
			if currentNum.Len() > 0 {
				num := currentNum.String()
				if len(num) >= 4 {
					numbers = append(numbers, num)
				}
				currentNum.Reset()
			}
			prevWasDigit = false
		}
	}
	if currentNum.Len() > 0 {
		num := currentNum.String()
		if len(num) >= 4 {
			numbers = append(numbers, num)
		}
	}
	return numbers
}

func normalizeContentForHash(content string) string {
	lower := strings.ToLower(stripNumericSeparators(content))
	var b strings.Builder
	b.Grow(len(lower))
	lastSpace := false
	for _, r := range lower {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
			continue
		}
		if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
}

func stripNumericSeparators(content string) string {
	runes := []rune(content)
	var b strings.Builder
	b.Grow(len(content))
	for i, r := range runes {
		if (r == '.' || r == ',') && i > 0 && i+1 < len(runes) {
			if unicode.IsDigit(runes[i-1]) && unicode.IsDigit(runes[i+1]) {
				continue
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

func normalizeFunFactForHash(fact string) string {
	fact = strings.ToLower(strings.TrimSpace(fact))
	if fact == "" {
		return ""
	}
	fact = strings.TrimLeftFunc(fact, func(r rune) bool {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
		switch r {
		case ',', '.', ':', ';', '!', '?', '-', '—', '–':
			return true
		default:
			return unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r)
		}
	})
	return strings.Join(strings.Fields(fact), " ")
}

func generateFunFactHash(fact string) string {
	normalized := normalizeFunFactForHash(fact)
	if normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:16])
}
