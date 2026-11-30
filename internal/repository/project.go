package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
)

type ProjectRepository struct{ db *sql.DB }

func NewProjectRepository(db *sql.DB) *ProjectRepository { return &ProjectRepository{db: db} }

func (r *ProjectRepository) Create(ctx context.Context, owner string, item project.Project) error {
	raw, err := json.Marshal(item.Spec)
	if err != nil {
		return fmt.Errorf("encode project: %w", err)
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO projects(id,owner_id,spec,version,created_at,updated_at) VALUES(?,?,?,1,?,?)`, item.ID, owner, string(raw), formatTimestamp(item.CreatedAt), formatTimestamp(item.UpdatedAt))
	if err != nil {
		return fmt.Errorf("create project: %w", err)
	}
	return nil
}

func (r *ProjectRepository) Get(ctx context.Context, owner, id string) (project.Project, error) {
	return scanProject(r.db.QueryRowContext(ctx, `SELECT id,spec,version,created_at,updated_at FROM projects WHERE id=? AND owner_id=? AND deleted_at IS NULL`, id, owner))
}

func scanProject(row rowScanner) (project.Project, error) {
	var item project.Project
	var raw string
	var created, updated string
	err := row.Scan(&item.ID, &raw, &item.Version, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return item, project.ErrNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read project: %w", err)
	}
	if err = json.Unmarshal([]byte(raw), &item.Spec); err != nil {
		return item, fmt.Errorf("decode project: %w", err)
	}
	item.CreatedAt, item.UpdatedAt, err = workspaceTimes(created, updated)
	if err != nil {
		return item, err
	}
	return item, nil
}

func (r *ProjectRepository) List(ctx context.Context, owner, cursor string, limit int) (project.Page, error) {
	page := project.Page{Items: []project.Project{}}
	rows, err := r.db.QueryContext(ctx, `SELECT id,spec,version,created_at,updated_at FROM projects WHERE owner_id=? AND deleted_at IS NULL AND id>? ORDER BY id LIMIT ?`, owner, cursor, limit+1)
	if err != nil {
		return page, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanProject(rows)
		if err != nil {
			return page, err
		}
		if len(page.Items) == limit {
			page.Continue = page.Items[limit-1].ID
			break
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return page, fmt.Errorf("iterate projects: %w", err)
	}
	return page, nil
}

func (r *ProjectRepository) Update(ctx context.Context, owner string, item project.Project) error {
	raw, err := json.Marshal(item.Spec)
	if err != nil {
		return fmt.Errorf("encode project: %w", err)
	}
	result, err := r.db.ExecContext(ctx, `UPDATE projects SET spec=?,version=version+1,updated_at=? WHERE id=? AND owner_id=? AND version=? AND deleted_at IS NULL`, string(raw), formatTimestamp(item.UpdatedAt), item.ID, owner, item.Version)
	return projectWriteResult(result, err)
}

func (r *ProjectRepository) Delete(ctx context.Context, owner, id string, version int64) error {
	now := formatTimestamp(time.Now())
	result, err := r.db.ExecContext(ctx, `UPDATE projects SET deleted_at=?,updated_at=?,version=version+1 WHERE id=? AND owner_id=? AND version=? AND deleted_at IS NULL`, now, now, id, owner, version)
	return projectWriteResult(result, err)
}

func projectWriteResult(result sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("write workspace: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count workspace changes: %w", err)
	}
	if affected != 1 {
		return project.ErrConflict
	}
	return nil
}

// touchProject acquires the SQLite writer lock before reading or mutating scene membership.
func touchProject(ctx context.Context, tx *sql.Tx, owner, id string, version int64, now time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE projects SET version=version+1,updated_at=? WHERE id=? AND owner_id=? AND deleted_at IS NULL AND (?=0 OR version=?)`, formatTimestamp(now), id, owner, version, version)
	return projectWriteResult(result, err)
}

func workspaceTimes(created, updated string) (time.Time, time.Time, error) {
	start, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("parse workspace creation time: %w", err)
	}
	end, err := time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("parse workspace update time: %w", err)
	}
	return start, end, nil
}
