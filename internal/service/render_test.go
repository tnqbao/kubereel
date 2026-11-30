package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/storage"
	"github.com/tnqbao/kubereel/internal/task"
)

func TestStandaloneSubmissionOutputAndPreservedRevision(t *testing.T) {
	f := newRenderFixture(t, "standalone")
	f.running(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	old, err := f.publisher.Publish(ctx, f.item.ID, f.item.Attempt.ID, strings.NewReader(string(f.output)))
	if err != nil {
		t.Fatal(err)
	}
	scene, err := f.projects.Scene(ctx, f.owner, f.projectID, f.item.SceneID)
	if err != nil {
		t.Fatal(err)
	}
	scene.Spec.Name = "Revision two"
	scene, err = f.projects.UpdateScene(ctx, f.owner, f.projectID, scene.ID, scene.Revision, scene.Spec)
	if err != nil {
		t.Fatal(err)
	}
	service := NewSceneRenders(f.projects, f.assets, f.tasks, f.store, f.publisher, true, 2<<20)
	if _, err = service.Submit(ctx, "foreign", f.projectID, scene.ID, scene.Revision, renderer.Request{}); !errors.Is(err, project.ErrNotFound) {
		t.Fatal("foreign owner submitted task")
	}
	if _, err = service.Submit(ctx, f.owner, f.projectID, scene.ID, 1, renderer.Request{}); !errors.Is(err, project.ErrConflict) {
		t.Fatal("stale revision submitted")
	}
	if _, err = service.Submit(ctx, f.owner, f.projectID, scene.ID, scene.Revision, renderer.Request{Inputs: []string{strings.Repeat("e", 32)}}); !errors.Is(err, project.ErrInvalid) {
		t.Fatal("unreferenced input accepted")
	}
	if _, err = service.Submit(ctx, f.owner, f.projectID, scene.ID, scene.Revision, renderer.Request{Width: 128}); !errors.Is(err, project.ErrInvalid) {
		t.Fatal("overrode persisted scene settings")
	}
	submitted, err := service.Submit(ctx, f.owner, f.projectID, scene.ID, scene.Revision, renderer.Request{Preset: "balanced"})
	if err != nil {
		t.Fatal(err)
	}
	if submitted.State != task.Queued || submitted.ExecutionMode != "standalone" || submitted.Attempt.Spec.Request.Preset != "balanced" {
		t.Fatalf("submitted=%+v", submitted)
	}
	if _, err = service.Submit(ctx, f.owner, f.projectID, scene.ID, scene.Revision, renderer.Request{}); !errors.Is(err, project.ErrConflict) {
		t.Fatal("duplicate revision submitted")
	}
	if _, object, err := service.Open(ctx, f.owner, submitted.ID); !errors.Is(err, project.ErrConflict) || object != nil {
		t.Fatal("queued output previewed")
	}
	stopped := make(chan struct{})
	go func() { defer close(stopped); service.RunStandalone(ctx, 2) }()
	completed := waitTaskState(t, ctx, f.tasks, submitted.ID, task.Completed)
	cancel()
	<-stopped
	if completed.Output == nil || completed.Attempt.Progress != 100 {
		t.Fatal("completed without output")
	}
	_, object, err := service.Open(context.Background(), f.owner, submitted.ID)
	if err != nil {
		t.Fatal(err)
	}
	var header [8]byte
	if _, err = io.ReadFull(object, header[:]); err != nil {
		t.Fatal(err)
	}
	if string(header[4:]) != "ftyp" {
		t.Fatal("invalid published MP4")
	}
	object.Close()
	previous, err := f.tasks.Get(context.Background(), f.item.ID)
	if err != nil || previous.Output == nil || previous.Output.SHA256 != old.SHA256 || previous.State != task.Completed {
		t.Fatal("re-render changed previous successful revision")
	}
	disabled := NewSceneRenders(f.projects, f.assets, f.tasks, f.store, f.publisher, false, 2<<20)
	if _, err = disabled.Submit(context.Background(), f.owner, f.projectID, scene.ID, scene.Revision, renderer.Request{}); !errors.Is(err, ErrRenderUnavailable) {
		t.Fatal("Kubernetes mode pretended standalone execution")
	}
}

type gatedRenderInputs struct {
	storage.Store
	entered chan struct{}
	release chan struct{}
}

func (s gatedRenderInputs) Open(ctx context.Context, key string) (storage.Object, error) {
	if !strings.HasSuffix(key, "source.png") {
		return s.Store.Open(ctx, key)
	}
	select {
	case s.entered <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-s.release:
		return s.Store.Open(ctx, key)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestStandaloneConcurrencyShutdownAndRestart(t *testing.T) {
	f := newRenderFixture(t, "standalone")
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	entered, release := make(chan struct{}, 8), make(chan struct{})
	service := NewSceneRenders(f.projects, f.assets, f.tasks, gatedRenderInputs{Store: f.store, entered: entered, release: release}, f.publisher, true, 2<<20)
	original, err := f.projects.Scene(ctx, f.owner, f.projectID, f.item.SceneID)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{f.item.ID}
	for i := 0; i < 2; i++ {
		parent, err := f.projects.Get(ctx, f.owner, f.projectID)
		if err != nil {
			t.Fatal(err)
		}
		scene, err := f.projects.CreateScene(ctx, f.owner, f.projectID, parent.Version, original.Spec)
		if err != nil {
			t.Fatal(err)
		}
		submitted, err := service.Submit(ctx, f.owner, f.projectID, scene.ID, scene.Revision, renderer.Request{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, submitted.ID)
	}
	running, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() { defer close(stopped); service.RunStandalone(running, 2) }()
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	unfinished, err := f.tasks.Unfinished(ctx, "standalone", "")
	if err != nil {
		t.Fatal(err)
	}
	active := 0
	for _, item := range unfinished {
		if item.State == task.Running {
			active++
		}
	}
	if active != 2 {
		t.Fatalf("active renders=%d", active)
	}
	select {
	case <-entered:
		t.Fatal("exceeded configured concurrency")
	default:
	}
	cancel()
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("shutdown leaked workers")
	}
	close(release)
	pending := []string{}
	for _, id := range ids {
		item, err := f.tasks.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if item.State == task.Queued {
			pending = append(pending, id)
		}
		if item.State == task.Failed && (item.Error == nil || !item.Error.Transient) {
			t.Fatal("shutdown did not persist interrupted attempt")
		}
	}
	if len(pending) != 1 {
		t.Fatalf("pending after shutdown=%v", pending)
	}
	restarted, finish := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); service.RunStandalone(restarted, 2) }()
	waitTaskState(t, ctx, f.tasks, pending[0], task.Completed)
	finish()
	<-done
}

func waitTaskState(t *testing.T, ctx context.Context, repo *repository.RenderTasks, id string, want task.State) task.Task {
	t.Helper()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		item, err := repo.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if item.State == want {
			return item
		}
		if item.State.Terminal() {
			t.Fatalf("task ended in %s: %+v", item.State, item.Error)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}
