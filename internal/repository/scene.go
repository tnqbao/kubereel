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

const sceneColumns = `s.id,s.project_id,s.position,s.revision,r.spec,s.created_at,s.updated_at`
const sceneFrom = ` FROM scenes s JOIN projects p ON p.id=s.project_id JOIN scene_revisions r ON r.scene_id=s.id AND r.revision=s.revision WHERE p.owner_id=? AND p.deleted_at IS NULL AND s.project_id=? AND s.deleted_at IS NULL`

func (r *ProjectRepository) Scene(ctx context.Context, owner, projectID, id string) (project.Scene, error) {
	return scanScene(r.db.QueryRowContext(ctx, `SELECT `+sceneColumns+sceneFrom+` AND s.id=?`, owner, projectID, id))
}

func scanScene(row rowScanner) (project.Scene, error) {
	var item project.Scene
	var raw, created, updated string
	err := row.Scan(&item.ID, &item.ProjectID, &item.Position, &item.Revision, &raw, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return item, project.ErrNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read scene: %w", err)
	}
	if err = json.Unmarshal([]byte(raw), &item.Spec); err != nil {
		return item, fmt.Errorf("decode scene: %w", err)
	}
	item.CreatedAt, item.UpdatedAt, err = workspaceTimes(created, updated)
	return item, err
}

func (r *ProjectRepository) Scenes(ctx context.Context, owner, projectID string) ([]project.Scene, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+sceneColumns+sceneFrom+` ORDER BY s.position`, owner, projectID)
	if err != nil {
		return nil, fmt.Errorf("list scenes: %w", err)
	}
	defer rows.Close()
	items := []project.Scene{}
	for rows.Next() {
		item, err := scanScene(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scenes: %w", err)
	}
	return items, nil
}

func (r *ProjectRepository) CreateScene(ctx context.Context, owner string, version int64, item project.Scene) (project.Scene, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return item, fmt.Errorf("begin scene creation: %w", err)
	}
	defer tx.Rollback()
	if err = touchProject(ctx, tx, owner, item.ProjectID, version, item.CreatedAt); err != nil {
		return item, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM scenes WHERE project_id=? AND deleted_at IS NULL`, item.ProjectID).Scan(&item.Position); err != nil {
		return item, fmt.Errorf("count scenes: %w", err)
	}
	if item.Position >= project.MaxScenes {
		return item, fmt.Errorf("%w: project scene limit reached", project.ErrInvalid)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO scenes(id,project_id,position,revision,created_at,updated_at) VALUES(?,?,?,1,?,?)`, item.ID, item.ProjectID, item.Position, formatTimestamp(item.CreatedAt), formatTimestamp(item.UpdatedAt))
	if err != nil {
		return item, fmt.Errorf("create scene: %w", err)
	}
	if err = insertSceneRevision(ctx, tx, item); err != nil {
		return item, err
	}
	if err = tx.Commit(); err != nil {
		return item, fmt.Errorf("commit scene creation: %w", err)
	}
	return item, nil
}

func insertSceneRevision(ctx context.Context, tx *sql.Tx, item project.Scene) error {
	raw, err := json.Marshal(item.Spec)
	if err != nil {
		return fmt.Errorf("encode scene revision: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO scene_revisions(scene_id,project_id,revision,spec,created_at) VALUES(?,?,?,?,?)`, item.ID, item.ProjectID, item.Revision, string(raw), formatTimestamp(item.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert scene revision: %w", err)
	}
	for _, id := range item.Spec.AssetIDs {
		var exists bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_assets WHERE id=? AND project_id=? AND state='READY')`, id, item.ProjectID).Scan(&exists); err != nil {
			return fmt.Errorf("check project asset: %w", err)
		}
		if !exists {
			return fmt.Errorf("%w: asset does not belong to this project", project.ErrInvalid)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO scene_asset_refs(scene_id,project_id,revision,asset_id) VALUES(?,?,?,?)`, item.ID, item.ProjectID, item.Revision, id)
		if err != nil {
			return fmt.Errorf("reference scene asset: %w", err)
		}
	}
	return nil
}

func (r *ProjectRepository) UpdateScene(ctx context.Context, owner string, item project.Scene) (project.Scene, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return item, fmt.Errorf("begin scene update: %w", err)
	}
	defer tx.Rollback()
	if err = touchProject(ctx, tx, owner, item.ProjectID, 0, item.UpdatedAt); err != nil {
		return item, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE scenes SET revision=revision+1,updated_at=? WHERE id=? AND project_id=? AND revision=? AND deleted_at IS NULL`, formatTimestamp(item.UpdatedAt), item.ID, item.ProjectID, item.Revision)
	if err = projectWriteResult(result, err); err != nil {
		return item, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT position FROM scenes WHERE id=? AND project_id=?`, item.ID, item.ProjectID).Scan(&item.Position); err != nil {
		return item, fmt.Errorf("read updated scene position: %w", err)
	}
	item.Revision++
	if err = insertSceneRevision(ctx, tx, item); err != nil {
		return item, err
	}
	if err = tx.Commit(); err != nil {
		return item, fmt.Errorf("commit scene update: %w", err)
	}
	return item, nil
}

// Reorder changes every active position in one transaction, guarded by project version.
func (r *ProjectRepository) Reorder(ctx context.Context, owner, projectID string, version int64, ids []string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin scene ordering: %w", err)
	}
	defer tx.Rollback()
	if err = touchProject(ctx, tx, owner, projectID, version, time.Now()); err != nil {
		return err
	}
	current, err := sceneIDs(ctx, tx, projectID)
	if err != nil {
		return err
	}
	if len(current) != len(ids) {
		return fmt.Errorf("%w: order must include every active scene exactly once", project.ErrInvalid)
	}
	known := make(map[string]bool, len(current))
	for _, id := range current {
		known[id] = true
	}
	for _, id := range ids {
		if !known[id] {
			return fmt.Errorf("%w: unknown or repeated scene in order", project.ErrInvalid)
		}
		delete(known, id)
	}
	if err = writeSceneOrder(ctx, tx, projectID, ids); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit scene ordering: %w", err)
	}
	return nil
}

func sceneIDs(ctx context.Context, tx *sql.Tx, projectID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM scenes WHERE project_id=? AND deleted_at IS NULL ORDER BY position`, projectID)
	if err != nil {
		return nil, fmt.Errorf("read scene order: %w", err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read scene ID: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scene ordering: %w", err)
	}
	return ids, nil
}

func writeSceneOrder(ctx context.Context, tx *sql.Tx, projectID string, ids []string) error {
	// Move active positions beyond the bounded scene range so swaps preserve uniqueness.
	_, err := tx.ExecContext(ctx, `UPDATE scenes SET position=position+? WHERE project_id=? AND deleted_at IS NULL`, project.MaxScenes, projectID)
	if err != nil {
		return fmt.Errorf("reserve scene positions: %w", err)
	}
	for position, id := range ids {
		result, err := tx.ExecContext(ctx, `UPDATE scenes SET position=? WHERE id=? AND project_id=? AND deleted_at IS NULL`, position, id, projectID)
		if err = projectWriteResult(result, err); err != nil {
			return err
		}
	}
	return nil
}

func (r *ProjectRepository) DeleteScene(ctx context.Context, owner, projectID, id string, revision int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin scene archive: %w", err)
	}
	defer tx.Rollback()
	now := time.Now()
	if err = touchProject(ctx, tx, owner, projectID, 0, now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE scenes SET deleted_at=?,updated_at=? WHERE id=? AND project_id=? AND revision=? AND deleted_at IS NULL`, formatTimestamp(now), formatTimestamp(now), id, projectID, revision)
	if err = projectWriteResult(result, err); err != nil {
		return err
	}
	ids, err := sceneIDs(ctx, tx, projectID)
	if err != nil {
		return err
	}
	if err = writeSceneOrder(ctx, tx, projectID, ids); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit scene archive: %w", err)
	}
	return nil
}

func (r *ProjectRepository) Revision(ctx context.Context, owner, projectID, id string, revision int64) (project.Revision, error) {
	var item project.Revision
	var raw, created string
	err := r.db.QueryRowContext(ctx, `SELECT r.revision,r.spec,r.created_at FROM scene_revisions r JOIN projects p ON p.id=r.project_id WHERE p.owner_id=? AND p.deleted_at IS NULL AND r.project_id=? AND r.scene_id=? AND r.revision=?`, owner, projectID, id, revision).Scan(&item.Revision, &raw, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return item, project.ErrNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read scene revision: %w", err)
	}
	if err = json.Unmarshal([]byte(raw), &item.Spec); err != nil {
		return item, fmt.Errorf("decode scene revision: %w", err)
	}
	item.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return item, fmt.Errorf("parse scene revision time: %w", err)
	}
	return item, nil
}
