package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/storage"
	"github.com/tnqbao/kubereel/internal/task"
)

var ErrInvalidRenderOutput = errors.New("invalid render output")

// RenderPublications serializes bounded output ingestion and crash recovery.
// A durable intent precedes filesystem publication; SQLite completion comes last.
type RenderPublications struct {
	repo           *repository.RenderTasks
	store          storage.Store
	staging, lease string
	maxBytes       int64
	lock           *os.File
	gate           chan struct{}
	closed         bool
	closeErr       error
}

func NewRenderPublications(ctx context.Context, repo *repository.RenderTasks, store storage.Store, temporary string, maxBytes int64) (*RenderPublications, error) {
	if repo == nil || store == nil || temporary == "" || maxBytes < 1 || maxBytes > 1<<30 {
		return nil, fmt.Errorf("invalid render publication configuration")
	}
	staging := filepath.Join(temporary, "render-publications")
	lock, err := storage.LockDirectory(staging)
	if err != nil {
		return nil, err
	}
	lease, err := workspaceID()
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	service := &RenderPublications{repo: repo, store: store, staging: staging, lease: lease, maxBytes: maxBytes, lock: lock, gate: make(chan struct{}, 1)}
	service.gate <- struct{}{}
	if err = cleanupUploadStaging(ctx, staging); err != nil {
		return nil, errors.Join(err, service.Close())
	}
	return service, nil
}

func (s *RenderPublications) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.gate:
	}
	if s.closed {
		s.gate <- struct{}{}
		return storage.ErrClosed
	}
	return nil
}

// Close runs after cancellation of the recovery loop and active request contexts.
func (s *RenderPublications) Close() error {
	<-s.gate
	defer func() { s.gate <- struct{}{} }()
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	s.closeErr = s.lock.Close()
	return s.closeErr
}

func (s *RenderPublications) Publish(ctx context.Context, id, attempt string, source io.Reader) (task.Artifact, error) {
	if source == nil {
		return task.Artifact{}, project.ErrInvalid
	}
	if err := s.acquire(ctx); err != nil {
		return task.Artifact{}, err
	}
	defer func() { s.gate <- struct{}{} }()
	item, err := s.repo.Get(ctx, id)
	if err != nil {
		return task.Artifact{}, err
	}
	if item.Attempt.ID != attempt || (item.State != task.Running && item.State != task.Uploading && item.State != task.Completed) {
		return task.Artifact{}, project.ErrConflict
	}
	folder, artifact, err := s.stage(ctx, item, source)
	if folder != "" {
		defer s.clean(folder)
	}
	if err != nil {
		return task.Artifact{}, err
	}
	if err = s.repo.PreparePublication(ctx, id, attempt, artifact); err != nil {
		return task.Artifact{}, err
	}
	current, err := s.repo.Get(ctx, id)
	if err != nil {
		return task.Artifact{}, err
	}
	if current.State == task.Completed {
		return completedRenderOutput(current)
	}
	file, err := os.Open(filepath.Join(folder, "output.mp4"))
	if err != nil {
		return task.Artifact{}, fmt.Errorf("open staged render output: %w", err)
	}
	if err = errors.Join(s.store.Put(ctx, artifact.Key, file), file.Close()); err != nil {
		return task.Artifact{}, fmt.Errorf("publish render bytes: %w", err)
	}
	if err = s.repo.FinishPublication(ctx, id, attempt); err != nil {
		return task.Artifact{}, err
	}
	completed, err := s.repo.Get(ctx, id)
	if err != nil {
		return task.Artifact{}, err
	}
	return completedRenderOutput(completed)
}

func completedRenderOutput(item task.Task) (task.Artifact, error) {
	if item.State != task.Completed || item.Output == nil {
		return task.Artifact{}, project.ErrConflict
	}
	return *item.Output, nil
}

func (s *RenderPublications) clean(folder string) {
	if err := os.RemoveAll(folder); err != nil {
		slog.Error("clean render publication staging", "error", err)
	}
}

func (s *RenderPublications) stage(ctx context.Context, item task.Task, source io.Reader) (string, task.Artifact, error) {
	folder, err := os.MkdirTemp(s.staging, "upload-"+s.lease+"-")
	if err != nil {
		return "", task.Artifact{}, fmt.Errorf("create render publication staging: %w", err)
	}
	file, err := os.OpenFile(filepath.Join(folder, "output.mp4"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return folder, task.Artifact{}, fmt.Errorf("create staged render output: %w", err)
	}
	limit := min(s.maxBytes, item.Attempt.Spec.Limits.OutputBytes)
	digest := sha256.New()
	size, copyErr := storage.CopyBounded(ctx, io.MultiWriter(file, digest), source, limit)
	if err = errors.Join(copyErr, file.Close()); err != nil {
		return folder, task.Artifact{}, fmt.Errorf("stage render output: %w", err)
	}
	sources, err := s.repo.InputMedia(ctx, item)
	if err != nil {
		return folder, task.Artifact{}, err
	}
	req := item.Attempt.Spec.Request
	req.DurationSeconds, err = renderer.OutputDuration(req, sources)
	if err != nil {
		return folder, task.Artifact{}, err
	}
	expectAudio := req.AudioInput != "" || sourcesHaveAudio(sources)
	probe := renderer.New()
	probe.OutputMaxBytes = limit
	media, err := probe.ValidateOutput(ctx, filepath.Join(folder, "output.mp4"), req, expectAudio)
	if err != nil {
		return folder, task.Artifact{}, fmt.Errorf("%w: %w", ErrInvalidRenderOutput, err)
	}
	return folder, task.Artifact{Key: item.Attempt.Spec.OutputKey, SizeBytes: size, SHA256: hex.EncodeToString(digest.Sum(nil)), Media: media}, nil
}

func sourcesHaveAudio(sources []renderer.MediaInfo) bool {
	for _, source := range sources {
		audio := false
		for _, stream := range source.Streams {
			audio = audio || stream.Kind == "audio"
		}
		if !audio {
			return false
		}
	}
	return len(sources) > 0
}

func (s *RenderPublications) Recover(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer func() { s.gate <- struct{}{} }()
	cursor := ""
	for {
		items, err := s.repo.Publications(ctx, cursor)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return cleanupUploadStaging(ctx, s.staging)
		}
		for _, publication := range items {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			cursor = publication.AttemptID
			if err = s.recoverPublication(ctx, publication); err != nil {
				return err
			}
		}
	}
}

func (s *RenderPublications) recoverPublication(ctx context.Context, publication repository.RenderPublication) error {
	item, err := s.repo.Get(ctx, publication.TaskID)
	if err != nil {
		return err
	}
	if item.Attempt.ID != publication.AttemptID || item.State != task.Uploading {
		return s.discard(ctx, publication)
	}
	object, err := s.store.Open(ctx, publication.Artifact.Key)
	if errors.Is(err, fs.ErrNotExist) {
		return s.failPublication(ctx, item, publication, "output_missing")
	}
	if err != nil {
		return fmt.Errorf("open pending render output: %w", err)
	}
	folder, artifact, stageErr := s.stage(ctx, item, object)
	closeErr := object.Close()
	if folder != "" {
		defer s.clean(folder)
	}
	if closeErr != nil {
		return fmt.Errorf("close pending render output: %w", closeErr)
	}
	if errors.Is(stageErr, context.Canceled) || errors.Is(stageErr, context.DeadlineExceeded) || errors.Is(stageErr, exec.ErrNotFound) {
		return stageErr
	}
	var pathError *os.PathError
	if stageErr != nil && ((!errors.Is(stageErr, ErrInvalidRenderOutput) && !errors.Is(stageErr, storage.ErrTooLarge)) || errors.As(stageErr, &pathError)) {
		return stageErr
	}
	if stageErr != nil || artifact.SHA256 != publication.Artifact.SHA256 || artifact.SizeBytes != publication.Artifact.SizeBytes {
		return s.failPublication(ctx, item, publication, "output_invalid")
	}
	return s.repo.FinishPublication(ctx, item.ID, item.Attempt.ID)
}

func (s *RenderPublications) failPublication(ctx context.Context, item task.Task, publication repository.RenderPublication, code string) error {
	failure := &task.Failure{Code: code, Message: "render output was not durably published or failed integrity validation"}
	if err := s.repo.Transition(ctx, item.ID, item.Attempt.ID, task.Uploading, task.Failed, failure); err != nil {
		return err
	}
	return s.discard(ctx, publication)
}

func (s *RenderPublications) discard(ctx context.Context, publication repository.RenderPublication) error {
	fenced, err := s.repo.FencePublication(ctx, publication)
	if err != nil {
		return err
	}
	if !fenced {
		return nil
	}
	if err = s.store.Delete(ctx, publication.Artifact.Key); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("discard incomplete render bytes: %w", err)
	}
	return s.repo.DiscardPublication(ctx, publication.AttemptID)
}

func (s *RenderPublications) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		recoveryCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := s.Recover(recoveryCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "recover render publication", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
