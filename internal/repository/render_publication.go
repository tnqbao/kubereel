package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/task"
)

type RenderPublication struct {
	TaskID, AttemptID, State string
	Artifact                 task.Artifact
}

func scanPublication(row rowScanner) (RenderPublication, error) {
	var item RenderPublication
	var raw string
	err := row.Scan(&item.TaskID, &item.AttemptID, &item.State, &item.Artifact.Key, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return item, project.ErrNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read render publication: %w", err)
	}
	key := item.Artifact.Key
	if err = json.Unmarshal([]byte(raw), &item.Artifact); err != nil {
		return item, fmt.Errorf("decode render publication: %w", err)
	}
	item.Artifact.Key = key
	return item, nil
}

func (r *RenderTasks) PreparePublication(ctx context.Context, id, attempt string, artifact task.Artifact) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin render publication: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE render_tasks SET updated_at=updated_at WHERE id=? AND current_attempt=? AND state IN ('RUNNING','UPLOADING','COMPLETED')`, id, attempt)
	if err = projectWriteResult(result, err); err != nil {
		return err
	}
	item, err := scanRenderTask(tx.QueryRowContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` WHERE t.id=?`, id))
	if err != nil {
		return err
	}
	if artifact.Key != item.Attempt.Spec.OutputKey || artifact.SizeBytes < 1 || artifact.SizeBytes >= item.Attempt.Spec.Limits.OutputBytes {
		return project.ErrInvalid
	}
	previous, err := scanPublication(tx.QueryRowContext(ctx, `SELECT a.task_id,p.attempt_id,p.state,p.storage_key,p.artifact FROM render_publications p JOIN render_attempts a ON a.id=p.attempt_id WHERE p.attempt_id=?`, attempt))
	if err == nil && (previous.Artifact.Key != artifact.Key || previous.Artifact.SHA256 != artifact.SHA256 || previous.Artifact.SizeBytes != artifact.SizeBytes) {
		return project.ErrConflict
	}
	if err == nil && previous.State == "DELETING" {
		return project.ErrConflict
	}
	if err == nil {
		return tx.Commit()
	}
	if !errors.Is(err, project.ErrNotFound) {
		return err
	}
	if item.State != task.Running {
		return project.ErrConflict
	}
	raw, err := json.Marshal(artifact)
	if err != nil {
		return fmt.Errorf("encode render artifact: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO render_publications(attempt_id,artifact,storage_key,state) VALUES(?,?,?,'PENDING')`, attempt, string(raw), artifact.Key)
	if err != nil {
		return fmt.Errorf("record render publication intent: %w", err)
	}
	now := formatTimestamp(time.Now().UTC())
	if _, err = tx.ExecContext(ctx, `UPDATE render_tasks SET state='UPLOADING',updated_at=? WHERE id=?`, now, id); err != nil {
		return fmt.Errorf("record uploading task: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE render_attempts SET state='UPLOADING' WHERE id=?`, attempt); err != nil {
		return fmt.Errorf("record uploading attempt: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit render publication intent: %w", err)
	}
	return nil
}

// FinishPublication is called only after the publication service has verified
// persisted bytes. No Job observation can call a completion transition directly.
func (r *RenderTasks) FinishPublication(ctx context.Context, id, attempt string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin render completion: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE render_tasks SET updated_at=updated_at WHERE id=? AND current_attempt=? AND state IN ('UPLOADING','COMPLETED')`, id, attempt)
	if err = projectWriteResult(result, err); err != nil {
		return err
	}
	publication, err := scanPublication(tx.QueryRowContext(ctx, `SELECT a.task_id,p.attempt_id,p.state,p.storage_key,p.artifact FROM render_publications p JOIN render_attempts a ON a.id=p.attempt_id WHERE p.attempt_id=? AND a.task_id=?`, attempt, id))
	if err != nil {
		return err
	}
	if publication.State == "READY" {
		return tx.Commit()
	}
	if publication.State != "PENDING" {
		return project.ErrConflict
	}
	raw, err := json.Marshal(publication.Artifact)
	if err != nil {
		return fmt.Errorf("encode completed artifact: %w", err)
	}
	now := formatTimestamp(time.Now().UTC())
	if _, err = tx.ExecContext(ctx, `UPDATE render_tasks SET state='COMPLETED',updated_at=?,completed_at=?,output=?,error=NULL WHERE id=?`, now, now, string(raw), id); err != nil {
		return fmt.Errorf("complete render task: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE render_attempts SET state='COMPLETED',completed_at=?,progress=100,error=NULL WHERE id=?`, now, attempt); err != nil {
		return fmt.Errorf("complete render attempt: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE render_publications SET state='READY' WHERE attempt_id=?`, attempt); err != nil {
		return fmt.Errorf("publish render metadata: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit render completion: %w", err)
	}
	return nil
}

func (r *RenderTasks) Publications(ctx context.Context, cursor string) ([]RenderPublication, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT a.task_id,p.attempt_id,p.state,p.storage_key,p.artifact FROM render_publications p JOIN render_attempts a ON a.id=p.attempt_id WHERE p.state IN ('PENDING','DELETING') AND p.attempt_id>? ORDER BY p.attempt_id LIMIT 50`, cursor)
	if err != nil {
		return nil, fmt.Errorf("list pending render publications: %w", err)
	}
	defer rows.Close()
	items := []RenderPublication{}
	for rows.Next() {
		item, err := scanPublication(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate render publications: %w", err)
	}
	return items, nil
}

// FencePublication prevents a stale cleanup snapshot from deleting READY output.
func (r *RenderTasks) FencePublication(ctx context.Context, item RenderPublication) (bool, error) {
	result, err := r.db.ExecContext(ctx, `UPDATE render_publications SET state='DELETING' WHERE attempt_id=? AND state IN ('PENDING','DELETING') AND NOT EXISTS(SELECT 1 FROM render_tasks t WHERE t.current_attempt=? AND t.state IN ('UPLOADING','COMPLETED'))`, item.AttemptID, item.AttemptID)
	if err != nil {
		return false, fmt.Errorf("fence incomplete render publication: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count render publication fence: %w", err)
	}
	return count == 1, nil
}

func (r *RenderTasks) DiscardPublication(ctx context.Context, attempt string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM render_publications WHERE attempt_id=? AND state='DELETING'`, attempt)
	if err != nil {
		return fmt.Errorf("discard render publication: %w", err)
	}
	return nil
}

func (r *RenderTasks) InputMedia(ctx context.Context, item task.Task) ([]renderer.MediaInfo, error) {
	sources := make([]renderer.MediaInfo, 0, len(item.Attempt.Spec.Request.Inputs))
	for _, key := range item.Attempt.Spec.Request.Inputs {
		var raw string
		err := r.db.QueryRowContext(ctx, `SELECT media FROM project_assets WHERE project_id=? AND storage_key=? AND state='READY'`, item.ProjectID, key).Scan(&raw)
		if err != nil {
			return nil, fmt.Errorf("read render input metadata: %w", err)
		}
		var media renderer.MediaInfo
		if err = json.Unmarshal([]byte(raw), &media); err != nil {
			return nil, fmt.Errorf("decode render input metadata: %w", err)
		}
		sources = append(sources, media)
	}
	return sources, nil
}
