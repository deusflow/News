package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/deusflow/News/internal/config"
	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/news"
	"github.com/deusflow/News/internal/publisher"
	"github.com/deusflow/News/internal/storage"
	"github.com/deusflow/News/internal/telegram"
)

// RunApprovePost publishes an admin-approved draft (stored with status='admin_pending'
// when sent to Admin DM) into the main Telegram channel and archives it to Supabase.
// Does not require AI keys or quiet-hours gating because publication is explicitly triggered by the admin.
func RunApprovePost(ctx context.Context, cfg *config.Config, hash string) error {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return fmt.Errorf("APPROVE_HASH is required for approve mode")
	}
	if cfg.Telegram.Token == "" || cfg.Telegram.ChatID == "" {
		return fmt.Errorf("TELEGRAM_TOKEN and TELEGRAM_CHAT_ID are required for approve mode")
	}
	if !cfg.Database.UsePostgres || cfg.Database.URL == "" {
		return fmt.Errorf("DATABASE_URL with USE_POSTGRES=true is required for approve mode")
	}

	pgCache, err := storage.NewPostgresCache(cfg.Database.URL, cfg.Database.TTL)
	if err != nil {
		return fmt.Errorf("postgres init error: %w", err)
	}
	defer func() { _ = pgCache.Close() }()

	cacheAdapter := &PostgresCacheAdapter{PostgresCache: pgCache}

	dp, err := cacheAdapter.GetAdminPendingPost(ctx, hash)
	if err != nil {
		return fmt.Errorf("load admin pending post %q: %w", hash, err)
	}

	var item news.News
	if err := json.Unmarshal([]byte(dp.NewsJSON), &item); err != nil {
		return fmt.Errorf("unmarshal approved post JSON: %w", err)
	}

	var buttons [][]telegram.InlineButton
	if cfg.Feature.EnableInlineButtons {
		if copySnippet := news.BuildCopyTextSnippet(item); copySnippet != "" {
			buttons = append(buttons, []telegram.InlineButton{
				{Text: "📋 Скопіювати данською", CopyText: &telegram.CopyTextButton{Text: copySnippet}},
			})
		}
		if item.Link != "" {
			buttons = append(buttons, []telegram.InlineButton{
				{Text: "🔗 Читати оригінал / Læs mere", URL: item.Link},
			})
		}
	}

	msgID, outText, err := publisher.SendFormattedNews(cfg, item, buttons)
	if err != nil {
		_ = cacheAdapter.MarkDelayedPostFailed(dp.ID, err.Error())
		if adminID := strings.TrimSpace(cfg.Telegram.AdminChatID); adminID != "" {
			_ = telegram.SendAdminAlert(cfg.Telegram.Token, adminID,
				fmt.Sprintf("❌ Не вдалося опублікувати схвалену новину:\n%s\nПомилка: %v", item.Title, err))
		}
		return fmt.Errorf("publish approved post to Telegram: %w", err)
	}

	_ = cacheAdapter.MarkDelayedPostSent(dp.ID)
	_ = cacheAdapter.MarkAsSentWithSemanticData(
		dp.Hash, item.Title, item.Link, outText, item.Category, item.SourceName,
		item.TitleUkrainian, item.StoryClusterKey, item.Embedding,
	)
	if msgID > 0 {
		_ = cacheAdapter.SaveTelegramMessageID(dp.Hash, msgID)
	}

	if cfg.Supabase.Enable {
		supabaseClient, sbErr := storage.NewSupabaseClientWithOptions(cfg.Supabase.URL, cfg.Supabase.ServiceKey, storage.SupabaseClientOptions{
			HTTPTimeout:           time.Duration(cfg.Supabase.HTTPTimeoutSeconds) * time.Second,
			DuplicateCheckTimeout: time.Duration(cfg.Supabase.DuplicateCheckTimeoutSeconds) * time.Second,
			MaxRetries:            cfg.Supabase.MaxRetries,
			RetryBaseDelay:        time.Duration(cfg.Supabase.RetryBaseDelaySeconds) * time.Second,
			RetryMaxDelay:         time.Duration(cfg.Supabase.RetryMaxDelaySeconds) * time.Second,
		})
		if sbErr == nil {
			saveToSupabase(ctx, cacheAdapter, supabaseClient, dp.Hash, item)
		} else {
			logger.Warn("Supabase client unavailable during approve publish", "error", sbErr)
		}
	}

	if adminID := strings.TrimSpace(cfg.Telegram.AdminChatID); adminID != "" {
		title := item.TitleUkrainian
		if strings.TrimSpace(title) == "" {
			title = item.Title
		}
		_ = telegram.SendAdminAlert(cfg.Telegram.Token, adminID, fmt.Sprintf("✅ Опубліковано в канал: %s", title))
	}

	logger.Info("Approved admin post published successfully", "hash", dp.Hash, "title", item.Title, "msg_id", msgID)
	return nil
}
