-- 002_semantic_and_queue_columns.sql
-- Idempotent column and index additions for semantic dedup, Supabase sync tracking, publish locks, and threading

ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS content_hash VARCHAR(64);
CREATE INDEX IF NOT EXISTS idx_sent_news_content_hash ON sent_news(content_hash);

ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS source_url TEXT;
ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS supabase_synced BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX IF NOT EXISTS idx_sent_news_source_url ON sent_news(source_url);
CREATE INDEX IF NOT EXISTS idx_sent_news_supabase_synced ON sent_news(supabase_synced) WHERE supabase_synced = FALSE;

ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS title_norm TEXT;
CREATE INDEX IF NOT EXISTS idx_sent_news_title_norm ON sent_news(title_norm);

ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS story_cluster_key VARCHAR(150);
ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS title_ukrainian TEXT;
ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS embedding JSONB;
CREATE INDEX IF NOT EXISTS idx_sent_news_story_cluster_key ON sent_news(story_cluster_key);

ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS reserved_at TIMESTAMP;
CREATE INDEX IF NOT EXISTS idx_sent_news_reserved_at ON sent_news(reserved_at) WHERE content_hash IS NULL;

ALTER TABLE sent_news ADD COLUMN IF NOT EXISTS telegram_message_id BIGINT DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_sent_news_telegram_msg_id ON sent_news(telegram_message_id);

ALTER TABLE delayed_posts ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMP;
