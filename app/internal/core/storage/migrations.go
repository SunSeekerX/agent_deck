package storage

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// MigrationFunc executes a single versioned schema migration against the target database.
type MigrationFunc func(db *sql.DB) error

type migrationKey struct {
	domain  string
	version int
}

type migrationEntry struct {
	domain  string
	version int
	fn      MigrationFunc
}

var (
	migrationsMu        sync.RWMutex
	coreMigrations      = map[migrationKey]MigrationFunc{}
	analyticsMigrations = map[migrationKey]MigrationFunc{}
)

// RegisterCoreMigration registers a versioned schema migration for a domain in the Turso core database.
func RegisterCoreMigration(domain string, version int, fn MigrationFunc) {
	dom := strings.TrimSpace(domain)
	if dom == "" || version <= 0 || fn == nil {
		return
	}
	migrationsMu.Lock()
	coreMigrations[migrationKey{domain: dom, version: version}] = fn
	migrationsMu.Unlock()
}

// RegisterAnalyticsMigration registers a versioned schema migration for a domain in the DuckDB analytics database.
func RegisterAnalyticsMigration(domain string, version int, fn MigrationFunc) {
	dom := strings.TrimSpace(domain)
	if dom == "" || version <= 0 || fn == nil {
		return
	}
	migrationsMu.Lock()
	analyticsMigrations[migrationKey{domain: dom, version: version}] = fn
	migrationsMu.Unlock()
}

// ApplyRegisteredCoreMigrations creates schema_migrations and runs pending core migrations in version order.
func ApplyRegisteredCoreMigrations(db *sql.DB) error {
	if db == nil {
		return nil
	}
	const ddl = `CREATE TABLE IF NOT EXISTS schema_migrations (
		domain TEXT NOT NULL,
		version INTEGER NOT NULL,
		applied_at INTEGER NOT NULL,
		PRIMARY KEY (domain, version)
	);`
	return applyRegisteredMigrations(db, "core", ddl, snapshotMigrations(&coreMigrations))
}

// ApplyRegisteredAnalyticsMigrations creates schema_migrations and runs pending DuckDB analytics migrations in version order.
func ApplyRegisteredAnalyticsMigrations(db *sql.DB) error {
	if db == nil {
		return nil
	}
	const ddl = `CREATE TABLE IF NOT EXISTS schema_migrations (
		domain VARCHAR NOT NULL,
		version INTEGER NOT NULL,
		applied_at BIGINT NOT NULL,
		PRIMARY KEY (domain, version)
	);`
	return applyRegisteredMigrations(db, "analytics", ddl, snapshotMigrations(&analyticsMigrations))
}

func snapshotMigrations(reg *map[migrationKey]MigrationFunc) []migrationEntry {
	migrationsMu.RLock()
	entries := make([]migrationEntry, 0, len(*reg))
	for k, fn := range *reg {
		entries = append(entries, migrationEntry{
			domain:  k.domain,
			version: k.version,
			fn:      fn,
		})
	}
	migrationsMu.RUnlock()

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].domain != entries[j].domain {
			return entries[i].domain < entries[j].domain
		}
		return entries[i].version < entries[j].version
	})
	return entries
}

func applyRegisteredMigrations(db *sql.DB, kind, createDDL string, entries []migrationEntry) error {
	if _, err := db.Exec(createDDL); err != nil {
		return fmt.Errorf("create %s schema_migrations table: %w", kind, err)
	}
	if len(entries) == 0 {
		return nil
	}

	applied := make(map[migrationKey]bool, len(entries))
	rows, err := db.Query(`SELECT domain, version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("query %s schema_migrations: %w", kind, err)
	}
	for rows.Next() {
		var k migrationKey
		if serr := rows.Scan(&k.domain, &k.version); serr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan %s schema_migrations: %w", kind, serr)
		}
		applied[k] = true
	}
	readErr := rows.Err()
	_ = rows.Close()
	if readErr != nil {
		return fmt.Errorf("iterate %s schema_migrations: %w", kind, readErr)
	}

	for _, entry := range entries {
		k := migrationKey{domain: entry.domain, version: entry.version}
		if applied[k] {
			continue
		}
		if err := entry.fn(db); err != nil {
			return fmt.Errorf("apply %s migration %s v%d: %w", kind, entry.domain, entry.version, err)
		}
		if _, err := db.Exec(
			`INSERT INTO schema_migrations (domain, version, applied_at) VALUES (?, ?, ?)`,
			entry.domain,
			entry.version,
			time.Now().UTC().UnixMilli(),
		); err != nil {
			return fmt.Errorf("record %s migration %s v%d: %w", kind, entry.domain, entry.version, err)
		}
		applied[k] = true
	}
	return nil
}
