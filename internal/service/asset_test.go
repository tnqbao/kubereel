package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/storage"
)

type assetFixture struct {
	assets                 *Assets
	projects               *Projects
	repo                   *repository.ProjectRepository
	store                  *storage.Filesystem
	root, owner, projectID string
}

func newAssetFixture(t *testing.T, quota int64) *assetFixture {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe is required for media validation")
	}
	root := t.TempDir()
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(root, "kubereel.db"))
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.NewProjectRepository(db)
	auth := NewAuthService(repository.NewAuthRepository(db), config.Defaults().Auth)
	issued, err := auth.Setup(ctx, "admin", "workspace-password-123", "", repository.TokenKindAPIToken)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := auth.Authenticate(ctx, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	projects := NewProjects(repo)
	parent, err := projects.Create(ctx, principal.UserID, project.ProjectSpec{Name: "Sources"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewFilesystem(root, 2<<20, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets, err := NewAssets(ctx, repo, store, filepath.Join(root, "temporary"), 2<<20, quota)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &assetFixture{assets: assets, projects: projects, repo: repo, store: store, root: root, owner: principal.UserID, projectID: parent.ID}
	t.Cleanup(func() { fixture.assets.Close(); store.Close(); db.Close() })
	return fixture
}

func sourcePNG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestAssetIntegrityReferencesAndDeletion(t *testing.T) {
	ctx := context.Background()
	f := newAssetFixture(t, 10<<20)
	raw := sourcePNG(t)
	digest := sha256.Sum256(raw)
	expected := hex.EncodeToString(digest[:])
	item, err := f.assets.Upload(ctx, f.owner, f.projectID, "source.png", expected, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if item.SHA256 != expected || item.SizeBytes != int64(len(raw)) || item.Media.Streams[0].Width != 16 || item.Kind != "image" {
		t.Fatalf("asset=%+v", item)
	}
	if _, err = f.assets.Get(ctx, "other-user", f.projectID, item.ID); !errors.Is(err, project.ErrNotFound) {
		t.Fatalf("ownership=%v", err)
	}
	parent, err := f.projects.Get(ctx, f.owner, f.projectID)
	if err != nil {
		t.Fatal(err)
	}
	scene, err := f.projects.CreateScene(ctx, f.owner, f.projectID, parent.Version, project.SceneSpec{Name: "Reference", AssetIDs: []string{item.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.assets.Delete(ctx, f.owner, f.projectID, item.ID); !errors.Is(err, project.ErrConflict) {
		t.Fatalf("referenced deletion=%v", err)
	}
	if _, err = f.projects.UpdateScene(ctx, f.owner, f.projectID, scene.ID, scene.Revision, project.SceneSpec{Name: "No current reference"}); err != nil {
		t.Fatal(err)
	}
	if err = f.assets.Delete(ctx, f.owner, f.projectID, item.ID); !errors.Is(err, project.ErrConflict) {
		t.Fatalf("historically referenced deletion=%v", err)
	}
	other, err := f.assets.Upload(ctx, f.owner, f.projectID, "delete.png", "", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.assets.Delete(ctx, f.owner, f.projectID, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.assets.Get(ctx, f.owner, f.projectID, other.ID); !errors.Is(err, project.ErrNotFound) {
		t.Fatalf("deleted asset=%v", err)
	}
	if _, err = f.store.Open(ctx, other.Key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted bytes=%v", err)
	}
	entries, err := os.ReadDir(f.assets.staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != ".writer.lock" {
		t.Fatalf("staging leaked=%v", entries)
	}
}

func TestAssetRejectsBadInputsAndEnforcesQuota(t *testing.T) {
	ctx := context.Background()
	raw := sourcePNG(t)
	f := newAssetFixture(t, int64(len(raw))+1)
	for _, name := range []string{"../source.png", "source.exe", "source.m3u8", "source\n.png"} {
		if _, err := f.assets.Upload(ctx, f.owner, f.projectID, name, "", bytes.NewReader(raw)); !errors.Is(err, project.ErrInvalid) {
			t.Fatalf("filename %q=%v", name, err)
		}
	}
	if _, err := f.assets.Upload(ctx, f.owner, f.projectID, "source.png", strings.Repeat("0", 64), bytes.NewReader(raw)); !errors.Is(err, project.ErrInvalid) {
		t.Fatalf("checksum mismatch=%v", err)
	}
	if _, err := f.assets.Upload(ctx, f.owner, f.projectID, "source.png", "", strings.NewReader("not a PNG")); !errors.Is(err, project.ErrInvalid) {
		t.Fatalf("corrupt image=%v", err)
	}
	if _, err := f.assets.Upload(ctx, f.owner, f.projectID, "source.png", "", io.LimitReader(zeroReader{}, (2<<20)+1)); !errors.Is(err, storage.ErrTooLarge) {
		t.Fatalf("oversized source=%v", err)
	}
	if _, err := f.assets.Upload(ctx, f.owner, f.projectID, "first.png", "", bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.assets.Upload(ctx, f.owner, f.projectID, "second.png", "", bytes.NewReader(raw)); !errors.Is(err, project.ErrQuota) {
		t.Fatalf("quota=%v", err)
	}
	page, err := f.assets.List(ctx, f.owner, f.projectID, "", 50)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("failed uploads published=%+v err=%v", page, err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(data []byte) (int, error) { clear(data); return len(data), nil }

type failAssetPut struct {
	storage.Store
	after bool
}

func (s failAssetPut) Put(ctx context.Context, key string, source io.Reader) error {
	if !s.after {
		return errors.New("simulated publication interruption")
	}
	if err := s.Store.Put(ctx, key, source); err != nil {
		return err
	}
	return errors.New("simulated publication interruption")
}

func TestAssetRecoveryAndStaleDiscardFencing(t *testing.T) {
	for _, mode := range []string{"published", "missing", "corrupt", "already-ready"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			f := newAssetFixture(t, 10<<20)
			f.assets.store = failAssetPut{Store: f.store, after: mode != "missing"}
			if _, err := f.assets.Upload(ctx, f.owner, f.projectID, "source.png", "", bytes.NewReader(sourcePNG(t))); err == nil {
				t.Fatal("interruption was ignored")
			}
			pending, err := f.repo.RecoverableAssets(ctx, "")
			if err != nil || len(pending) != 1 {
				t.Fatalf("pending=%+v err=%v", pending, err)
			}
			item := pending[0]
			if mode == "already-ready" {
				if err = f.repo.PublishAsset(ctx, item); err != nil {
					t.Fatal(err)
				}
				if err = f.assets.discard(ctx, item); err != nil {
					t.Fatal(err)
				}
				if _, err = f.assets.Get(ctx, f.owner, f.projectID, item.ID); err != nil {
					t.Fatal("stale discard removed a published asset", err)
				}
				object, err := f.store.Open(ctx, item.Key)
				if err != nil {
					t.Fatal(err)
				}
				object.Close()
				return
			}
			if err = f.assets.Close(); err != nil {
				t.Fatal(err)
			}
			if mode == "corrupt" {
				err = f.store.Put(ctx, item.Key, strings.NewReader("corrupt"))
			}
			if err != nil {
				t.Fatal(err)
			}
			f.assets, err = NewAssets(ctx, f.repo, f.store, filepath.Join(f.root, "temporary"), 2<<20, 10<<20)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.assets.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if err = f.assets.Recover(ctx); err != nil {
				t.Fatal("replay failed", err)
			}
			recovered, err := f.assets.Get(ctx, f.owner, f.projectID, item.ID)
			if mode == "published" && (err != nil || recovered.SHA256 != item.SHA256) {
				t.Fatalf("recovered=%+v err=%v", recovered, err)
			}
			if mode != "published" && !errors.Is(err, project.ErrNotFound) {
				t.Fatalf("invalid recovery=%v", err)
			}
		})
	}
}

func TestAssetWriterOwnership(t *testing.T) {
	f := newAssetFixture(t, 10<<20)
	duplicate, err := NewAssets(context.Background(), f.repo, f.store, filepath.Join(f.root, "temporary"), 2<<20, 10<<20)
	if err == nil {
		duplicate.Close()
		t.Fatal("two asset writers acquired ownership")
	}
}

func TestAssetProbeAcceptsSourceKinds(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg is required for media fixtures")
	}
	f := newAssetFixture(t, 10<<20)
	ctx := context.Background()
	folder := t.TempDir()
	pngData := sourcePNG(t)
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, image.NewRGBA(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	samples := map[string][]byte{
		"source.png": pngData, "source.jpg": jpegData.Bytes(),
		"source.srt": []byte("1\n00:00:00,000 --> 00:00:01,000\nSample\n"),
		"source.vtt": []byte("WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nSample\n"),
	}
	for name, raw := range samples {
		if err := os.WriteFile(filepath.Join(folder, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	commands := map[string][]string{
		"source.mp4":  {"-f", "lavfi", "-i", "color=c=black:s=16x16:r=10:d=0.2", "-c:v", "libx264"},
		"source.wav":  {"-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-t", "0.2"},
		"source.webp": {"-i", filepath.Join(folder, "source.png"), "-frames:v", "1"},
		"source.ass":  {"-i", filepath.Join(folder, "source.srt")},
	}
	for name, args := range commands {
		args = append([]string{"-v", "error", "-filter_threads", "1"}, args...)
		args = append(args, "-threads", "1", filepath.Join(folder, name))
		if output, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatalf("fixture %s=%v %s", name, err, output)
		}
		raw, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		samples[name] = raw
	}
	for name, raw := range samples {
		item, err := f.assets.Upload(ctx, f.owner, f.projectID, name, "", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("upload %s: %v", name, err)
		}
		if item.SizeBytes != int64(len(raw)) || len(item.Media.Streams) == 0 {
			t.Fatalf("missing metadata for %s", name)
		}
	}
}

type gatedAssetPut struct {
	storage.Store
	entered chan struct{}
	release chan struct{}
}

func (s gatedAssetPut) Put(ctx context.Context, key string, source io.Reader) error {
	close(s.entered)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
	}
	return s.Store.Put(ctx, key, source)
}

func TestAssetRecoverySkipsActiveUploadAndCleansCancellation(t *testing.T) {
	for _, cancelUpload := range []bool{false, true} {
		t.Run(strconv.FormatBool(cancelUpload), func(t *testing.T) {
			f := newAssetFixture(t, 10<<20)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			gate := gatedAssetPut{Store: f.store, entered: make(chan struct{}), release: make(chan struct{})}
			f.assets.store = gate
			type result struct {
				item project.Asset
				err  error
			}
			done := make(chan result, 1)
			raw := sourcePNG(t)
			go func() {
				item, err := f.assets.Upload(ctx, f.owner, f.projectID, "source.png", "", bytes.NewReader(raw))
				done <- result{item, err}
			}()
			select {
			case <-gate.entered:
			case result := <-done:
				t.Fatalf("upload did not reach publication: %v", result.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			pending, err := f.repo.RecoverableAssets(ctx, "")
			if err != nil || len(pending) != 1 {
				t.Fatalf("pending=%v err=%v", pending, err)
			}
			if _, err = f.assets.Get(ctx, f.owner, f.projectID, pending[0].ID); !errors.Is(err, project.ErrNotFound) {
				t.Fatalf("incomplete asset visible=%v", err)
			}
			if err = f.assets.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if cancelUpload {
				cancel()
			} else {
				close(gate.release)
			}
			uploaded := <-done
			if !cancelUpload && uploaded.err != nil {
				t.Fatal(uploaded.err)
			}
			if cancelUpload && !errors.Is(uploaded.err, context.Canceled) {
				t.Fatalf("cancelled upload=%v", uploaded.err)
			}
			if err = f.assets.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			page, err := f.assets.List(context.Background(), f.owner, f.projectID, "", 50)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if cancelUpload {
				want = 0
			}
			if len(page.Items) != want {
				t.Fatalf("published assets=%d, want %d", len(page.Items), want)
			}
		})
	}
}
