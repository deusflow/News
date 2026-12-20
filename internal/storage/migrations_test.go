package storage

import (
	"strings"
	"testing"
)

func TestLoadMigrations_SortedAndNonEmpty(t *testing.T) {
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatalf("loadMigrations() error = %v", err)
	}
	if len(migrations) < 2 {
		t.Fatalf("expected at least 2 migrations, got %d", len(migrations))
	}

	for i, m := range migrations {
		if m.version != i+1 {
			t.Errorf("migration[%d] version = %d, want sequential %d (%s)", i, m.version, i+1, m.name)
		}
		if strings.TrimSpace(m.sql) == "" {
			t.Errorf("migration %s has empty SQL", m.name)
		}
	}

	if !strings.Contains(migrations[0].sql, "CREATE TABLE IF NOT EXISTS sent_news") {
		t.Errorf("expected migration 001 to create sent_news table")
	}
	if !strings.Contains(migrations[1].sql, "ADD COLUMN IF NOT EXISTS story_cluster_key") {
		t.Errorf("expected migration 002 to add story_cluster_key column")
	}
}
