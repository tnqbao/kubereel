package database

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAndForeignKeys(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "workspace #1.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}

	first, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := db.Conn(ctx)
	if err != nil {
		first.Close()
		t.Fatal(err)
	}
	var enabled int
	if err := second.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 {
		t.Errorf("foreign keys on second connection = %d, want 1", enabled)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = db.ExecContext(ctx, `CREATE TABLE parent (id INTEGER PRIMARY KEY); CREATE TABLE child (parent_id INTEGER REFERENCES parent(id))`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO child VALUES (1)`); err == nil {
		t.Fatal("foreign key violation succeeded")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM child`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("child rows = %d, want 0", count)
	}
}

func TestOpenErrors(t *testing.T) {
	ctx := context.Background()
	for _, path := range []string{"", filepath.Join(t.TempDir(), "missing", "db.sqlite")} {
		if db, err := Open(ctx, path); err == nil {
			db.Close()
			t.Errorf("Open(%q) succeeded", path)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if db, err := Open(ctx, filepath.Join(t.TempDir(), "db.sqlite")); err == nil {
		db.Close()
		t.Fatal("Open with canceled context succeeded")
	}
}

func TestMigrations(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	first := []migration{{100, `CREATE TABLE example (id INTEGER PRIMARY KEY)`}}
	for i := 0; i < 2; i++ {
		if err := runMigrations(ctx, db, first); err != nil {
			t.Fatal(err)
		}
	}

	bad := []migration{{101, `CREATE TABLE rolled_back (id INTEGER)`}, {102, `INVALID SQL`}}
	if err := runMigrations(ctx, db, bad); err == nil || !strings.Contains(err.Error(), "migration 102") {
		t.Fatalf("expected migration 102 error, got %v", err)
	}
	var versions, tables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name = 'rolled_back'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	wantVersions := len(schemaMigrations) + 1
	if versions != wantVersions || tables != 0 {
		t.Errorf("versions = %d, rolled back tables = %d; want %d, 0", versions, tables, wantVersions)
	}
}

func TestRenderingMigrationPreservesExistingWorkspace(t *testing.T) {
	ctx := context.Background()
	filename := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	if err = runMigrations(ctx, db, schemaMigrations[:4]); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('owner','admin','preserved','2026-11-30T00:00:00Z','2026-11-30T00:00:00Z');
 INSERT INTO projects(id,owner_id,spec,created_at,updated_at) VALUES('project','owner','{"name":"Existing"}','2026-11-30T00:00:00Z','2026-11-30T00:00:00Z');
 INSERT INTO project_assets(id,project_id,name,state,storage_key) VALUES('asset','project','source.mp4','READY','projects/project/assets/source.mp4');`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var hash, key string
	if err = upgraded.QueryRow(`SELECT password_hash FROM users WHERE id='owner'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if err = upgraded.QueryRow(`SELECT storage_key FROM project_assets WHERE id='asset' AND state='READY'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if hash != "preserved" || key != "projects/project/assets/source.mp4" {
		t.Fatal("upgrade altered existing account or asset")
	}
	var count int
	if err = upgraded.QueryRow(`SELECT count(*) FROM render_tasks`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("new task catalog: %d %v", count, err)
	}
	rows, err := upgraded.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("upgrade broke foreign-key integrity")
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
}
