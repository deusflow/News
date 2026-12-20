package storage

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/deusflow/News/internal/logger"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type schemaMigration struct {
	version int
	name    string
	sql     string
}

func loadMigrations() ([]schemaMigration, error) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	var migrations []schemaMigration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			return nil, fmt.Errorf("migration filename %q must start with <version>_", entry.Name())
		}
		version, err := strconv.Atoi(prefix)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("invalid migration version in %q: %v", entry.Name(), err)
		}

		raw, err := fs.ReadFile(migrationsFS, "migrations/"+entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", entry.Name(), err)
		}

		migrations = append(migrations, schemaMigration{
			version: version,
			name:    entry.Name(),
			sql:     string(raw),
		})
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].version < migrations[j].version
	})

	for i := 1; i < len(migrations); i++ {
		if migrations[i].version == migrations[i-1].version {
			return nil, fmt.Errorf("duplicate migration version %d (%s, %s)",
				migrations[i].version, migrations[i-1].name, migrations[i].name)
		}
	}

	return migrations, nil
}

// ensureSchema runs unapplied versioned SQL migrations from internal/storage/migrations/.
// Short cron runs skip DDL when all migrations are already recorded in schema_version,
// unless FORCE_SCHEMA_INIT=true is set.
func (pc *PostgresCache) ensureSchema() error {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	if len(migrations) == 0 {
		return nil
	}

	if _, err := pc.db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_version (
			version INT PRIMARY KEY,
			applied_at TIMESTAMP NOT NULL DEFAULT NOW()
		);
	`); err != nil {
		return fmt.Errorf("ensure schema_version table: %w", err)
	}

	forceInit := os.Getenv("FORCE_SCHEMA_INIT") == "true"

	applied, err := pc.loadAppliedVersions()
	if err != nil {
		return fmt.Errorf("query applied schema versions: %w", err)
	}

	for _, mig := range migrations {
		if !forceInit && applied[mig.version] {
			continue
		}
		logger.Info("Applying database migration", "version", mig.version, "file", mig.name, "forced", forceInit)
		if err := applyMigrationTx(pc.db, mig); err != nil {
			return err
		}
	}

	return nil
}

func (pc *PostgresCache) loadAppliedVersions() (map[int]bool, error) {
	rows, err := pc.db.Query(`SELECT version FROM schema_version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := make(map[int]bool)
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		applied[v] = true
	}
	return applied, rows.Err()
}

func applyMigrationTx(db *sql.DB, mig schemaMigration) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", mig.name, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(mig.sql); err != nil {
		return fmt.Errorf("execute migration %s: %w", mig.name, err)
	}
	if _, err := tx.Exec(`INSERT INTO schema_version (version) VALUES ($1) ON CONFLICT (version) DO NOTHING`, mig.version); err != nil {
		return fmt.Errorf("record migration version %d (%s): %w", mig.version, mig.name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", mig.name, err)
	}
	return nil
}
