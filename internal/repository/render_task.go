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

type RenderTasks struct{ db *sql.DB }

func NewRenderTasks(db *sql.DB) *RenderTasks { return &RenderTasks{db: db} }

const renderTaskColumns = `t.id,t.project_id,t.scene_id,t.revision,t.execution_mode,t.state,t.created_at,t.updated_at,t.completed_at,t.output,t.error,t.max_attempts,t.started_at,a.error,a.id,a.number,a.state,a.spec,a.job_name,a.job_uid,a.pod_uid,a.node,a.progress,a.started_at,a.completed_at`
const renderTaskFrom = ` FROM render_tasks t JOIN render_attempts a ON a.id=t.current_attempt AND a.task_id=t.id`

func scanRenderTask(row rowScanner) (task.Task, error) {
	var item task.Task
	var created, updated, spec string
	var completed, output, failure, started, ended, firstStart, attemptError sql.NullString
	err := row.Scan(&item.ID, &item.ProjectID, &item.SceneID, &item.Revision, &item.ExecutionMode, &item.State, &created, &updated, &completed, &output, &failure, &item.MaxAttempts, &firstStart, &attemptError, &item.Attempt.ID, &item.Attempt.Number, &item.Attempt.State, &spec, &item.Attempt.JobName, &item.Attempt.JobUID, &item.Attempt.PodUID, &item.Attempt.Node, &item.Attempt.Progress, &started, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return item, project.ErrNotFound
	}
	if err != nil {
		return item, fmt.Errorf("read render task: %w", err)
	}
	if err = json.Unmarshal([]byte(spec), &item.Attempt.Spec); err != nil {
		return item, fmt.Errorf("decode render attempt snapshot: %w", err)
	}
	item.CreatedAt, item.UpdatedAt, err = workspaceTimes(created, updated)
	if err != nil {
		return item, err
	}
	for _, field := range []struct {
		raw    sql.NullString
		target **time.Time
	}{{completed, &item.CompletedAt}, {firstStart, &item.StartedAt}, {started, &item.Attempt.StartedAt}, {ended, &item.Attempt.CompletedAt}} {
		if !field.raw.Valid {
			continue
		}
		value, err := time.Parse(time.RFC3339Nano, field.raw.String)
		if err != nil {
			return item, fmt.Errorf("parse render timestamp: %w", err)
		}
		*field.target = &value
	}
	if err = decodeRenderJSON(output, &item.Output); err != nil {
		return item, err
	}
	if err = decodeRenderJSON(failure, &item.Error); err != nil {
		return item, err
	}
	if err = decodeRenderJSON(attemptError, &item.Attempt.Error); err != nil {
		return item, err
	}

	if item.Output != nil {
		item.Output.Key = item.Attempt.Spec.OutputKey
	}
	return item, nil
}

func (r *RenderTasks) Get(ctx context.Context, id string) (task.Task, error) {
	return scanRenderTask(r.db.QueryRowContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` WHERE t.id=?`, id))
}

func (r *RenderTasks) Owned(ctx context.Context, owner, id string) (task.Task, error) {
	return scanRenderTask(r.db.QueryRowContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` JOIN projects p ON p.id=t.project_id WHERE t.id=? AND p.owner_id=?`, id, owner))
}

func (r *RenderTasks) List(ctx context.Context, owner, projectID, cursor string, limit int) (task.Page, error) {
	page := task.Page{Items: []task.Task{}}
	if limit < 1 || limit > 100 || (cursor != "" && !project.ValidID(cursor)) {
		return page, project.ErrInvalid
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` JOIN projects p ON p.id=t.project_id WHERE p.owner_id=? AND (?='' OR t.project_id=?) AND t.id>? ORDER BY t.id LIMIT ?`, owner, projectID, projectID, cursor, limit+1)
	if err != nil {
		return page, fmt.Errorf("list render tasks: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanRenderTask(rows)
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
		return page, fmt.Errorf("iterate render tasks: %w", err)
	}
	return page, nil
}

// CreateDraft pins a current scene revision and verifies all snapshot inputs against
// its owned READY asset records while holding the SQLite writer lock.
func (r *RenderTasks) CreateDraft(ctx context.Context, owner string, item task.Task) error {
	return r.create(ctx, owner, item, task.Draft)
}

// Enqueue atomically persists a fully validated task and its QUEUED attempt.
func (r *RenderTasks) Enqueue(ctx context.Context, owner string, item task.Task) error {
	return r.create(ctx, owner, item, task.Queued)
}

func (r *RenderTasks) create(ctx context.Context, owner string, item task.Task, state task.State) error {
	if item.MaxAttempts == 0 {
		item.MaxAttempts = 3
	}
	if err := task.ValidateIdentity(item); err != nil {
		return err
	}
	raw, err := json.Marshal(item.Attempt.Spec)
	if err != nil {
		return fmt.Errorf("encode render snapshot: %w", err)
	}
	canonical, err := renderer.DecodeTask(raw)
	if err != nil {
		return err
	}
	raw, err = json.Marshal(canonical)
	if err != nil {
		return fmt.Errorf("encode canonical snapshot: %w", err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin render task creation: %w", err)
	}
	defer tx.Rollback()
	if err = touchProject(ctx, tx, owner, item.ProjectID, 0, item.CreatedAt); err != nil {
		return err
	}
	var sceneRaw string
	err = tx.QueryRowContext(ctx, `SELECT r.spec FROM scenes s JOIN scene_revisions r ON r.scene_id=s.id AND r.revision=s.revision WHERE s.id=? AND s.project_id=? AND s.revision=? AND s.deleted_at IS NULL`, item.SceneID, item.ProjectID, item.Revision).Scan(&sceneRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return project.ErrConflict
	}
	if err != nil {
		return fmt.Errorf("read rendering scene snapshot: %w", err)
	}
	var scene project.SceneSpec
	if err = json.Unmarshal([]byte(sceneRaw), &scene); err != nil {
		return fmt.Errorf("decode rendering scene: %w", err)
	}
	request := canonical.Request
	if request.Width != scene.Settings.Width || request.Height != scene.Settings.Height || request.FPS != scene.Settings.FPS || request.AspectRatio != "" || request.StartSeconds != scene.StartSeconds || request.DurationSeconds != scene.DurationSeconds {
		return fmt.Errorf("%w: render settings differ from scene revision", project.ErrInvalid)
	}
	for _, input := range canonical.Inputs {
		var matched bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_assets a JOIN scene_asset_refs r ON r.asset_id=a.id AND r.project_id=a.project_id WHERE r.scene_id=? AND r.revision=? AND a.project_id=? AND a.storage_key=? AND a.size_bytes=? AND a.sha256=? AND a.state='READY')`, item.SceneID, item.Revision, item.ProjectID, input.Key, input.SizeBytes, input.SHA256).Scan(&matched)
		if err != nil {
			return fmt.Errorf("validate render input snapshot: %w", err)
		}
		if !matched {
			return fmt.Errorf("%w: input is not a current owned scene asset", project.ErrInvalid)
		}
	}
	var active bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM render_tasks WHERE scene_id=? AND revision=?)`, item.SceneID, item.Revision).Scan(&active); err != nil {
		return fmt.Errorf("check active scene rendering: %w", err)
	}
	if active {
		return project.ErrConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO render_tasks(id,project_id,scene_id,revision,execution_mode,state,current_attempt,max_attempts,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, item.ID, item.ProjectID, item.SceneID, item.Revision, item.ExecutionMode, state, item.Attempt.ID, item.MaxAttempts, formatTimestamp(item.CreatedAt), formatTimestamp(item.UpdatedAt))
	if err != nil {
		return fmt.Errorf("create render task: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO render_attempts(id,task_id,number,state,spec) VALUES(?,?,1,?,?)`, item.Attempt.ID, item.ID, state, string(raw))
	if err != nil {
		return fmt.Errorf("create render attempt: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit render task: %w", err)
	}
	return nil
}

func (r *RenderTasks) Transition(ctx context.Context, id, attempt string, from, to task.State, failure *task.Failure) error {
	if to == task.Uploading {
		return project.ErrConflict
	}
	if !task.CanTransition(from, to, "standalone") && !task.CanTransition(from, to, "kubernetes") {
		return project.ErrConflict
	}
	if failure != nil && (to != task.Failed || failure.Code == "" || len(failure.Code) > 64 || len(failure.Message) > 2048) {
		return project.ErrInvalid
	}
	if to == task.Failed && failure == nil {
		return project.ErrInvalid
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin render transition: %w", err)
	}
	defer tx.Rollback()
	// Write before reading to serialize concurrent claim/cancel/publication.
	result, err := tx.ExecContext(ctx, `UPDATE render_tasks SET updated_at=updated_at WHERE id=? AND current_attempt=? AND state=?`, id, attempt, from)
	if err = projectWriteResult(result, err); err != nil {
		return err
	}
	item, err := scanRenderTask(tx.QueryRowContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` WHERE t.id=?`, id))
	if err != nil {
		return err
	}
	if !task.CanTransition(from, to, item.ExecutionMode) {
		return project.ErrConflict
	}
	if to == task.Scheduled && (item.Attempt.PodUID == "" || item.Attempt.Node == "") {
		return project.ErrConflict
	}
	rawError, err := encodeRenderFailure(failure)
	if err != nil {
		return err
	}
	now := formatTimestamp(time.Now().UTC())
	var terminal, started any
	if to.Terminal() {
		terminal = now
	}
	if to == task.Running {
		started = now
	}
	_, err = tx.ExecContext(ctx, `UPDATE render_tasks SET state=?,updated_at=?,completed_at=?,error=?,started_at=coalesce(started_at,?) WHERE id=?`, to, now, terminal, rawError, started, id)
	if err != nil {
		return fmt.Errorf("update render task state: %w", err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE render_attempts SET state=?,started_at=coalesce(started_at,?),completed_at=?,error=? WHERE id=?`, to, started, terminal, rawError, attempt)
	if err != nil {
		return fmt.Errorf("update render attempt state: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit render transition: %w", err)
	}
	return nil
}

// Assignment records verified infrastructure identity, never inferring scheduling
// solely from Job creation. A different Job/Pod cannot replace an existing identity.
func (r *RenderTasks) Assign(ctx context.Context, id, attempt string, assignment task.Assignment) error {
	if assignment.JobName == "" || assignment.JobUID == "" || len(assignment.JobName) > 253 || len(assignment.JobUID) > 128 || len(assignment.PodUID) > 128 || len(assignment.Node) > 253 || (assignment.PodUID == "") != (assignment.Node == "") {
		return project.ErrInvalid
	}
	result, err := r.db.ExecContext(ctx, `UPDATE render_attempts SET job_name=?,job_uid=?,pod_uid=?,node=? WHERE id=? AND task_id=? AND state IN ('QUEUED','SCHEDULED','RUNNING') AND (job_uid='' OR job_uid=?) AND (job_name='' OR job_name=?) AND (pod_uid='' OR pod_uid=?) AND (node='' OR node=?) AND EXISTS(SELECT 1 FROM render_tasks WHERE id=? AND current_attempt=? AND execution_mode='kubernetes' AND state=render_attempts.state)`, assignment.JobName, assignment.JobUID, assignment.PodUID, assignment.Node, attempt, id, assignment.JobUID, assignment.JobName, assignment.PodUID, assignment.Node, id, attempt)
	return projectWriteResult(result, err)
}

func decodeRenderJSON(raw sql.NullString, target any) error {
	if !raw.Valid {
		return nil
	}
	if err := json.Unmarshal([]byte(raw.String), target); err != nil {
		return fmt.Errorf("decode render metadata: %w", err)
	}
	return nil
}

func encodeRenderFailure(failure *task.Failure) (any, error) {
	if failure == nil {
		return nil, nil
	}
	raw, err := json.Marshal(failure)
	if err != nil {
		return nil, fmt.Errorf("encode render failure: %w", err)
	}
	return string(raw), nil
}

// NewAttempt persists retry intent with a new immutable identity. Scheduling and
// retry policy are separate concerns; this method enforces the durable attempt cap.
func (r *RenderTasks) NewAttempt(ctx context.Context, id, previous, next string) error {
	if !project.ValidID(next) || next == previous {
		return project.ErrInvalid
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin render retry: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE render_tasks SET updated_at=updated_at WHERE id=? AND current_attempt=? AND state='FAILED'`, id, previous)
	if err = projectWriteResult(result, err); err != nil {
		return err
	}
	item, err := scanRenderTask(tx.QueryRowContext(ctx, `SELECT `+renderTaskColumns+renderTaskFrom+` WHERE t.id=?`, id))
	if err != nil {
		return err
	}
	if item.Attempt.Number >= item.MaxAttempts {
		return project.ErrConflict
	}
	spec := item.Attempt.Spec
	spec.AttemptID = next
	spec.OutputKey = task.OutputKey(item.ProjectID, item.SceneID, item.Revision, id, next)
	raw, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("encode retry snapshot: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO render_attempts(id,task_id,number,state,spec) VALUES(?,?,?,'RETRYING',?)`, next, id, item.Attempt.Number+1, string(raw))
	if err != nil {
		return fmt.Errorf("create retry attempt: %w", err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE render_tasks SET current_attempt=?,state='RETRYING',completed_at=NULL,error=NULL,updated_at=? WHERE id=?`, next, formatTimestamp(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("record render retry: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit render retry: %w", err)
	}
	return nil
}
