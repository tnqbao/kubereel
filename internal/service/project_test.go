package service

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
)

func TestWorkspaceRevisionsOrderingAndOwnership(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "workspace.db")
	db, err := database.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	auth := NewAuthService(repository.NewAuthRepository(db), config.Defaults().Auth)
	issued, err := auth.Setup(ctx, "admin", "workspace-password-123", "", repository.TokenKindAPIToken)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := auth.Authenticate(ctx, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	owner := principal.UserID
	repo := repository.NewProjectRepository(db)
	svc := NewProjects(repo)
	parent, err := svc.Create(ctx, owner, project.ProjectSpec{Name: "Test project"})
	if err != nil {
		t.Fatal(err)
	}
	if parent.Version != 1 || parent.Spec.Settings != project.DefaultSettings() {
		t.Fatalf("project = %+v", parent)
	}
	if _, err = svc.Get(ctx, "other-user", parent.ID); !errors.Is(err, project.ErrNotFound) {
		t.Fatalf("ownership error=%v", err)
	}

	first, err := svc.CreateScene(ctx, owner, parent.ID, 1, project.SceneSpec{Name: "First"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CreateScene(ctx, owner, parent.ID, 1, project.SceneSpec{Name: "Stale"}); !errors.Is(err, project.ErrConflict) {
		t.Fatalf("stale creation = %v", err)
	}
	second, err := svc.CreateScene(ctx, owner, parent.ID, 2, project.SceneSpec{Name: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Reorder(ctx, owner, parent.ID, 3, []string{second.ID, second.ID}); !errors.Is(err, project.ErrInvalid) {
		t.Fatalf("duplicate order = %v", err)
	}
	unchanged, err := svc.Get(ctx, owner, parent.ID)
	if err != nil || unchanged.Version != 3 {
		t.Fatalf("failed ordering changed project=%+v err=%v", unchanged, err)
	}
	if err = svc.Reorder(ctx, owner, parent.ID, 3, []string{second.ID, first.ID}); err != nil {
		t.Fatal(err)
	}
	scenes, err := svc.Scenes(ctx, owner, parent.ID)
	if err != nil || scenes[0].ID != second.ID || scenes[1].Position != 1 {
		t.Fatalf("scene order=%+v err=%v", scenes, err)
	}

	// A previously fetched scene must return its actual new position after an intervening reorder.
	first.Spec.Name = "Updated"
	first.UpdatedAt = second.UpdatedAt
	updated, err := repo.UpdateScene(ctx, owner, first)
	if err != nil || updated.Revision != 2 || updated.Position != 1 {
		t.Fatalf("updated scene=%+v err=%v", updated, err)
	}
	old, err := svc.Revision(ctx, owner, parent.ID, first.ID, 1)
	if err != nil || old.Spec.Name != "First" {
		t.Fatalf("original revision=%+v err=%v", old, err)
	}
	if _, err = svc.UpdateScene(ctx, owner, parent.ID, first.ID, 1, project.SceneSpec{Name: "Stale"}); !errors.Is(err, project.ErrConflict) {
		t.Fatalf("stale edit=%v", err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE scene_revisions SET spec='{}' WHERE scene_id=?`, first.ID); err == nil {
		t.Fatal("immutable revision updated")
	}

	ownAsset := strings.Repeat("a", 32)
	if _, err = db.ExecContext(ctx, `INSERT INTO project_assets(id,project_id,state) VALUES(?,?,'READY')`, ownAsset, parent.ID); err != nil {
		t.Fatal(err)
	}
	referenced, err := svc.UpdateScene(ctx, owner, parent.ID, first.ID, 2, project.SceneSpec{Name: "With source", AssetIDs: []string{ownAsset}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Create(ctx, owner, project.ProjectSpec{Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CreateScene(ctx, owner, other.ID, 1, project.SceneSpec{Name: "Invalid reference", AssetIDs: []string{ownAsset}}); !errors.Is(err, project.ErrInvalid) {
		t.Fatalf("cross-project source=%v", err)
	}
	other, err = svc.Get(ctx, owner, other.ID)
	if err != nil || other.Version != 1 {
		t.Fatalf("failed scene creation changed parent=%+v %v", other, err)
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM project_assets WHERE id=?`, ownAsset); err == nil {
		t.Fatal("referenced asset deleted")
	}
	if err = svc.DeleteScene(ctx, owner, parent.ID, first.ID, referenced.Revision); err != nil {
		t.Fatal(err)
	}
	scenes, err = svc.Scenes(ctx, owner, parent.ID)
	if err != nil || len(scenes) != 1 || scenes[0].Position != 0 {
		t.Fatalf("archived scene order=%+v %v", scenes, err)
	}
	if _, err = svc.Revision(ctx, owner, parent.ID, first.ID, 1); err != nil {
		t.Fatal("archive lost revision", err)
	}

	before, err := svc.Get(ctx, owner, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = database.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	svc = NewProjects(repository.NewProjectRepository(db))
	after, err := svc.Get(ctx, owner, parent.ID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("restart mismatch before=%+v after=%+v err=%v", before, after, err)
	}
	if err = svc.Delete(ctx, owner, parent.ID, after.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Get(ctx, owner, parent.ID); !errors.Is(err, project.ErrNotFound) {
		t.Fatalf("archived project visible=%v", err)
	}
	if _, err = svc.Scene(ctx, owner, parent.ID, second.ID); !errors.Is(err, project.ErrNotFound) {
		t.Fatalf("archived child visible=%v", err)
	}
}

func TestConcurrentSceneCreationUsesProjectVersion(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "workspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := NewAuthService(repository.NewAuthRepository(db), config.Defaults().Auth)
	issued, err := auth.Setup(ctx, "admin", "workspace-password-123", "", repository.TokenKindAPIToken)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := auth.Authenticate(ctx, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewProjects(repository.NewProjectRepository(db))
	parent, err := svc.Create(ctx, principal.UserID, project.ProjectSpec{Name: "Concurrent"})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := svc.CreateScene(ctx, principal.UserID, parent.ID, 1, project.SceneSpec{Name: "Scene"})
			results <- err
		}()
	}
	group.Wait()
	close(results)
	var successes, conflicts int
	for err := range results {
		if err == nil {
			successes++
			continue
		}
		if errors.Is(err, project.ErrConflict) {
			conflicts++
			continue
		}
		t.Fatal(err)
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d", successes, conflicts)
	}
}
