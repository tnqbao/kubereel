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

const assetColumns = `a.id,a.project_id,a.name,a.kind,a.content_type,a.size_bytes,a.sha256,a.media,a.storage_key,a.state,a.lease,a.created_at`
const ownedAssets = ` FROM project_assets a JOIN projects p ON p.id=a.project_id WHERE p.owner_id=? AND a.project_id=? AND a.state='READY'`

func scanAsset(row rowScanner) (project.Asset, error) {
	var item project.Asset
	var media, created string
	err := row.Scan(&item.ID, &item.ProjectID, &item.Name, &item.Kind, &item.ContentType, &item.SizeBytes, &item.SHA256, &media, &item.Key, &item.State, &item.Lease, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return item, project.ErrNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read project asset: %w", err)
	}
	if err = json.Unmarshal([]byte(media), &item.Media); err != nil {
		return item, fmt.Errorf("decode asset media metadata: %w", err)
	}
	item.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return item, fmt.Errorf("parse asset creation time: %w", err)
	}
	return item, nil
}

func (r *ProjectRepository) Asset(ctx context.Context, owner, projectID, id string) (project.Asset, error) {
	return scanAsset(r.db.QueryRowContext(ctx, `SELECT `+assetColumns+ownedAssets+` AND a.id=?`, owner, projectID, id))
}

func (r *ProjectRepository) Assets(ctx context.Context, owner, projectID, cursor string, limit int) (project.AssetPage, error) {
	page := project.AssetPage{Items: []project.Asset{}}
	rows, err := r.db.QueryContext(ctx, `SELECT `+assetColumns+ownedAssets+` AND a.id>? ORDER BY a.id LIMIT ?`, owner, projectID, cursor, limit+1)
	if err != nil {
		return page, fmt.Errorf("list project assets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanAsset(rows)
		if err != nil {
			return page, err
		}
		if len(page.Items) == limit {
			page.Continue = page.Items[limit-1].ID
			break
		}
		page.Items = append(page.Items, item)
	}
	if err = rows.Err(); err != nil {
		return page, fmt.Errorf("iterate project assets: %w", err)
	}
	return page, nil
}

func (r *ProjectRepository) ReserveAsset(ctx context.Context, owner string, item project.Asset, quota int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin asset reservation: %w", err)
	}
	defer tx.Rollback()
	if err = touchProject(ctx, tx, owner, item.ProjectID, 0, item.CreatedAt); err != nil {
		return err
	}
	var used, count int64
	if err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(size_bytes),0),count(*) FROM project_assets`).Scan(&used, &count); err != nil {
		return fmt.Errorf("read asset quota: %w", err)
	}
	if used > quota || item.SizeBytes > quota-used || count >= 10000 {
		return project.ErrQuota
	}
	media, err := json.Marshal(item.Media)
	if err != nil {
		return fmt.Errorf("encode asset media: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_assets(id,project_id,name,kind,content_type,size_bytes,sha256,media,storage_key,state,lease,created_at) VALUES(?,?,?,?,?,?,?,?,?,'UPLOADING',?,?)`, item.ID, item.ProjectID, item.Name, item.Kind, item.ContentType, item.SizeBytes, item.SHA256, string(media), item.Key, item.Lease, formatTimestamp(item.CreatedAt))
	if err != nil {
		return fmt.Errorf("reserve project asset: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit asset reservation: %w", err)
	}
	return nil
}

func (r *ProjectRepository) PublishAsset(ctx context.Context, item project.Asset) error {
	result, err := r.db.ExecContext(ctx, `UPDATE project_assets SET state='READY' WHERE id=? AND state='UPLOADING' AND lease=? AND EXISTS(SELECT 1 FROM projects p WHERE p.id=project_assets.project_id AND p.deleted_at IS NULL)`, item.ID, item.Lease)
	return projectWriteResult(result, err)
}

// BeginAssetDelete fences new scene references before removing any bytes.
func (r *ProjectRepository) BeginAssetDelete(ctx context.Context, owner, projectID, id, lease string) (project.Asset, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return project.Asset{}, fmt.Errorf("begin asset deletion: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE projects SET version=version+1,updated_at=? WHERE id=? AND owner_id=?`, formatTimestamp(time.Now()), projectID, owner)
	if err = projectWriteResult(result, err); err != nil {
		return project.Asset{}, err
	}
	item, err := scanAsset(tx.QueryRowContext(ctx, `SELECT `+assetColumns+ownedAssets+` AND a.id=?`, owner, projectID, id))
	if err != nil {
		return item, err
	}
	result, err = tx.ExecContext(ctx, `UPDATE project_assets SET state='DELETING',lease=? WHERE id=? AND state='READY' AND NOT EXISTS(SELECT 1 FROM scene_asset_refs WHERE asset_id=?)`, lease, id, id)
	if err = projectWriteResult(result, err); err != nil {
		return item, err
	}
	if err = tx.Commit(); err != nil {
		return item, fmt.Errorf("commit asset deletion: %w", err)
	}
	item.State, item.Lease = "DELETING", lease
	return item, nil
}

func (r *ProjectRepository) DiscardAsset(ctx context.Context, item project.Asset) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM project_assets WHERE id=? AND lease=? AND state IN ('UPLOADING','DELETING')`, item.ID, item.Lease)
	if err != nil {
		return fmt.Errorf("discard incomplete asset metadata: %w", err)
	}
	return nil
}

// RecoverableAssets pages incomplete transfers without buffering the catalog.
func (r *ProjectRepository) RecoverableAssets(ctx context.Context, cursor string) ([]project.Asset, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+assetColumns+` FROM project_assets a WHERE a.state IN ('UPLOADING','DELETING') AND a.id>? ORDER BY a.id LIMIT 50`, cursor)
	if err != nil {
		return nil, fmt.Errorf("list incomplete assets: %w", err)
	}
	defer rows.Close()
	items := []project.Asset{}
	for rows.Next() {
		item, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate incomplete assets: %w", err)
	}
	return items, nil
}

func (r *ProjectRepository) AssetProjectActive(ctx context.Context, projectID string) (bool, error) {
	var active bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE id=? AND deleted_at IS NULL)`, projectID).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("read asset project state: %w", err)
	}
	return active, nil
}

// ClaimAssetDiscard fences publication before deleting a pending upload's bytes.
func (r *ProjectRepository) ClaimAssetDiscard(ctx context.Context, item project.Asset) (bool, error) {
	if item.State != "UPLOADING" {
		return item.State == "DELETING", nil
	}
	result, err := r.db.ExecContext(ctx, `UPDATE project_assets SET state='DELETING' WHERE id=? AND lease=? AND state='UPLOADING'`, item.ID, item.Lease)
	if err != nil {
		return false, fmt.Errorf("fence incomplete asset: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count asset fence: %w", err)
	}
	return count == 1, nil
}

func (r *ProjectRepository) AssetProjectOwned(ctx context.Context, owner, projectID string) (bool, error) {
	var owned bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE id=? AND owner_id=?)`, projectID, owner).Scan(&owned)
	if err != nil {
		return false, fmt.Errorf("read asset project ownership: %w", err)
	}
	return owned, nil
}
