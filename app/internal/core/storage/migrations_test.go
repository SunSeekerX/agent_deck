package storage

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

func TestRegisteredCoreMigrationsOrderAndIdempotency(t *testing.T) {
	const domain = "test_core_mig_domain"
	var order []int

	// Register out of order to verify ascending version execution.
	RegisterCoreMigration(domain, 2, func(db *sql.DB) error {
		order = append(order, 2)
		_, err := db.Exec(`INSERT INTO test_core_mig_items (id, label) VALUES ('k1', 'v2')`)
		return err
	})
	RegisterCoreMigration(domain, 1, func(db *sql.DB) error {
		order = append(order, 1)
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS test_core_mig_items (id TEXT PRIMARY KEY, label TEXT NOT NULL)`)
		return err
	})
	t.Cleanup(func() {
		migrationsMu.Lock()
		delete(coreMigrations, migrationKey{domain: domain, version: 1})
		delete(coreMigrations, migrationKey{domain: domain, version: 2})
		migrationsMu.Unlock()
	})

	coreDB, err := OpenCoreDB(":memory:")
	if err != nil {
		t.Fatalf("OpenCoreDB failed: %v", err)
	}
	defer coreDB.Close()

	if !reflect.DeepEqual(order, []int{1, 2}) {
		t.Fatalf("core migration order = %v, want [1 2]", order)
	}

	var label string
	if err := coreDB.DB().QueryRow(`SELECT label FROM test_core_mig_items WHERE id = 'k1'`).Scan(&label); err != nil || label != "v2" {
		t.Fatalf("expected migrated row v2, got label=%q err=%v", label, err)
	}

	// Re-applying must be idempotent and skip already recorded versions.
	if err := ApplyRegisteredCoreMigrations(coreDB.DB()); err != nil {
		t.Fatalf("second ApplyRegisteredCoreMigrations failed: %v", err)
	}
	if len(order) != 2 {
		t.Fatalf("expected idempotent re-run without duplicate executions, got %v", order)
	}

	// Failing migration must not be recorded in schema_migrations.
	RegisterCoreMigration(domain, 3, func(_ *sql.DB) error {
		return errors.New("boom")
	})
	t.Cleanup(func() {
		migrationsMu.Lock()
		delete(coreMigrations, migrationKey{domain: domain, version: 3})
		migrationsMu.Unlock()
	})
	if err := ApplyRegisteredCoreMigrations(coreDB.DB()); err == nil {
		t.Fatal("expected error from failing v3 migration")
	}
	var count int
	if err := coreDB.DB().QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE domain = ?`, domain).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected exactly 2 recorded versions after failed v3, got count=%d err=%v", count, err)
	}
}

func TestRegisteredAnalyticsMigrationsOrderAndIdempotency(t *testing.T) {
	const domain = "test_analytics_mig_domain"
	var ran int

	RegisterAnalyticsMigration(domain, 1, func(db *sql.DB) error {
		ran++
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS test_analytics_mig_events (id BIGINT PRIMARY KEY, name VARCHAR)`)
		return err
	})
	t.Cleanup(func() {
		migrationsMu.Lock()
		delete(analyticsMigrations, migrationKey{domain: domain, version: 1})
		migrationsMu.Unlock()
	})

	analyticsDB, err := OpenAnalyticsDB(":memory:", "")
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer analyticsDB.Close()

	if ran != 1 {
		t.Fatalf("expected analytics migration to run once on open, got %d", ran)
	}

	if err := ApplyRegisteredAnalyticsMigrations(analyticsDB.db); err != nil {
		t.Fatalf("second ApplyRegisteredAnalyticsMigrations failed: %v", err)
	}
	if ran != 1 {
		t.Fatalf("expected idempotent analytics migration, ran=%d", ran)
	}

	var count int
	if err := analyticsDB.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE domain = ?`, domain).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected 1 recorded analytics migration row, got count=%d err=%v", count, err)
	}
}
