package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/storage"
	"github.com/tnqbao/kubereel/internal/task"
)

var ErrRenderUnavailable = errors.New("scene rendering is unavailable in this execution mode")

type SceneRenders struct {
	projects  *Projects
	assets    *Assets
	tasks     *repository.RenderTasks
	store     storage.Store
	publisher *RenderPublications
	enabled   bool
	maxBytes  int64
}

func NewSceneRenders(projects *Projects, assets *Assets, tasks *repository.RenderTasks, store storage.Store, publisher *RenderPublications, enabled bool, maxBytes int64) *SceneRenders {
	return &SceneRenders{projects: projects, assets: assets, tasks: tasks, store: store, publisher: publisher, enabled: enabled, maxBytes: min(maxBytes, 1<<30)}
}

// Submit accepts asset IDs rather than storage keys. Scene settings and revision
// are authoritative; options cannot silently override the persisted scene preset.
func (s *SceneRenders) Submit(ctx context.Context, owner, projectID, sceneID string, revision int64, options renderer.Request) (task.Task, error) {
	scene, err := s.projects.Scene(ctx, owner, projectID, sceneID)
	if err != nil {
		return task.Task{}, err
	}
	if !s.enabled || s.maxBytes < 1024 {
		return task.Task{}, ErrRenderUnavailable
	}
	if revision != scene.Revision {
		return task.Task{}, project.ErrConflict
	}
	rendered, err := s.tasks.SceneRendered(ctx, sceneID, revision)
	if err != nil {
		return task.Task{}, err
	}
	if rendered {
		return task.Task{}, fmt.Errorf("%w: edit the scene to create a new revision before re-rendering", project.ErrConflict)
	}
	request, inputs, err := s.snapshot(ctx, owner, scene, options)
	if err != nil {
		return task.Task{}, err
	}
	id, err := workspaceID()
	if err != nil {
		return task.Task{}, err
	}
	attempt, err := workspaceID()
	if err != nil {
		return task.Task{}, err
	}
	now := time.Now().UTC()
	spec := renderer.TaskSpec{Version: 1, TaskID: id, AttemptID: attempt, Mode: "cpu", Request: request, Inputs: inputs, OutputKey: task.OutputKey(projectID, sceneID, revision, id, attempt), Limits: renderer.TaskLimits{OutputBytes: s.maxBytes}}
	item := task.Task{ID: id, ProjectID: projectID, SceneID: sceneID, Revision: revision, ExecutionMode: "standalone", State: task.Draft, Attempt: task.Attempt{ID: attempt, Number: 1, State: task.Draft, Spec: spec}, CreatedAt: now, UpdatedAt: now}
	if err = s.tasks.Enqueue(ctx, owner, item); errors.Is(err, renderer.ErrInvalidRequest) {
		return task.Task{}, project.ErrInvalid
	}
	if err != nil {
		return task.Task{}, err
	}

	return s.tasks.Owned(ctx, owner, id)
}

func (s *SceneRenders) snapshot(ctx context.Context, owner string, scene project.Scene, options renderer.Request) (renderer.Request, []renderer.TaskInput, error) {
	req := options
	req.Inputs = append([]string(nil), options.Inputs...)
	if options.Overlay != nil {
		overlay := *options.Overlay
		req.Overlay = &overlay
	}
	if req.Operation != "" && req.Operation != renderer.OpRenderMP4 {
		return req, nil, project.ErrInvalid
	}
	settings := scene.Spec.Settings
	if (req.Width != 0 && req.Width != settings.Width) || (req.Height != 0 && req.Height != settings.Height) || (req.FPS != 0 && req.FPS != settings.FPS) || (req.AspectRatio != "" && req.AspectRatio != settings.AspectRatio) || (req.StartSeconds != 0 && req.StartSeconds != scene.Spec.StartSeconds) || (req.DurationSeconds != 0 && req.DurationSeconds != scene.Spec.DurationSeconds) {
		return req, nil, fmt.Errorf("%w: rendering options differ from scene settings", project.ErrInvalid)
	}
	req.Operation, req.Width, req.Height, req.FPS = renderer.OpRenderMP4, settings.Width, settings.Height, settings.FPS
	req.AspectRatio = ""
	req.StartSeconds, req.DurationSeconds = scene.Spec.StartSeconds, scene.Spec.DurationSeconds
	resolved := make(map[string]project.Asset, len(scene.Spec.AssetIDs))
	for _, id := range scene.Spec.AssetIDs {
		asset, err := s.assets.Get(ctx, owner, scene.ProjectID, id)
		if err != nil {
			return req, nil, err
		}
		resolved[id] = asset
		if len(options.Inputs) == 0 && defaultVisualAsset(asset, options) {
			req.Inputs = append(req.Inputs, id)
		}
	}
	refs := make([]*string, 0, len(req.Inputs)+3)
	for i := range req.Inputs {
		refs = append(refs, &req.Inputs[i])
	}
	if req.AudioInput != "" {
		refs = append(refs, &req.AudioInput)
	}
	if req.SubtitleInput != "" {
		refs = append(refs, &req.SubtitleInput)
	}
	if req.Overlay != nil {
		refs = append(refs, &req.Overlay.Input)
	}
	inputs := []renderer.TaskInput{}
	seen := map[string]bool{}
	for _, ref := range refs {
		asset, ok := resolved[*ref]
		if !ok {
			return req, nil, fmt.Errorf("%w: input must belong to the selected scene revision", project.ErrInvalid)
		}
		if !seen[asset.ID] {
			inputs = append(inputs, renderer.TaskInput{Key: asset.Key, SizeBytes: asset.SizeBytes, SHA256: asset.SHA256})
			seen[asset.ID] = true
		}
		*ref = asset.Key
	}
	if err := renderer.ValidateRequest(req); err != nil {
		return req, nil, fmt.Errorf("%w: %v", project.ErrInvalid, err)
	}
	return req, inputs, nil
}

func (s *SceneRenders) Get(ctx context.Context, owner, id string) (task.Task, error) {
	if !project.ValidID(id) {
		return task.Task{}, project.ErrNotFound
	}
	return s.tasks.Owned(ctx, owner, id)
}

func (s *SceneRenders) List(ctx context.Context, owner, projectID, cursor string, limit int) (task.Page, error) {
	if projectID != "" && !project.ValidID(projectID) {
		return task.Page{}, project.ErrInvalid
	}
	return s.tasks.List(ctx, owner, projectID, cursor, limit)
}

func (s *SceneRenders) Open(ctx context.Context, owner, id string) (task.Task, storage.Object, error) {
	item, err := s.Get(ctx, owner, id)
	if err != nil {
		return item, nil, err
	}
	if item.State != task.Completed || item.Output == nil {
		return item, nil, project.ErrConflict
	}
	object, err := s.store.Open(ctx, item.Output.Key)
	return item, object, err
}

// renderPublicationStore routes validated runner output through the durable
// backend publication boundary while keeping input transport unchanged.
type renderPublicationStore struct {
	storage.Store
	service *RenderPublications
	item    task.Task
}

func (s renderPublicationStore) Put(ctx context.Context, key string, source io.Reader) error {
	if key != s.item.Attempt.Spec.OutputKey {
		return storage.ErrInvalidKey
	}
	_, err := s.service.Publish(ctx, s.item.ID, s.item.Attempt.ID, source)
	return err
}

func defaultVisualAsset(asset project.Asset, req renderer.Request) bool {
	if asset.Kind != "video" && asset.Kind != "image" {
		return false
	}
	if asset.ID == req.AudioInput || asset.ID == req.SubtitleInput {
		return false
	}
	return req.Overlay == nil || asset.ID != req.Overlay.Input
}
