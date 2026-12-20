package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/deusflow/News/internal/logger"
)

// DelayedPostMaxAge caps how long a queued secondary post remains eligible for publication
// so a long GitHub Actions outage or quiet-hours gap never publishes yesterday's news as fresh.
const DelayedPostMaxAge = 12 * time.Hour

// DelayedPost represents an item in the delayed_posts queue.
type DelayedPost struct {
	ID           int        `json:"id"`
	Hash         string     `json:"hash"`
	Title        string     `json:"title"`
	Link         string     `json:"link"`
	NewsJSON     string     `json:"news_json"`
	PublishAfter time.Time  `json:"publish_after"`
	Status       string     `json:"status"` // 'pending', 'processing', 'sent', 'failed', 'expired'
	ClaimedAt    *time.Time `json:"claimed_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// EnqueueDelayedPost schedules a high-impact secondary post for publication after delay.
func (pc *PostgresCache) EnqueueDelayedPost(hash, title, link, newsJSON string, delay time.Duration) error {
	query := `
		INSERT INTO delayed_posts (hash, title, link, news_json, publish_after, status, created_at)
		VALUES ($1, $2, $3, $4, NOW() + $5 * INTERVAL '1 second', 'pending', NOW())
		ON CONFLICT (hash) DO UPDATE 
		SET publish_after = EXCLUDED.publish_after, status = 'pending'
		WHERE delayed_posts.status != 'sent';
	`
	seconds := int64(delay.Seconds())
	if _, err := pc.db.Exec(query, hash, title, link, newsJSON, seconds); err != nil {
		return fmt.Errorf("failed to enqueue delayed post: %w", err)
	}
	logger.Info("Postgres: enqueued delayed post", "title", title, "hash", hash, "delay", delay)
	return nil
}

// GetReadyDelayedPosts expires posts older than 12h, then atomically claims ready delayed posts.
func (pc *PostgresCache) GetReadyDelayedPosts(ctx context.Context) ([]DelayedPost, error) {
	_, _ = pc.db.ExecContext(ctx, `UPDATE delayed_posts SET status = 'expired' WHERE status = 'pending' AND created_at < (NOW() AT TIME ZONE 'UTC') - INTERVAL '12 hours'`)

	query := `
		WITH ready AS (
			SELECT id
			FROM delayed_posts
			WHERE publish_after <= (NOW() AT TIME ZONE 'UTC')
			  AND created_at >= (NOW() AT TIME ZONE 'UTC') - INTERVAL '12 hours'
			  AND (status = 'pending' OR (status = 'processing' AND COALESCE(claimed_at, '-infinity'::timestamp) < (NOW() AT TIME ZONE 'UTC') - INTERVAL '30 minutes'))
			ORDER BY publish_after ASC
			LIMIT 5
			FOR UPDATE SKIP LOCKED
		)
		UPDATE delayed_posts
		SET status = 'processing', claimed_at = (NOW() AT TIME ZONE 'UTC')
		FROM ready
		WHERE delayed_posts.id = ready.id
		RETURNING delayed_posts.id, delayed_posts.hash, delayed_posts.title, delayed_posts.link, delayed_posts.news_json, delayed_posts.publish_after, delayed_posts.status, delayed_posts.created_at;
	`
	rows, err := pc.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to query ready delayed posts: %w", err)
	}
	defer rows.Close()

	var posts []DelayedPost
	for rows.Next() {
		var dp DelayedPost
		if err := rows.Scan(&dp.ID, &dp.Hash, &dp.Title, &dp.Link, &dp.NewsJSON, &dp.PublishAfter, &dp.Status, &dp.CreatedAt); err != nil {
			logger.Warn("failed to scan delayed post", "error", err)
			continue
		}
		posts = append(posts, dp)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating ready delayed posts: %w", err)
	}
	return posts, nil
}

// MarkDelayedPostSent marks a delayed post as sent.
func (pc *PostgresCache) MarkDelayedPostSent(id int) error {
	_, err := pc.db.Exec(`UPDATE delayed_posts SET status = 'sent' WHERE id = $1;`, id)
	return err
}

// MarkDelayedPostFailed marks a delayed post as failed.
func (pc *PostgresCache) MarkDelayedPostFailed(id int, errMsg string) error {
	_, err := pc.db.Exec(`UPDATE delayed_posts SET status = 'failed' WHERE id = $1;`, id)
	return err
}

// SaveAdminPendingPost stores a translated news item sent to Admin DM so tapping
// "Publish" in Telegram can publish it later via -mode=approve without re-running AI.
func (pc *PostgresCache) SaveAdminPendingPost(hash, title, link, newsJSON string) error {
	query := `
		INSERT INTO delayed_posts (hash, title, link, news_json, publish_after, status, created_at)
		VALUES ($1, $2, $3, $4, NOW(), 'admin_pending', NOW())
		ON CONFLICT (hash) DO UPDATE
		SET news_json = EXCLUDED.news_json, status = 'admin_pending', created_at = NOW()
		WHERE delayed_posts.status != 'sent';
	`
	if _, err := pc.db.Exec(query, hash, title, link, newsJSON); err != nil {
		return fmt.Errorf("failed to save admin pending post: %w", err)
	}
	return nil
}

// GetAdminPendingPost loads a pending admin-review post by its hash.
func (pc *PostgresCache) GetAdminPendingPost(ctx context.Context, hash string) (*DelayedPost, error) {
	query := `
		SELECT id, hash, title, link, news_json, publish_after, status, created_at
		FROM delayed_posts
		WHERE hash = $1 AND status = 'admin_pending'
		LIMIT 1;
	`
	var dp DelayedPost
	err := pc.db.QueryRowContext(ctx, query, hash).Scan(
		&dp.ID, &dp.Hash, &dp.Title, &dp.Link, &dp.NewsJSON, &dp.PublishAfter, &dp.Status, &dp.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &dp, nil
}
