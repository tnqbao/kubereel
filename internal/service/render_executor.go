package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/task"
)

// RunStandalone executes a fixed number of workers in the control-plane process.
// SQLite is the logical queue; no task is assigned to a machine by this executor.
func (s *SceneRenders) RunStandalone(ctx context.Context, concurrency int) {
	if !s.enabled || concurrency < 1 || concurrency > 32 {
		return
	}
	for ctx.Err() == nil {
		err := s.recoverStandalone(ctx)
		if err == nil {
			break
		}
		slog.ErrorContext(ctx, "recover standalone render queue", "error", err)
		if !waitRenderPoll(ctx) {
			return
		}
	}
	var workers sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		workers.Add(1)
		go func() { defer workers.Done(); s.renderWorker(ctx) }()
	}
	workers.Wait()
}

func waitRenderPoll(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *SceneRenders) recoverStandalone(ctx context.Context) error {
	if err := s.publisher.Recover(ctx); err != nil {
		return err
	}
	cursor := ""
	for {
		items, err := s.tasks.Unfinished(ctx, "standalone", cursor)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			cursor = item.ID
			if item.State == task.Draft {
				err = s.tasks.Transition(ctx, item.ID, item.Attempt.ID, task.Draft, task.Queued, nil)
			}
			if item.State == task.Running {
				err = s.tasks.Transition(ctx, item.ID, item.Attempt.ID, task.Running, task.Failed, &task.Failure{Code: "interrupted", Message: "standalone rendering was interrupted; create a new scene revision to render again", Transient: true})
			}
			if err != nil && !errors.Is(err, project.ErrConflict) {
				return err
			}
		}
	}
}

func (s *SceneRenders) renderWorker(ctx context.Context) {
	for ctx.Err() == nil {
		item, err := s.tasks.NextQueued(ctx, "standalone")
		if err == nil {
			err = s.tasks.Transition(ctx, item.ID, item.Attempt.ID, task.Queued, task.Running, nil)
		}
		if errors.Is(err, project.ErrConflict) {
			continue
		}
		if err != nil && !errors.Is(err, project.ErrNotFound) {
			slog.ErrorContext(ctx, "claim standalone render", "error", err)
		}
		if err != nil && !waitRenderPoll(ctx) {
			return
		}
		if err != nil {
			continue
		}
		s.executeRender(ctx, item)
	}
}

func (s *SceneRenders) executeRender(ctx context.Context, item task.Task) {
	store := renderPublicationStore{Store: s.store, service: s.publisher, item: item}
	_, err := renderer.New().RunTask(ctx, store, item.Attempt.Spec)
	if err == nil {
		return
	}
	slog.ErrorContext(ctx, "execute standalone render", "task_id", item.ID, "attempt_id", item.Attempt.ID, "error", err)
	// Shutdown cancels request contexts. Persist the terminal observation with a
	// separate short deadline while the repository is still open.
	updateCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	failed, readErr := s.tasks.Get(updateCtx, item.ID)
	if readErr != nil {
		slog.ErrorContext(ctx, "read failed render task", "error", readErr)
		return
	}
	if failed.State.Terminal() || failed.Attempt.ID != item.Attempt.ID {
		return
	}
	code, message, transient := "render_failed", "rendering failed; inspect backend logs for diagnostics", false
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		code, message, transient = "interrupted", "rendering was cancelled or exceeded its deadline", true
	}
	failure := &task.Failure{Code: code, Message: message, Transient: transient}
	if transitionErr := s.tasks.Transition(updateCtx, item.ID, item.Attempt.ID, failed.State, task.Failed, failure); transitionErr != nil && !errors.Is(transitionErr, project.ErrConflict) {
		slog.ErrorContext(ctx, "persist render failure", "error", transitionErr)
	}
}
