package database

import (
	"context"
	"database/sql"
	"fmt"
)

type migration struct {
	version int
	sql     string
}

var schemaMigrations = []migration{
	{
		version: 1,
		sql: `CREATE TABLE workflows (
			id TEXT PRIMARY KEY,
			prompt TEXT NOT NULL,
			status TEXT NOT NULL CHECK(status IN ('queued', 'running', 'succeeded', 'failed')),
			result TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
	},
	{
		version: 2,
		sql: `CREATE TABLE users (
			id TEXT PRIMARY KEY,
			singleton INTEGER NOT NULL DEFAULT 1 CHECK(singleton = 1) UNIQUE,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);
		CREATE TABLE auth_tokens (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			name TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL CHECK(kind IN ('session', 'api_token')),
			token_hash TEXT NOT NULL UNIQUE,
			csrf_token TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			last_used_at TEXT NOT NULL
		);
		CREATE INDEX idx_auth_tokens_user_id ON auth_tokens(user_id);
		CREATE INDEX idx_auth_tokens_expires_at ON auth_tokens(expires_at);`,
	},
	{
		version: 3,
		sql: `CREATE TABLE projects (
            id TEXT PRIMARY KEY,
            owner_id TEXT NOT NULL REFERENCES users(id),
            spec TEXT NOT NULL CHECK(json_valid(spec)),
            version INTEGER NOT NULL DEFAULT 1 CHECK(version>0),
            deleted_at TEXT,
            created_at TEXT NOT NULL,
            updated_at TEXT NOT NULL
        );
        CREATE INDEX idx_projects_owner ON projects(owner_id,id);
        CREATE TABLE project_assets (
            id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL REFERENCES projects(id),
            UNIQUE(project_id,id)
        );
        CREATE TABLE scenes (
            id TEXT PRIMARY KEY,
            project_id TEXT NOT NULL REFERENCES projects(id),
            position INTEGER NOT NULL CHECK(position>=0),
            revision INTEGER NOT NULL CHECK(revision>0),
            created_at TEXT NOT NULL,
            updated_at TEXT NOT NULL,
            deleted_at TEXT,
            UNIQUE(id,project_id)
        );
        CREATE UNIQUE INDEX idx_scene_position ON scenes(project_id,position) WHERE deleted_at IS NULL;
        CREATE TABLE scene_revisions (
            scene_id TEXT NOT NULL,
            project_id TEXT NOT NULL,
            revision INTEGER NOT NULL CHECK(revision>0),
            spec TEXT NOT NULL CHECK(json_valid(spec)),
            created_at TEXT NOT NULL,
            PRIMARY KEY(scene_id,revision),
            UNIQUE(scene_id,project_id,revision),
            FOREIGN KEY(scene_id,project_id) REFERENCES scenes(id,project_id)
        );
        CREATE TRIGGER scene_revision_immutable BEFORE UPDATE ON scene_revisions
        BEGIN SELECT RAISE(ABORT, 'scene revisions are immutable'); END;
        CREATE TABLE scene_asset_refs (
            scene_id TEXT NOT NULL,
            project_id TEXT NOT NULL,
            revision INTEGER NOT NULL,
            asset_id TEXT NOT NULL,
            PRIMARY KEY(scene_id,revision,asset_id),
            FOREIGN KEY(scene_id,project_id,revision) REFERENCES scene_revisions(scene_id,project_id,revision),
            FOREIGN KEY(project_id,asset_id) REFERENCES project_assets(project_id,id)
        );`,
	},
	{
		version: 4,
		sql: `ALTER TABLE project_assets ADD COLUMN name TEXT NOT NULL DEFAULT '';
        ALTER TABLE project_assets ADD COLUMN kind TEXT NOT NULL DEFAULT '';
        ALTER TABLE project_assets ADD COLUMN content_type TEXT NOT NULL DEFAULT '';
        ALTER TABLE project_assets ADD COLUMN size_bytes INTEGER NOT NULL DEFAULT 0 CHECK(size_bytes>=0);
        ALTER TABLE project_assets ADD COLUMN sha256 TEXT NOT NULL DEFAULT '';
        ALTER TABLE project_assets ADD COLUMN media TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(media));
        ALTER TABLE project_assets ADD COLUMN storage_key TEXT NOT NULL DEFAULT '';
        ALTER TABLE project_assets ADD COLUMN state TEXT NOT NULL DEFAULT 'UPLOADING' CHECK(state IN ('UPLOADING','READY','DELETING'));
        ALTER TABLE project_assets ADD COLUMN lease TEXT NOT NULL DEFAULT '';
        ALTER TABLE project_assets ADD COLUMN created_at TEXT NOT NULL DEFAULT '';
        CREATE INDEX idx_asset_state ON project_assets(state,id);`,
	},
}

// runMigrations applies migrations in order, atomically recording each version with its SQL.
func runMigrations(ctx context.Context, db *sql.DB, migrations []migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migrations: %w", err)
	}
	defer tx.Rollback()

	const createMigrationsTable = `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`
	if _, err := tx.ExecContext(ctx, createMigrationsTable); err != nil {
		return fmt.Errorf("create migration table: %w", err)
	}

	for _, item := range migrations {
		if err := applyMigration(ctx, tx, item); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrations: %w", err)
	}

	return nil
}

func applyMigration(ctx context.Context, tx *sql.Tx, item migration) error {
	var alreadyApplied bool
	const checkQuery = `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = ?)`

	if err := tx.QueryRowContext(ctx, checkQuery, item.version).Scan(&alreadyApplied); err != nil {
		return fmt.Errorf("check migration %d: %w", item.version, err)
	}
	if alreadyApplied {
		return nil
	}

	if _, err := tx.ExecContext(ctx, item.sql); err != nil {
		return fmt.Errorf("apply migration %d: %w", item.version, err)
	}

	const insertQuery = `INSERT INTO schema_migrations (version) VALUES (?)`
	if _, err := tx.ExecContext(ctx, insertQuery, item.version); err != nil {
		return fmt.Errorf("record migration %d: %w", item.version, err)
	}

	return nil
}
