package storage

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/deusflow/News/internal/logger"
	_ "github.com/lib/pq"
)

// PostgresCache manages sent news items and queues in a PostgreSQL database.
// Methods are organized by domain across dedup_repo.go, delayed_repo.go, cache_repo.go, and migrations.go.
type PostgresCache struct {
	db       *sql.DB
	ttlHours int
}

// DB exposes the underlying pooled *sql.DB connection for read-only queries in auxiliary modes.
func (pc *PostgresCache) DB() *sql.DB {
	return pc.db
}

// NewPostgresCache creates a new PostgreSQL cache instance and runs pending SQL migrations.
func NewPostgresCache(connectionString string, ttlHours int) (*PostgresCache, error) {
	if !strings.Contains(connectionString, "timezone=") {
		switch {
		case strings.Contains(connectionString, "?"):
			connectionString += "&timezone=UTC"
		case strings.HasPrefix(connectionString, "postgres://"), strings.HasPrefix(connectionString, "postgresql://"):
			connectionString += "?timezone=UTC"
		default:
			connectionString += " timezone=UTC"
		}
	}

	db, err := sql.Open("postgres", connectionString)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %v", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("failed to ping database: %v", err)
	}

	// Pool limits tuned for Neon free tier.
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(5 * time.Minute)

	cache := &PostgresCache{
		db:       db,
		ttlHours: ttlHours,
	}

	if err := cache.ensureSchema(); err != nil {
		return nil, fmt.Errorf("failed to initialize schema: %v", err)
	}

	logger.Info("PostgreSQL cache connected successfully")
	return cache, nil
}

// Ping checks database connectivity.
func (pc *PostgresCache) Ping() error {
	return pc.db.Ping()
}

// Cleanup removes expired records across tables while retaining at least 35 days of history
// for semantic dedup, Sunday Digest, and Monthly Calendar.
func (pc *PostgresCache) Cleanup() error {
	cutoffTime := time.Now().Add(-time.Duration(pc.ttlHours) * time.Hour)

	historyTTLHours := pc.ttlHours
	if historyTTLHours < 840 {
		historyTTLHours = 840
	}
	historyCutoff := time.Now().Add(-time.Duration(historyTTLHours) * time.Hour)

	result, err := pc.db.Exec(`DELETE FROM sent_news WHERE sent_at < $1`, historyCutoff)
	if err != nil {
		return fmt.Errorf("failed to cleanup sent_news: %v", err)
	}
	if rows, _ := result.RowsAffected(); rows > 0 {
		logger.Info("Cleaned old sent_news records", "rows", rows)
	}

	// Expire stale pending delayed posts (>12h old) before purging finished rows.
	_, _ = pc.db.Exec(`UPDATE delayed_posts SET status = 'expired' WHERE status = 'pending' AND created_at < (NOW() AT TIME ZONE 'UTC') - INTERVAL '12 hours'`)

	cleanupTables := []struct {
		name  string
		query string
		arg   time.Time
	}{
		{"failed_news", `DELETE FROM failed_news WHERE last_attempt_at < $1`, cutoffTime},
		{"delayed_posts", `DELETE FROM delayed_posts WHERE status <> 'pending' AND created_at < $1`, cutoffTime},
		{"fun_fact_cache", `DELETE FROM fun_fact_cache WHERE used_at < $1`, historyCutoff},
		{"ai_translation_cache", `DELETE FROM ai_translation_cache WHERE created_at < $1`, cutoffTime},
	}

	for _, tbl := range cleanupTables {
		res, err := pc.db.Exec(tbl.query, tbl.arg)
		if err != nil {
			logger.Warn("Failed to cleanup table", "table", tbl.name, "error", err)
			continue
		}
		if rows, _ := res.RowsAffected(); rows > 0 {
			logger.Info("Cleaned old records", "table", tbl.name, "rows", rows)
		}
	}

	return nil
}

// Close closes the database connection pool.
func (pc *PostgresCache) Close() error {
	if pc.db != nil {
		return pc.db.Close()
	}
	return nil
}
