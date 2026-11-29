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
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/storage"
	"golang.org/x/sys/unix"
)

var ErrAssetBusy = errors.New("asset upload capacity is busy")
var assetStagingName = regexp.MustCompile(`^upload-[a-f0-9]{32}-[0-9]+$`)

type Assets struct {
	repo            *repository.ProjectRepository
	store           storage.Store
	staging, lease  string
	maxBytes, quota int64
	slots           chan struct{}
	lock            *os.File
	mu              sync.Mutex
	closed          bool
	inflight        map[string]bool
	active          sync.WaitGroup
	closeOnce       sync.Once
	closeErr        error
}

type assetType struct{ kind, contentType, demuxer string }

var assetTypes = map[string]assetType{
	".mp4": {"video", "video/mp4", "mov"}, ".mov": {"video", "video/quicktime", "mov"}, ".m4v": {"video", "video/mp4", "mov"},
	".mkv": {"video", "video/x-matroska", "matroska"}, ".webm": {"video", "video/webm", "matroska"}, ".avi": {"video", "video/x-msvideo", "avi"},
	".mp3": {"audio", "audio/mpeg", "mp3"}, ".wav": {"audio", "audio/wav", "wav"}, ".m4a": {"audio", "audio/mp4", "mov"},
	".aac": {"audio", "audio/aac", "aac"}, ".ogg": {"audio", "audio/ogg", "ogg"}, ".flac": {"audio", "audio/flac", "flac"},
	".png": {"image", "image/png", "png_pipe"}, ".jpg": {"image", "image/jpeg", "jpeg_pipe"}, ".jpeg": {"image", "image/jpeg", "jpeg_pipe"}, ".webp": {"image", "image/webp", "webp_pipe"},
	".srt": {"subtitle", "application/x-subrip", "srt"}, ".ass": {"subtitle", "text/x-ssa", "ass"}, ".vtt": {"subtitle", "text/vtt", "webvtt"},
}

// NewAssets locks the single-writer namespace before removing abandoned staging files.
func NewAssets(ctx context.Context, repo *repository.ProjectRepository, store storage.Store, temporaryDir string, maxBytes, quota int64) (*Assets, error) {
	if repo == nil || store == nil || temporaryDir == "" || maxBytes < 1 || quota < 1 || maxBytes > config.MaxArtifactBytesLimit || quota > config.MaxArtifactBytesLimit {
		return nil, fmt.Errorf("invalid asset service configuration")
	}
	staging := filepath.Join(temporaryDir, "assets")
	if err := os.MkdirAll(staging, 0700); err != nil {
		return nil, fmt.Errorf("create asset staging directory: %w", err)
	}
	info, err := os.Lstat(staging)
	if err != nil {
		return nil, fmt.Errorf("inspect asset staging directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("asset staging path must be a directory")
	}
	lock, err := os.OpenFile(filepath.Join(staging, ".writer.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open asset writer lock: %w", err)
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("asset storage already has a writer: %w", err), lock.Close())
	}
	lease, err := workspaceID()
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	service := &Assets{repo: repo, store: store, staging: staging, lease: lease, maxBytes: maxBytes, quota: quota, slots: make(chan struct{}, 2), lock: lock, inflight: map[string]bool{}}
	if err = service.cleanupStaging(ctx); err != nil {
		return nil, errors.Join(err, service.Close())
	}
	local, ok := store.(*storage.Filesystem)
	if !ok {
		return service, nil
	}
	if err = local.CleanupIncomplete(ctx, "projects"); err != nil {
		return nil, errors.Join(err, service.Close())
	}
	return service, nil
}

func (s *Assets) cleanupStaging(ctx context.Context) error {
	entries, err := os.ReadDir(s.staging)
	if err != nil {
		return fmt.Errorf("list asset staging: %w", err)
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !assetStagingName.MatchString(entry.Name()) {
			continue
		}
		if err = os.RemoveAll(filepath.Join(s.staging, entry.Name())); err != nil {
			return fmt.Errorf("clean abandoned asset staging: %w", err)
		}
	}
	return nil
}

// Close is called after the recovery loop stops and waits for active transfers before releasing ownership.
func (s *Assets) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.active.Wait()
		s.closeErr = s.lock.Close()
	})
	return s.closeErr
}

func (s *Assets) beginUpload() error {
	select {
	case s.slots <- struct{}{}:
	default:
		return ErrAssetBusy
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		<-s.slots
		return storage.ErrClosed
	}
	s.active.Add(1)
	return nil
}

func (s *Assets) Upload(ctx context.Context, owner, projectID, name, expected string, source io.Reader) (project.Asset, error) {
	if _, err := s.repo.Get(ctx, owner, projectID); err != nil {
		return project.Asset{}, err
	}
	typ, ok := assetTypes[strings.ToLower(filepath.Ext(name))]
	if !ok || name == "" || len(name) > 255 || strings.ContainsAny(name, "/\\\x00\r\n") {
		return project.Asset{}, fmt.Errorf("%w: unsupported source filename or extension", project.ErrInvalid)
	}
	decoded, err := hex.DecodeString(expected)
	if expected != "" && (err != nil || len(decoded) != sha256.Size) {
		return project.Asset{}, fmt.Errorf("%w: expected SHA-256 must contain 64 hexadecimal characters", project.ErrInvalid)
	}
	if source == nil {
		return project.Asset{}, project.ErrInvalid
	}
	if err := s.beginUpload(); err != nil {
		return project.Asset{}, err
	}
	defer func() { <-s.slots; s.active.Done() }()
	folder, err := os.MkdirTemp(s.staging, "upload-"+s.lease+"-")
	if err != nil {
		return project.Asset{}, fmt.Errorf("create upload workspace: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(folder); err != nil {
			slog.ErrorContext(ctx, "clean source upload staging", "error", err)
		}
	}()
	filename := filepath.Join(folder, "source"+strings.ToLower(filepath.Ext(name)))
	size, digest, err := stageAsset(ctx, filename, typ, source, s.maxBytes)
	if err != nil {
		return project.Asset{}, err
	}
	if expected != "" && !strings.EqualFold(expected, digest) {
		return project.Asset{}, fmt.Errorf("%w: SHA-256 does not match the uploaded source", project.ErrInvalid)
	}
	media, err := renderer.New().InspectFile(ctx, filename, typ.demuxer)
	if err != nil {
		return project.Asset{}, fmt.Errorf("%w: inspect source: %w", project.ErrInvalid, err)
	}
	if err = validateAssetMedia(typ, media); err != nil {
		return project.Asset{}, err
	}
	id, err := workspaceID()
	if err != nil {
		return project.Asset{}, err
	}
	item := project.Asset{ID: id, ProjectID: projectID, Name: name, Kind: typ.kind, ContentType: typ.contentType, SizeBytes: size, SHA256: digest, Media: media, CreatedAt: time.Now().UTC(), Key: path.Join("projects", projectID, "assets", id, "source"+strings.ToLower(filepath.Ext(name))), State: "UPLOADING", Lease: s.lease}
	s.mu.Lock()
	s.inflight[id] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.inflight, id); s.mu.Unlock() }()
	if err = s.repo.ReserveAsset(ctx, owner, item, s.quota); err != nil {
		return project.Asset{}, err
	}
	if err = s.publish(ctx, filename, item); err != nil {
		return project.Asset{}, err
	}
	item.State = "READY"
	return item, nil
}

func stageAsset(ctx context.Context, filename string, typ assetType, source io.Reader, limit int64) (int64, string, error) {
	if typ.kind == "subtitle" && limit > 2<<20 {
		limit = 2 << 20
	}
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, "", fmt.Errorf("create staged asset: %w", err)
	}
	digest := sha256.New()
	size, copyErr := storage.CopyBounded(ctx, io.MultiWriter(file, digest), source, limit)
	if err = errors.Join(copyErr, file.Close()); err != nil {
		return size, "", fmt.Errorf("stage asset: %w", err)
	}
	if size == 0 {
		return 0, "", fmt.Errorf("%w: empty asset", project.ErrInvalid)
	}
	switch typ.kind {
	case "image":
		input, err := os.Open(filename)
		if err != nil {
			return 0, "", fmt.Errorf("inspect staged image: %w", err)
		}
		var header [512]byte
		n, readErr := io.ReadFull(input, header[:])
		if errors.Is(readErr, io.ErrUnexpectedEOF) {
			readErr = nil
		}
		if err = errors.Join(readErr, input.Close()); err != nil {
			return 0, "", fmt.Errorf("read staged image signature: %w", err)
		}
		_, contentType, valid := detectReferenceImageType(header[:n])
		if !valid || contentType != typ.contentType {
			return 0, "", fmt.Errorf("%w: image signature does not match filename", project.ErrInvalid)
		}
	case "subtitle":
		raw, err := os.ReadFile(filename) // Enforced separately at 2 MiB.
		if err != nil {
			return 0, "", fmt.Errorf("read bounded subtitle: %w", err)
		}
		if !utf8.Valid(raw) || strings.ContainsRune(string(raw), '\x00') {
			return 0, "", fmt.Errorf("%w: subtitles must be UTF-8 text", project.ErrInvalid)
		}
	}
	return size, hex.EncodeToString(digest.Sum(nil)), nil
}

func validateAssetMedia(typ assetType, info renderer.MediaInfo) error {
	expected := typ.kind
	if expected == "image" {
		expected = "video"
	}
	for _, stream := range info.Streams {
		if stream.Kind != expected || stream.Codec == "" {
			continue
		}
		if expected == "video" && (stream.Width < 1 || stream.Height < 1) {
			continue
		}
		if typ.kind == "subtitle" && stream.Packets < 1 {
			continue
		}
		if (typ.kind == "video" || typ.kind == "audio") && info.DurationSeconds <= 0 {
			return fmt.Errorf("%w: source duration is unavailable", project.ErrInvalid)
		}
		return nil
	}
	return fmt.Errorf("%w: file contains no supported %s stream", project.ErrInvalid, typ.kind)
}

func (s *Assets) publish(ctx context.Context, filename string, item project.Asset) error {
	file, err := os.Open(filename)
	if err != nil {
		return fmt.Errorf("open staged asset: %w", err)
	}
	err = errors.Join(s.store.Put(ctx, item.Key, file), file.Close())
	if err != nil {
		return fmt.Errorf("publish asset bytes: %w", err)
	}
	if err = s.repo.PublishAsset(ctx, item); err != nil {
		return fmt.Errorf("publish asset metadata: %w", err)
	}
	return nil
}

func (s *Assets) Get(ctx context.Context, owner, projectID, id string) (project.Asset, error) {
	if !project.ValidID(projectID) || !project.ValidID(id) {
		return project.Asset{}, project.ErrNotFound
	}
	return s.repo.Asset(ctx, owner, projectID, id)
}

func (s *Assets) List(ctx context.Context, owner, projectID, cursor string, limit int) (project.AssetPage, error) {
	owned, err := s.repo.AssetProjectOwned(ctx, owner, projectID)
	if err != nil {
		return project.AssetPage{}, err
	}
	if !owned {
		return project.AssetPage{}, project.ErrNotFound
	}
	if limit < 1 || limit > 100 || (cursor != "" && !project.ValidID(cursor)) {
		return project.AssetPage{}, project.ErrInvalid
	}
	return s.repo.Assets(ctx, owner, projectID, cursor, limit)
}

func (s *Assets) Open(ctx context.Context, owner, projectID, id string) (project.Asset, storage.Object, error) {
	item, err := s.Get(ctx, owner, projectID, id)
	if err != nil {
		return item, nil, err
	}
	object, err := s.store.Open(ctx, item.Key)
	if errors.Is(err, fs.ErrNotExist) {
		return item, nil, project.ErrNotFound
	}
	return item, object, err
}

func (s *Assets) Delete(ctx context.Context, owner, projectID, id string) error {
	if _, err := s.Get(ctx, owner, projectID, id); err != nil {
		return err
	}
	item, err := s.repo.BeginAssetDelete(ctx, owner, projectID, id, s.lease)
	if err != nil {
		return err
	}
	return s.discard(ctx, item)
}

func (s *Assets) discard(ctx context.Context, item project.Asset) error {
	claimed, err := s.repo.ClaimAssetDiscard(ctx, item)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	if err := s.store.Delete(ctx, item.Key); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove asset bytes: %w", err)
	}
	return s.repo.DiscardAsset(ctx, item)
}

// Recover finishes publication or deletion left behind by a previous writer process.
func (s *Assets) Recover(ctx context.Context) error {
	cursor := ""
	for {
		items, err := s.repo.RecoverableAssets(ctx, cursor)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.mu.Lock()
			active := s.inflight[item.ID]
			s.mu.Unlock()
			cursor = item.ID
			if active {
				continue
			}
			if err = s.recoverAsset(ctx, item); err != nil {
				slog.ErrorContext(ctx, "recover source asset", "asset_id", item.ID, "error", err)
			}
		}
	}
}

func (s *Assets) recoverAsset(ctx context.Context, item project.Asset) error {
	if item.State == "DELETING" || item.Lease == s.lease {
		return s.discard(ctx, item)
	}
	active, err := s.repo.AssetProjectActive(ctx, item.ProjectID)
	if err != nil {
		return err
	}
	if !active {
		return s.discard(ctx, item)
	}
	object, err := s.store.Open(ctx, item.Key)
	if errors.Is(err, fs.ErrNotExist) {
		return s.repo.DiscardAsset(ctx, item)
	}
	if err != nil {
		return err
	}
	digest := sha256.New()
	size, copyErr := storage.CopyBounded(ctx, digest, object, s.maxBytes)
	if err = errors.Join(copyErr, object.Close()); err != nil {
		return err
	}
	if size != item.SizeBytes || hex.EncodeToString(digest.Sum(nil)) != item.SHA256 {
		return s.discard(ctx, item)
	}
	return s.repo.PublishAsset(ctx, item)
}

func (s *Assets) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		recoveryCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := errors.Join(s.Recover(recoveryCtx), s.cleanupIdleStaging(recoveryCtx))
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "recover incomplete source assets", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Assets) cleanupIdleStaging(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.slots) != 0 {
		return nil
	}
	return s.cleanupStaging(ctx)
}
