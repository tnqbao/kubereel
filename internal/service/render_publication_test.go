package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/task"
)

type renderFixture struct {
	*assetFixture
	db        *sql.DB
	tasks     *repository.RenderTasks
	publisher *RenderPublications
	item      task.Task
	output    []byte
}

func newRenderFixture(t *testing.T, mode string) *renderFixture {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg required")
	}
	assets := newAssetFixture(t, 10<<20)
	ctx := context.Background()
	input, err := assets.assets.Upload(ctx, assets.owner, assets.projectID, "source.png", "", bytes.NewReader(sourcePNG(t)))
	if err != nil {
		t.Fatal(err)
	}
	parent, err := assets.projects.Get(ctx, assets.owner, assets.projectID)
	if err != nil {
		t.Fatal(err)
	}
	scene, err := assets.projects.CreateScene(ctx, assets.owner, assets.projectID, parent.Version, project.SceneSpec{Name: "Render", AssetIDs: []string{input.ID}, Settings: project.Settings{Width: 64, Height: 64, FPS: 24, AspectRatio: "1:1"}, DurationSeconds: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(ctx, filepath.Join(assets.root, "kubereel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	tasks := repository.NewRenderTasks(db)
	id, err := workspaceID()
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workspaceID()
	if err != nil {
		t.Fatal(err)
	}
	req := renderer.Request{Operation: renderer.OpRenderMP4, Inputs: []string{input.Key}, Width: 64, Height: 64, FPS: 24, DurationSeconds: 0.5}
	spec := renderer.TaskSpec{Version: 1, TaskID: id, AttemptID: attempt, Request: req, Inputs: []renderer.TaskInput{{Key: input.Key, SizeBytes: input.SizeBytes, SHA256: input.SHA256}}, OutputKey: task.OutputKey(parent.ID, scene.ID, scene.Revision, id, attempt)}
	now := time.Now().UTC()
	item := task.Task{ID: id, ProjectID: parent.ID, SceneID: scene.ID, Revision: scene.Revision, ExecutionMode: mode, State: task.Draft, Attempt: task.Attempt{ID: attempt, Number: 1, State: task.Draft, Spec: spec}, CreatedAt: now, UpdatedAt: now}
	if err = tasks.CreateDraft(ctx, assets.owner, item); err != nil {
		t.Fatal(err)
	}
	pub, err := NewRenderPublications(ctx, tasks, assets.store, filepath.Join(assets.root, "temporary"), 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &renderFixture{assetFixture: assets, db: db, tasks: tasks, publisher: pub, item: item}
	t.Cleanup(func() { fixture.publisher.Close() })
	if err = renderer.New().Render(ctx, assets.store, req, "fixture-output.mp4"); err != nil {
		t.Fatal(err)
	}
	object, err := assets.store.Open(ctx, "fixture-output.mp4")
	if err != nil {
		t.Fatal(err)
	}
	fixture.output, err = io.ReadAll(io.LimitReader(object, 2<<20))
	object.Close()
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func (f *renderFixture) running(t *testing.T) {
	t.Helper()
	f.transition(t, task.Draft, task.Queued)
	if f.item.ExecutionMode == "standalone" {
		f.transition(t, task.Queued, task.Running)
		return
	}
	if err := f.tasks.Assign(context.Background(), f.item.ID, f.item.Attempt.ID, task.Assignment{JobName: "render-job", JobUID: "job-uid", PodUID: "pod-uid", Node: "node-a"}); err != nil {
		t.Fatal(err)
	}
	f.transition(t, task.Queued, task.Scheduled)
	f.transition(t, task.Scheduled, task.Running)
}

func (f *renderFixture) transition(t *testing.T, from, to task.State) {
	t.Helper()
	if err := f.tasks.Transition(context.Background(), f.item.ID, f.item.Attempt.ID, from, to, nil); err != nil {
		t.Fatal(err)
	}
}

func TestDurableRenderTransitionsOwnershipAndPublication(t *testing.T) {
	f := newRenderFixture(t, "standalone")
	ctx := context.Background()
	got, err := f.tasks.Get(ctx, f.item.ID)
	if err != nil || got.State != task.Draft || got.Attempt.Spec.Limits.TimeoutSeconds != 1800 {
		t.Fatalf("draft=%+v error=%v", got, err)
	}
	if _, err = f.tasks.Owned(ctx, "foreign-owner", got.ID); !errors.Is(err, project.ErrNotFound) {
		t.Fatal("foreign owner accessed task")
	}
	if err = f.tasks.Transition(ctx, got.ID, got.Attempt.ID, task.Draft, task.Running, nil); !errors.Is(err, project.ErrConflict) {
		t.Fatal("draft started without queue")
	}
	if err = f.tasks.CreateDraft(ctx, f.owner, f.item); !errors.Is(err, project.ErrConflict) {
		t.Fatalf("duplicate active render: %v", err)
	}
	f.running(t)
	if err = f.tasks.Transition(ctx, got.ID, got.Attempt.ID, task.Running, task.Completed, nil); !errors.Is(err, project.ErrConflict) {
		t.Fatal("Job success completed an unpublished task")
	}
	if err = f.tasks.Transition(ctx, got.ID, strings.Repeat("f", 32), task.Running, task.Failed, &task.Failure{Code: "failed", Message: "stale"}); !errors.Is(err, project.ErrConflict) {
		t.Fatal("stale attempt changed task")
	}
	if _, err = f.publisher.Publish(ctx, got.ID, got.Attempt.ID, strings.NewReader("invalid media")); err == nil {
		t.Fatal("invalid output published")
	}
	current, err := f.tasks.Get(ctx, got.ID)
	if err != nil || current.State != task.Running || current.Output != nil {
		t.Fatalf("invalid upload changed task: %+v %v", current, err)
	}
	artifact, err := f.publisher.Publish(ctx, got.ID, got.Attempt.ID, bytes.NewReader(f.output))
	if err != nil {
		t.Fatal(err)
	}
	current, err = f.tasks.Owned(ctx, f.owner, got.ID)
	if err != nil || current.State != task.Completed || current.Output == nil || current.Output.SHA256 != artifact.SHA256 || current.Attempt.Progress != 100 || current.StartedAt == nil || current.CompletedAt == nil || current.Attempt.CompletedAt == nil {
		t.Fatalf("completed=%+v error=%v", current, err)
	}
	duplicate, err := f.publisher.Publish(ctx, got.ID, got.Attempt.ID, bytes.NewReader(f.output))
	if err != nil || duplicate.SHA256 != artifact.SHA256 {
		t.Fatalf("idempotent publication: %+v %v", duplicate, err)
	}
	if err = f.tasks.Transition(ctx, got.ID, got.Attempt.ID, task.Completed, task.Cancelled, nil); !errors.Is(err, project.ErrConflict) {
		t.Fatal("terminal state reversed")
	}
	page, err := f.tasks.List(ctx, f.owner, f.projectID, "", 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != got.ID {
		t.Fatalf("page=%+v error=%v", page, err)
	}
	if _, err = f.db.Exec(`UPDATE render_attempts SET spec='{}' WHERE id=?`, got.Attempt.ID); err == nil {
		t.Fatal("attempt snapshot was mutable")
	}
	if _, err = f.db.Exec(`UPDATE render_tasks SET revision=revision+1 WHERE id=?`, got.ID); err == nil {
		t.Fatal("task revision was mutable")
	}
	// Existing scene edits cannot mutate an in-flight or completed snapshot.
	scene, err := f.projects.Scene(ctx, f.owner, f.projectID, f.item.SceneID)
	if err != nil {
		t.Fatal(err)
	}
	scene.Spec.Name = "Next revision"
	if _, err = f.projects.UpdateScene(ctx, f.owner, f.projectID, scene.ID, scene.Revision, scene.Spec); err != nil {
		t.Fatal(err)
	}
	current, err = f.tasks.Get(ctx, got.ID)
	if err != nil || current.Revision != 1 || current.Attempt.Spec.Request.DurationSeconds != 0.5 {
		t.Fatal("snapshot followed mutable scene")
	}
}

func TestRenderPublicationRestartRecoveryAndFencing(t *testing.T) {
	for _, mode := range []string{"published", "missing", "corrupt", "cancelled", "already-ready"} {
		t.Run(mode, func(t *testing.T) {
			f := newRenderFixture(t, "standalone")
			f.running(t)
			ctx := context.Background()
			f.publisher.store = failAssetPut{Store: f.store, after: mode != "missing"}
			if _, err := f.publisher.Publish(ctx, f.item.ID, f.item.Attempt.ID, bytes.NewReader(f.output)); err == nil {
				t.Fatal("interrupted upload succeeded")
			}
			current, err := f.tasks.Get(ctx, f.item.ID)
			if err != nil || current.State != task.Uploading || current.Output != nil {
				t.Fatalf("interrupted task=%+v error=%v", current, err)
			}
			pending, err := f.tasks.Publications(ctx, "")
			if err != nil || len(pending) != 1 {
				t.Fatalf("pending=%v error=%v", pending, err)
			}
			switch mode {
			case "corrupt":
				err = f.store.Put(ctx, f.item.Attempt.Spec.OutputKey, strings.NewReader("corrupt"))
			case "cancelled":
				err = f.tasks.Transition(ctx, f.item.ID, f.item.Attempt.ID, task.Uploading, task.Cancelled, nil)
			case "already-ready":
				err = f.tasks.FinishPublication(ctx, f.item.ID, f.item.Attempt.ID)
			}
			if err != nil {
				t.Fatal(err)
			}

			if err = f.publisher.Close(); err != nil {
				t.Fatal(err)
			}
			// A fresh database connection and publisher reproduce the crash/restart boundary.
			reopened, err := database.Open(ctx, filepath.Join(f.root, "kubereel.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			f.tasks = repository.NewRenderTasks(reopened)
			f.publisher, err = NewRenderPublications(ctx, f.tasks, f.store, filepath.Join(f.root, "temporary"), 2<<20)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.publisher.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if err = f.publisher.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			current, err = f.tasks.Get(ctx, f.item.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := task.Completed
			if mode == "missing" || mode == "corrupt" {
				want = task.Failed
			}
			if mode == "cancelled" {
				want = task.Cancelled
			}
			if current.State != want {
				t.Fatalf("state=%s want=%s", current.State, want)
			}
			assertRecoveredRender(t, f, pending[0], want)

		})
	}
}

func TestKubernetesTaskAssignmentAndConcurrentClaim(t *testing.T) {
	f := newRenderFixture(t, "kubernetes")
	ctx := context.Background()
	id, attempt := f.item.ID, f.item.Attempt.ID
	if err := f.tasks.Transition(ctx, id, attempt, task.Draft, task.Queued, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.tasks.Assign(ctx, id, attempt, task.Assignment{JobName: "render-job", JobUID: "job-uid"}); err != nil {
		t.Fatal(err)
	}
	current, err := f.tasks.Get(ctx, id)
	if err != nil || current.State != task.Queued {
		t.Fatal("Job creation inferred node scheduling")
	}
	if err = f.tasks.Transition(ctx, id, attempt, task.Queued, task.Scheduled, nil); !errors.Is(err, project.ErrConflict) {
		t.Fatal("scheduled without assigned node")
	}
	if err = f.tasks.Transition(ctx, id, attempt, task.Queued, task.Running, nil); !errors.Is(err, project.ErrConflict) {
		t.Fatal("Kubernetes task skipped scheduling")
	}
	if err = f.tasks.Assign(ctx, id, attempt, task.Assignment{JobName: "render-job", JobUID: "job-uid", PodUID: "pod-uid", Node: "node-a"}); err != nil {
		t.Fatal(err)
	}
	if err = f.tasks.Assign(ctx, id, attempt, task.Assignment{JobName: "other", JobUID: "other-uid", PodUID: "other-pod", Node: "node-b"}); !errors.Is(err, project.ErrConflict) {
		t.Fatal("replaced immutable infrastructure identity")
	}
	successes := 0
	var mu sync.Mutex
	var wait sync.WaitGroup
	for i := 0; i < 4; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			err := f.tasks.Transition(ctx, id, attempt, task.Queued, task.Scheduled, nil)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
				return
			}
			if !errors.Is(err, project.ErrConflict) {
				t.Errorf("claim: %v", err)
			}
		}()
	}
	wait.Wait()
	if successes != 1 {
		t.Fatalf("scheduled %d times", successes)
	}
}

func TestRenderPublicationCancellationRace(t *testing.T) {
	f := newRenderFixture(t, "standalone")
	f.running(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	f.publisher.store = gatedAssetPut{Store: f.store, entered: entered, release: release}
	done := make(chan error, 1)
	go func() {
		_, err := f.publisher.Publish(ctx, f.item.ID, f.item.Attempt.ID, bytes.NewReader(f.output))
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := f.tasks.Transition(ctx, f.item.ID, f.item.Attempt.ID, task.Uploading, task.Cancelled, nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, project.ErrConflict) {
		t.Fatalf("cancelled output completed: %v", err)
	}
	if err := f.publisher.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	item, err := f.tasks.Get(ctx, f.item.ID)
	if err != nil || item.State != task.Cancelled || item.Output != nil {
		t.Fatalf("cancelled task=%+v error=%v", item, err)
	}
	if _, err := f.store.Open(ctx, f.item.Attempt.Spec.OutputKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled orphan remained: %v", err)
	}
}

func TestRenderAttemptRetryLimitAndStaleFencing(t *testing.T) {
	f := newRenderFixture(t, "standalone")
	f.running(t)
	ctx := context.Background()
	previous := f.item.Attempt.ID
	first, err := f.tasks.Get(ctx, f.item.ID)
	if err != nil {
		t.Fatal(err)
	}
	for count := 1; count <= 3; count++ {
		failure := &task.Failure{Code: "node_lost", Message: "render process interrupted", Transient: true}
		if err = f.tasks.Transition(ctx, f.item.ID, previous, task.Running, task.Failed, failure); err != nil {
			t.Fatal(err)
		}
		next, err := workspaceID()
		if err != nil {
			t.Fatal(err)
		}
		retryErr := f.tasks.NewAttempt(ctx, f.item.ID, previous, next)
		if count == 3 && !errors.Is(retryErr, project.ErrConflict) {
			t.Fatalf("retry limit: %v", retryErr)
		}
		if count == 3 {
			break
		}
		if retryErr != nil {
			t.Fatal(retryErr)
		}
		if err = f.tasks.Transition(ctx, f.item.ID, previous, task.Running, task.Failed, failure); !errors.Is(err, project.ErrConflict) {
			t.Fatal("old attempt changed retry")
		}
		got, err := f.tasks.Get(ctx, f.item.ID)
		if err != nil || got.State != task.Retrying || got.Attempt.Number != count+1 || got.StartedAt == nil || !got.StartedAt.Equal(*first.StartedAt) {
			t.Fatalf("retry=%+v error=%v", got, err)
		}
		if err = f.tasks.Transition(ctx, f.item.ID, next, task.Retrying, task.Queued, nil); err != nil {
			t.Fatal(err)
		}
		if err = f.tasks.Transition(ctx, f.item.ID, next, task.Queued, task.Running, nil); err != nil {
			t.Fatal(err)
		}
		previous = next
	}
	var historicalState, errorJSON string
	if err = f.db.QueryRow(`SELECT state,error FROM render_attempts WHERE id=?`, f.item.Attempt.ID).Scan(&historicalState, &errorJSON); err != nil {
		t.Fatal(err)
	}
	if historicalState != "FAILED" || !strings.Contains(errorJSON, "node_lost") {
		t.Fatal("retry destroyed failed-attempt history")
	}
}

func assertRecoveredRender(t *testing.T, f *renderFixture, pending repository.RenderPublication, want task.State) {
	t.Helper()
	ctx := context.Background()
	object, err := f.store.Open(ctx, f.item.Attempt.Spec.OutputKey)
	if want != task.Completed && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan output retained: %v", err)
	}
	if want != task.Completed {
		return
	}
	if err != nil {
		t.Fatal("recovery removed completed output")
	}
	if err = object.Close(); err != nil {
		t.Fatal(err)
	}
	fenced, err := f.tasks.FencePublication(ctx, pending)
	if err != nil || fenced {
		t.Fatal("stale cleanup fenced completed output")
	}
}
