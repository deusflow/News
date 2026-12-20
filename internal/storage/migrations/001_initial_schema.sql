-- 001_initial_schema.sql
-- Core schema for Danish News Bot (Neon PostgreSQL)

CREATE TABLE IF NOT EXISTS sent_news (
    id SERIAL PRIMARY KEY,
    hash VARCHAR(64) UNIQUE NOT NULL,
    title TEXT NOT NULL,
    link TEXT NOT NULL,
    category VARCHAR(50),
    source VARCHAR(100),
    reserved_at TIMESTAMP,
    sent_at TIMESTAMP NOT NULL DEFAULT NOW(),
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_sent_news_hash ON sent_news(hash);
CREATE INDEX IF NOT EXISTS idx_sent_news_sent_at ON sent_news(sent_at);
CREATE INDEX IF NOT EXISTS idx_sent_news_link ON sent_news(link);

CREATE TABLE IF NOT EXISTS supabase_sync_queue (
    id SERIAL PRIMARY KEY,
    sent_news_hash VARCHAR(64) NOT NULL REFERENCES sent_news(hash) ON DELETE CASCADE,
    payload JSONB NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    last_attempt_at TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_sync_queue_hash ON supabase_sync_queue(sent_news_hash);
CREATE INDEX IF NOT EXISTS idx_sync_queue_attempts ON supabase_sync_queue(attempts);

CREATE TABLE IF NOT EXISTS fun_fact_cache (
    id SERIAL PRIMARY KEY,
    fact_hash VARCHAR(64) UNIQUE NOT NULL,
    fact_text TEXT NOT NULL,
    used_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_fun_fact_cache_used_at ON fun_fact_cache(used_at);

CREATE TABLE IF NOT EXISTS failed_news (
    id SERIAL PRIMARY KEY,
    title TEXT NOT NULL,
    link TEXT NOT NULL,
    image_url TEXT,
    message_text TEXT,
    error_msg TEXT,
    attempts INTEGER DEFAULT 1,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    last_attempt_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_failed_news_attempts ON failed_news(attempts);
CREATE INDEX IF NOT EXISTS idx_failed_news_created_at ON failed_news(created_at);

CREATE TABLE IF NOT EXISTS delayed_posts (
    id SERIAL PRIMARY KEY,
    hash VARCHAR(64) UNIQUE NOT NULL,
    title TEXT NOT NULL,
    link TEXT NOT NULL,
    news_json TEXT NOT NULL,
    publish_after TIMESTAMP NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    claimed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_delayed_posts_ready ON delayed_posts(publish_after, status);

CREATE TABLE IF NOT EXISTS bot_state (
    key VARCHAR(100) PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS ai_translation_cache (
    hash VARCHAR(64) PRIMARY KEY,
    link TEXT NOT NULL,
    title TEXT NOT NULL,
    response_json TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ai_translation_cache_created ON ai_translation_cache(created_at);
