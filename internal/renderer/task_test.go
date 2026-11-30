package renderer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnqbao/kubereel/internal/storage"
)

func fixtureTask(key string, data []byte) TaskSpec {
	digest := sha256.Sum256(data)
	return TaskSpec{Version: 1, TaskID: strings.Repeat("a", 32), AttemptID: strings.Repeat("b", 32), Request: Request{Operation: OpRenderMP4, Inputs: []string{key}, DurationSeconds: 0.5, Width: 64, Height: 64, FPS: 24}, Inputs: []TaskInput{{Key: key, SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}}, OutputKey: "outputs/task.mp4"}
}

func TestTaskScopeAndLimits(t *testing.T) {
	good := fixtureTask("source.mp4", []byte("fixture"))
	raw, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := DecodeTask(raw)
	if err != nil || canonical.Mode != "cpu" || canonical.Limits.TimeoutSeconds != 1800 {
		t.Fatalf("defaults=%+v error=%v", canonical, err)
	}
	mutations := map[string]func(*TaskSpec){
		"version":        func(v *TaskSpec) { v.Version = 2 },
		"identity":       func(v *TaskSpec) { v.TaskID = "../invalid" },
		"gpu":            func(v *TaskSpec) { v.Mode = "nvidia" },
		"missing":        func(v *TaskSpec) { v.Inputs = nil },
		"duplicate":      func(v *TaskSpec) { v.Inputs = append(v.Inputs, v.Inputs[0]) },
		"extra":          func(v *TaskSpec) { i := v.Inputs[0]; i.Key = "extra.mp4"; v.Inputs = append(v.Inputs, i) },
		"digest":         func(v *TaskSpec) { v.Inputs[0].SHA256 = "bad" },
		"in-place":       func(v *TaskSpec) { v.OutputKey = v.Inputs[0].Key },
		"input-budget":   func(v *TaskSpec) { v.Limits.InputBytes = 1 },
		"scratch-budget": func(v *TaskSpec) { v.Limits.ScratchBytes = 1024 },
		"timeout":        func(v *TaskSpec) { v.Limits.TimeoutSeconds = 7201 },
		"output-budget":  func(v *TaskSpec) { v.Limits.OutputBytes = 2 << 30 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			var spec TaskSpec
			if err := json.Unmarshal(raw, &spec); err != nil {
				t.Fatal(err)
			}
			mutate(&spec)
			encoded, _ := json.Marshal(spec)
			if _, err := DecodeTask(encoded); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("accepted invalid task: %v", err)
			}
		})
	}
	for _, raw := range [][]byte{[]byte(`{"version":1,"credentials":"secret"}`), append(raw, []byte(" {}")...)} {
		if _, err := DecodeTask(raw); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("accepted invalid JSON: %v", err)
		}
	}
	repeated := canonical
	repeated.Request.Inputs = []string{"source.mp4", "source.mp4"}
	repeated.Request.Operation = OpMerge
	repeated.Request.DurationSeconds = 0
	repeated.Limits.InputBytes = good.Inputs[0].SizeBytes
	if err := validateTask(repeated); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("repeated copies escaped budget: %v", err)
	}
}

func TestTaskStoreFencesAndIntegrity(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	original := []byte("expected input")
	if err := store.Put(ctx, "source.mp4", bytes.NewReader(original)); err != nil {
		t.Fatal(err)
	}
	spec := fixtureTask("source.mp4", original)
	spec.Limits.OutputBytes = 4
	scope := newTaskStore(store, spec)
	if _, err := scope.Open(ctx, "unrelated.mp4"); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatal(err)
	}
	if err := scope.Delete(ctx, "source.mp4"); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatal(err)
	}
	if err := scope.Put(ctx, "unrelated.mp4", strings.NewReader("test")); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatal(err)
	}
	if err := scope.Put(ctx, spec.OutputKey, strings.NewReader("too long")); !errors.Is(err, storage.ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := store.Open(ctx, spec.OutputKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized output became visible: %v", err)
	}
	if err := scope.Put(ctx, spec.OutputKey, strings.NewReader("test")); err != nil {
		t.Fatal(err)
	}
	if err := scope.Put(ctx, spec.OutputKey, strings.NewReader("test")); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatal(err)
	}
	if scope.output.SizeBytes != 4 || len(scope.output.SHA256) != 64 {
		t.Fatal("missing output integrity")
	}
	object, err := scope.Open(ctx, "source.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := object.Seek(0, 0); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatal(err)
	}
	if err := object.Close(); !errors.Is(err, ErrIntegrity) {
		t.Fatal("incomplete source was accepted")
	}
	if err := store.Put(ctx, "source.mp4", strings.NewReader("modified input")); err != nil {
		t.Fatal(err)
	}
	object, err = scope.Open(ctx, "source.mp4")
	if err != nil {
		t.Fatal(err)
	}
	var copy bytes.Buffer
	if _, err := storage.CopyBounded(ctx, &copy, object, 1024); err != nil {
		t.Fatal(err)
	}
	if err := object.Close(); !errors.Is(err, ErrIntegrity) {
		t.Fatal("same-size source mutation was accepted")
	}
}

func TestRunnerRealMediaIntegrityCleanupAndCancellation(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " required")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store := newTestStore(t)
	root := t.TempDir()
	input := filepath.Join(root, "input.mp4")
	runFFmpegTestHelper(t, "-f", "lavfi", "-i", "color=blue:s=64x64:r=24:d=1", "-threads", "1", "-c:v", "libx264", input)
	data, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, "source.mp4", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	task := fixtureTask("source.mp4", data)
	runner := New()
	runner.TempDir = t.TempDir()
	result, err := runner.RunTask(ctx, store, task)
	if err != nil || result.Output.SizeBytes < 1024 || len(result.Output.SHA256) != 64 || result.Mode != "cpu" {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	if task.Limits.OutputBytes != 0 || task.Mode != "" {
		t.Fatal("runner mutated caller-owned task")
	}
	if err := ValidateMP4(ctx, store, result.Output.Key); err != nil {
		t.Fatal(err)
	}
	assertScratchEmpty(t, runner.TempDir)
	output, err := store.Open(ctx, result.Output.Key)
	if err != nil {
		t.Fatal(err)
	}
	var saved bytes.Buffer
	if _, err := storage.CopyBounded(ctx, &saved, output, 64<<20); err != nil {
		t.Fatal(err)
	}
	output.Close()
	digest := sha256.Sum256(saved.Bytes())
	if result.Output.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("reported digest differs from published bytes")
	}
	task.Inputs[0].SHA256 = strings.Repeat("0", 64)
	if _, err := runner.RunTask(ctx, store, task); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("bad digest: %v", err)
	}
	assertScratchEmpty(t, runner.TempDir)
	// An unsuccessful re-render cannot replace an already published artifact.
	output, err = store.Open(ctx, result.Output.Key)
	if err != nil {
		t.Fatal(err)
	}
	var kept bytes.Buffer
	storage.CopyBounded(ctx, &kept, output, 64<<20)
	output.Close()
	if !bytes.Equal(saved.Bytes(), kept.Bytes()) {
		t.Fatal("failed task replaced previous output")
	}
	task = fixtureTask("source.mp4", data)
	task.Limits.OutputBytes = 1024
	task.OutputKey = "outputs/too-small.mp4"
	if _, err := runner.RunTask(ctx, store, task); !errors.Is(err, storage.ErrTooLarge) {
		t.Fatalf("output cap: %v", err)
	}
	if _, err := store.Open(ctx, task.OutputKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("oversized output published")
	}
	assertScratchEmpty(t, runner.TempDir)
	script := filepath.Join(root, "slow-ffmpeg")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	runner.FFmpegPath = script
	task = fixtureTask("source.mp4", data)
	task.Limits.TimeoutSeconds = 1
	if _, err := runner.RunTask(ctx, store, task); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	assertScratchEmpty(t, runner.TempDir)
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := runner.RunTask(cancelled, store, task); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func assertScratchEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("scratch leaked: %v %v", entries, err)
	}
}
