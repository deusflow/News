package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// FailedItem represents a news item that failed to send (DLQ).
type FailedItem struct {
	ID          int
	Title       string
	Link        string
	ImageURL    string
	MessageText string
	ErrorMsg    string
	Attempts    int
}

// SyncQueueItem is a pending Supabase push stored in Neon.
type SyncQueueItem struct {
	ID           int
	SentNewsHash string
	Payload      []byte // raw JSON matching NewsArchive
	Attempts     int
}

// SaveFailedNews saves a failed news item to the DLQ.
func (pc *PostgresCache) SaveFailedNews(title, link, imageURL, messageText, errorMsg string) error {
	query := `
		INSERT INTO failed_news (title, link, image_url, message_text, error_msg, attempts, created_at, last_attempt_at)
		VALUES ($1, $2, $3, $4, $5, 1, NOW(), NOW())
	`
	_, err := pc.db.Exec(query, title, link, imageURL, messageText, errorMsg)
	return err
}

// GetFailedNews retrieves failed news items for retry.
func (pc *PostgresCache) GetFailedNews(limit int) ([]FailedItem, error) {
	query := `
		SELECT id, title, link, image_url, message_text, error_msg, attempts 
		FROM failed_news 
		WHERE attempts < 5 
		ORDER BY created_at ASC 
		LIMIT $1
	`
	rows, err := pc.db.Query(query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []FailedItem
	for rows.Next() {
		var i FailedItem
		if err := rows.Scan(&i.ID, &i.Title, &i.Link, &i.ImageURL, &i.MessageText, &i.ErrorMsg, &i.Attempts); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating failed news: %w", err)
	}
	return items, nil
}

// DeleteFailedNews removes a failed item after successful send.
func (pc *PostgresCache) DeleteFailedNews(id int) error {
	_, err := pc.db.Exec(`DELETE FROM failed_news WHERE id = $1`, id)
	return err
}

// IncrementFailedAttempts updates the attempt counter in DLQ.
func (pc *PostgresCache) IncrementFailedAttempts(id int, errorMsg string) error {
	_, err := pc.db.Exec(`UPDATE failed_news SET attempts = attempts + 1, last_attempt_at = NOW(), error_msg = $2 WHERE id = $1`, id, errorMsg)
	return err
}

// MarkSupabaseSynced marks a sent_news row as successfully pushed to Supabase.
func (pc *PostgresCache) MarkSupabaseSynced(hash string) error {
	_, err := pc.db.Exec(`UPDATE sent_news SET supabase_synced = TRUE WHERE hash = $1`, hash)
	return err
}

// EnqueueSupabaseSync stores the full news payload for later sync to Supabase.
func (pc *PostgresCache) EnqueueSupabaseSync(hash string, payload []byte) error {
	_, err := pc.db.Exec(`
		INSERT INTO supabase_sync_queue (sent_news_hash, payload, attempts, created_at)
		VALUES ($1, $2, 0, NOW())
		ON CONFLICT DO NOTHING
	`, hash, payload)
	return err
}

// GetPendingSupabaseSync returns up to limit items not yet pushed to Supabase (max 5 attempts).
func (pc *PostgresCache) GetPendingSupabaseSync(limit int) ([]SyncQueueItem, error) {
	rows, err := pc.db.Query(`
		SELECT id, sent_news_hash, payload, attempts
		FROM supabase_sync_queue
		WHERE attempts < 5
		ORDER BY created_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []SyncQueueItem
	for rows.Next() {
		var it SyncQueueItem
		if err := rows.Scan(&it.ID, &it.SentNewsHash, &it.Payload, &it.Attempts); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// DeleteSyncQueueItem removes a successfully synced item from the queue.
func (pc *PostgresCache) DeleteSyncQueueItem(id int) error {
	_, err := pc.db.Exec(`DELETE FROM supabase_sync_queue WHERE id = $1`, id)
	return err
}

// IncrementSyncQueueAttempts bumps attempt counter + records error on failure.
func (pc *PostgresCache) IncrementSyncQueueAttempts(id int, errMsg string) error {
	_, err := pc.db.Exec(`
		UPDATE supabase_sync_queue
		SET attempts = attempts + 1, last_attempt_at = NOW(), last_error = $2
		WHERE id = $1
	`, id, errMsg)
	return err
}

// GetState retrieves a persisted string value by key from bot_state.
func (pc *PostgresCache) GetState(key string) (string, error) {
	var val string
	err := pc.db.QueryRow(`SELECT value FROM bot_state WHERE key = $1`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

// SetState updates or inserts a string value into bot_state.
func (pc *PostgresCache) SetState(key, value string) error {
	query := `
		INSERT INTO bot_state (key, value, updated_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW();
	`
	_, err := pc.db.Exec(query, key, value)
	return err
}

// GetCachedAITranslation returns the cached AI response JSON if exists and newer than 48 hours.
func (pc *PostgresCache) GetCachedAITranslation(hash string) (string, error) {
	cutoff := time.Now().Add(-48 * time.Hour)
	var responseJSON string
	err := pc.db.QueryRow(`SELECT response_json FROM ai_translation_cache WHERE hash = $1 AND created_at > $2`, hash, cutoff).Scan(&responseJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return responseJSON, err
}

// SaveCachedAITranslation caches the AI response JSON for a news item to avoid re-generating.
func (pc *PostgresCache) SaveCachedAITranslation(hash, link, title, responseJSON string) error {
	query := `
		INSERT INTO ai_translation_cache (hash, link, title, response_json, created_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (hash) DO UPDATE SET
			response_json = EXCLUDED.response_json,
			created_at = NOW();
	`
	_, err := pc.db.Exec(query, hash, link, title, responseJSON)
	return err
}
