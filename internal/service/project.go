package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
)

type Projects struct{ repo *repository.ProjectRepository }

func NewProjects(repo *repository.ProjectRepository) *Projects { return &Projects{repo: repo} }

func (s *Projects) Create(ctx context.Context, owner string, spec project.ProjectSpec) (project.Project, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Settings == (project.Settings{}) {
		spec.Settings = project.DefaultSettings()
	}
	if err := spec.Validate(); err != nil {
		return project.Project{}, err
	}
	id, err := workspaceID()
	if err != nil {
		return project.Project{}, err
	}
	now := time.Now().UTC()
	item := project.Project{ID: id, Spec: spec, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err = s.repo.Create(ctx, owner, item); err != nil {
		return project.Project{}, err
	}
	return item, nil
}

func workspaceID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate workspace ID: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func (s *Projects) Get(ctx context.Context, owner, id string) (project.Project, error) {
	if !project.ValidID(id) {
		return project.Project{}, project.ErrNotFound
	}
	return s.repo.Get(ctx, owner, id)
}

func (s *Projects) List(ctx context.Context, owner, cursor string, limit int) (project.Page, error) {
	if limit < 1 || limit > 100 || (cursor != "" && !project.ValidID(cursor)) {
		return project.Page{}, project.ErrInvalid
	}
	return s.repo.List(ctx, owner, cursor, limit)
}

func (s *Projects) Update(ctx context.Context, owner, id string, version int64, spec project.ProjectSpec) (project.Project, error) {
	item, err := s.Get(ctx, owner, id)
	if err != nil {
		return item, err
	}
	if version < 1 {
		return item, project.ErrInvalid
	}
	spec.Name = strings.TrimSpace(spec.Name)
	if err = spec.Validate(); err != nil {
		return item, err
	}
	item.Spec, item.Version, item.UpdatedAt = spec, version, time.Now().UTC()
	if err = s.repo.Update(ctx, owner, item); err != nil {
		return project.Project{}, err
	}
	item.Version++
	return item, nil
}

func (s *Projects) Delete(ctx context.Context, owner, id string, version int64) error {
	if _, err := s.Get(ctx, owner, id); err != nil {
		return err
	}
	if version < 1 {
		return project.ErrInvalid
	}
	return s.repo.Delete(ctx, owner, id, version)
}

func prepareSceneSpec(spec project.SceneSpec, settings project.Settings) (project.SceneSpec, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Settings == (project.Settings{}) {
		spec.Settings = settings
	}
	if spec.AssetIDs == nil {
		spec.AssetIDs = []string{}
	}
	return spec, spec.Validate()
}

func (s *Projects) CreateScene(ctx context.Context, owner, projectID string, version int64, spec project.SceneSpec) (project.Scene, error) {
	parent, err := s.Get(ctx, owner, projectID)
	if err != nil {
		return project.Scene{}, err
	}
	if version < 1 {
		return project.Scene{}, project.ErrInvalid
	}
	spec, err = prepareSceneSpec(spec, parent.Spec.Settings)
	if err != nil {
		return project.Scene{}, err
	}
	id, err := workspaceID()
	if err != nil {
		return project.Scene{}, err
	}
	now := time.Now().UTC()
	item := project.Scene{ID: id, ProjectID: projectID, Spec: spec, Revision: 1, CreatedAt: now, UpdatedAt: now}
	return s.repo.CreateScene(ctx, owner, version, item)
}

func (s *Projects) Scene(ctx context.Context, owner, projectID, id string) (project.Scene, error) {
	if !project.ValidID(projectID) || !project.ValidID(id) {
		return project.Scene{}, project.ErrNotFound
	}
	return s.repo.Scene(ctx, owner, projectID, id)
}

func (s *Projects) Scenes(ctx context.Context, owner, projectID string) ([]project.Scene, error) {
	if _, err := s.Get(ctx, owner, projectID); err != nil {
		return nil, err
	}
	return s.repo.Scenes(ctx, owner, projectID)
}

func (s *Projects) UpdateScene(ctx context.Context, owner, projectID, id string, revision int64, spec project.SceneSpec) (project.Scene, error) {
	parent, err := s.Get(ctx, owner, projectID)
	if err != nil {
		return project.Scene{}, err
	}
	item, err := s.Scene(ctx, owner, projectID, id)
	if err != nil {
		return item, err
	}
	if revision < 1 {
		return item, project.ErrInvalid
	}
	spec, err = prepareSceneSpec(spec, parent.Spec.Settings)
	if err != nil {
		return item, err
	}
	item.Spec, item.Revision, item.UpdatedAt = spec, revision, time.Now().UTC()
	return s.repo.UpdateScene(ctx, owner, item)
}

func (s *Projects) DeleteScene(ctx context.Context, owner, projectID, id string, revision int64) error {
	if _, err := s.Scene(ctx, owner, projectID, id); err != nil {
		return err
	}
	if revision < 1 {
		return project.ErrInvalid
	}
	return s.repo.DeleteScene(ctx, owner, projectID, id, revision)
}

func (s *Projects) Reorder(ctx context.Context, owner, projectID string, version int64, ids []string) error {
	if _, err := s.Get(ctx, owner, projectID); err != nil {
		return err
	}
	if version < 1 || len(ids) > project.MaxScenes {
		return project.ErrInvalid
	}
	return s.repo.Reorder(ctx, owner, projectID, version, ids)
}

func (s *Projects) Revision(ctx context.Context, owner, projectID, id string, revision int64) (project.Revision, error) {
	if !project.ValidID(id) || !project.ValidID(projectID) || revision < 1 {
		return project.Revision{}, project.ErrNotFound
	}
	return s.repo.Revision(ctx, owner, projectID, id, revision)
}
