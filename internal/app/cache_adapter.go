package app

import (
	"context"
	"time"

	"github.com/deusflow/News/internal/storage"
)

// DedupeStore handles deduplication queries, hashing, and marking articles as sent.
type DedupeStore interface {
	GenerateNewsHash(title, link string) string
	IsAlreadySent(hash string) bool
	IsSourceURLSent(sourceURL string) bool
	IsContentDuplicate(content string) (bool, string)
	IsTitleNearDuplicate(title string) (bool, string)
	CheckSemanticDuplicate(clusterKey string, candidateEmbedding []float32, titleUA string, lookback time.Duration, keyThreshold, cosineThreshold float64, shadowMode bool) (storage.SemanticCheckResult, error)
	GetRecentStories(lookback time.Duration) ([]storage.SentStoryRecord, error)
	SaveTelegramMessageID(hash string, msgID int) error
	MarkAsSent(hash, title, link, category, source string) error
	MarkAsSentWithContent(hash, title, link, content, category, source string) error
	MarkAsSentWithSemanticData(hash, title, link, content, category, source, titleUA, clusterKey string, emb []float32) error
	TryReservePublish(hash, title, url string) (bool, error)
	CancelPublishReservation(hash string) error
	IsFunFactRecentlyUsed(funFact string) bool
	MarkFunFactUsed(funFact string) error
}

// StateStore persists key-value status for health monitoring and run counters.
type StateStore interface {
	GetState(key string) (string, error)
	SetState(key, value string) error
}

// DLQStore manages the dead letter queue for failed Telegram deliveries.
type DLQStore interface {
	SaveFailedNews(title, link, imageURL, messageText, errorMsg string) error
	GetFailedNews(limit int) ([]storage.FailedItem, error)
	DeleteFailedNews(id int) error
	IncrementFailedAttempts(id int, errorMsg string) error
}

// DelayedPostStore manages delayed high-impact publications and admin-approved drafts.
type DelayedPostStore interface {
	EnqueueDelayedPost(hash string, title, link, newsJSON string, delay time.Duration) error
	GetReadyDelayedPosts(ctx context.Context) ([]storage.DelayedPost, error)
	MarkDelayedPostSent(id int) error
	MarkDelayedPostFailed(id int, errMsg string) error
	SaveAdminPendingPost(hash, title, link, newsJSON string) error
	GetAdminPendingPost(ctx context.Context, hash string) (*storage.DelayedPost, error)
}

// SyncQueueStore manages reliable secondary delivery to Supabase.
type SyncQueueStore interface {
	EnqueueSupabaseSync(hash string, payload []byte) error
	GetPendingSupabaseSync(limit int) ([]storage.SyncQueueItem, error)
	DeleteSyncQueueItem(id int) error
	IncrementSyncQueueAttempts(id int, errMsg string) error
	MarkSupabaseSynced(hash string) error
}

// AITranslationCache caches LLM translation payloads to save token costs and prevent duplicate API calls.
type AITranslationCache interface {
	GetCachedAITranslation(hash string) (string, error)
	SaveCachedAITranslation(hash, link, title, responseJSON string) error
}

// CacheAdapter is the aggregate contract embedding all storage capabilities.
type CacheAdapter interface {
	DedupeStore
	StateStore
	DLQStore
	DelayedPostStore
	SyncQueueStore
	AITranslationCache
}

// FileCacheAdapter wraps *storage.FileCache so shared methods are promoted via embedding
// while PostgreSQL-only features (DLQ, Supabase sync queue, fun-fact history) return safe no-ops.
type FileCacheAdapter struct {
	*storage.FileCache
}

func (f *FileCacheAdapter) IsSourceURLSent(string) bool              { return false }
func (f *FileCacheAdapter) IsContentDuplicate(string) (bool, string) { return false, "" }
func (f *FileCacheAdapter) IsTitleNearDuplicate(string) (bool, string) {
	return false, ""
}

func (f *FileCacheAdapter) MarkAsSent(hash, title, link, category, source string) error {
	f.FileCache.MarkAsSent(hash, title, link, category, source)
	return nil
}

func (f *FileCacheAdapter) MarkAsSentWithContent(hash, title, link, content, category, source string) error {
	f.FileCache.MarkAsSent(hash, title, link, category, source)
	return nil
}

func (f *FileCacheAdapter) MarkAsSentWithSemanticData(hash, title, link, content, category, source, titleUA, clusterKey string, emb []float32) error {
	f.FileCache.MarkAsSentWithSemanticData(hash, title, link, category, source, titleUA, clusterKey, emb)
	return nil
}

func (f *FileCacheAdapter) GetReadyDelayedPosts(context.Context) ([]storage.DelayedPost, error) {
	return f.FileCache.GetReadyDelayedPosts()
}

func (f *FileCacheAdapter) GetAdminPendingPost(_ context.Context, hash string) (*storage.DelayedPost, error) {
	return f.FileCache.GetAdminPendingPost(hash)
}

// Postgres-only capabilities (no-ops in temporary file cache mode)
func (f *FileCacheAdapter) MarkSupabaseSynced(string) error                          { return nil }
func (f *FileCacheAdapter) IsFunFactRecentlyUsed(string) bool                        { return false }
func (f *FileCacheAdapter) MarkFunFactUsed(string) error                             { return nil }
func (f *FileCacheAdapter) EnqueueSupabaseSync(string, []byte) error                 { return nil }
func (f *FileCacheAdapter) GetPendingSupabaseSync(int) ([]storage.SyncQueueItem, error) {
	return nil, nil
}
func (f *FileCacheAdapter) DeleteSyncQueueItem(int) error                    { return nil }
func (f *FileCacheAdapter) IncrementSyncQueueAttempts(int, string) error     { return nil }
func (f *FileCacheAdapter) SaveFailedNews(string, string, string, string, string) error {
	return nil
}
func (f *FileCacheAdapter) GetFailedNews(int) ([]storage.FailedItem, error) { return nil, nil }
func (f *FileCacheAdapter) DeleteFailedNews(int) error                       { return nil }
func (f *FileCacheAdapter) IncrementFailedAttempts(int, string) error        { return nil }

// PostgresCacheAdapter embeds *storage.PostgresCache so all CacheAdapter methods are promoted directly.
type PostgresCacheAdapter struct {
	*storage.PostgresCache
}
