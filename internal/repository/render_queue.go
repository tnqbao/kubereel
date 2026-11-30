package repository

import (
	"context"
	"fmt"

	"github.com/tnqbao/kubereel/internal/task"
)

// NextQueued returns one eligible task. Claiming still requires a state CAS, so
// concurrent workers can safely observe the same candidate.
func (r *RenderTasks) NextQueued(ctx context.Context, mode string) (task.Task, error) {
	return scanRenderTask(r.db.QueryRowContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` WHERE t.execution_mode=? AND t.state='QUEUED' ORDER BY t.created_at,t.id LIMIT 1`, mode))
}

func (r *RenderTasks) Unfinished(ctx context.Context, mode, cursor string) ([]task.Task, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` WHERE t.execution_mode=? AND t.state NOT IN ('COMPLETED','FAILED','CANCELLED') AND t.id>? ORDER BY t.id LIMIT 50`, mode, cursor)
	if err != nil {
		return nil, fmt.Errorf("list unfinished rendering: %w", err)
	}
	defer rows.Close()
	items := []task.Task{}
	for rows.Next() {
		item, err := scanRenderTask(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate unfinished rendering: %w", err)
	}
	return items, nil
}

func (r *RenderTasks) SceneRendered(ctx context.Context, scene string, revision int64) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM render_tasks WHERE scene_id=? AND revision=?)`, scene, revision).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check scene rendering history: %w", err)
	}
	return exists, nil
}
