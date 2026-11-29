package renderer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/tnqbao/kubereel/internal/storage"
)

var ErrIntegrity = errors.New("render input integrity mismatch")

// TaskSpec is the immutable, versioned boundary between the control plane and runner.
// Input keys belong to its scoped artifact store; credentials never appear here.
type TaskSpec struct {
	Version   int         `json:"version"`
	TaskID    string      `json:"taskId"`
	AttemptID string      `json:"attemptId"`
	Mode      string      `json:"mode"`
	Request   Request     `json:"request"`
	Inputs    []TaskInput `json:"inputs"`
	OutputKey string      `json:"outputKey"`
	Limits    TaskLimits  `json:"limits"`
}

type TaskInput struct {
	Key       string `json:"key"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
}

type TaskLimits struct {
	InputBytes     int64 `json:"inputBytes"`
	OutputBytes    int64 `json:"outputBytes"`
	ScratchBytes   int64 `json:"scratchBytes"`
	TimeoutSeconds int   `json:"timeoutSeconds"`
}

type TaskResult struct {
	TaskID    string    `json:"taskId"`
	AttemptID string    `json:"attemptId"`
	Mode      string    `json:"mode"`
	Output    TaskInput `json:"output"`
}

// DecodeTask rejects unknown fields, supplies explicit defaults and checks the full scope.
func DecodeTask(raw []byte) (TaskSpec, error) {
	var task TaskSpec
	if err := decodeSpec(raw, &task); err != nil {
		return task, err
	}
	if task.Mode == "" {
		task.Mode = "cpu"
	}
	if task.Limits.InputBytes == 0 {
		task.Limits.InputBytes = 2 << 30
	}
	if task.Limits.OutputBytes == 0 {
		task.Limits.OutputBytes = 1 << 30
	}
	if task.Limits.ScratchBytes == 0 {
		task.Limits.ScratchBytes = 4 << 30
	}
	if task.Limits.TimeoutSeconds == 0 {
		task.Limits.TimeoutSeconds = 1800
	}
	return task, validateTask(task)
}

func validateTask(task TaskSpec) error {
	if task.Version != 1 || !validTaskID(task.TaskID) || !validTaskID(task.AttemptID) || task.Mode != "cpu" {
		return fmt.Errorf("%w: task version, identity or execution backend", ErrInvalidRequest)
	}
	if err := ValidateRequest(task.Request); err != nil {
		return err
	}
	if err := ValidateOutputKey(task.OutputKey); err != nil {
		return err
	}
	limits := task.Limits
	if limits.InputBytes < 1 || limits.InputBytes > 2<<30 || limits.OutputBytes < 1024 || limits.OutputBytes > 1<<30 || limits.ScratchBytes < 1 || limits.ScratchBytes > 4<<30 || limits.TimeoutSeconds < 1 || limits.TimeoutSeconds > 7200 {
		return fmt.Errorf("%w: task limits exceed runner bounds", ErrInvalidRequest)
	}
	if len(task.Inputs) == 0 || len(task.Inputs) > MaxInputs+3 {
		return fmt.Errorf("%w: invalid task input count", ErrInvalidRequest)
	}
	inputs := make(map[string]TaskInput, len(task.Inputs))
	for _, item := range task.Inputs {
		_, duplicate := inputs[item.Key]
		digest, err := hex.DecodeString(item.SHA256)
		if duplicate || item.Key == task.OutputKey || item.SizeBytes < 1 || item.SizeBytes > 1<<30 || err != nil || len(digest) != sha256.Size || item.SHA256 != strings.ToLower(item.SHA256) {
			return fmt.Errorf("%w: invalid input identity, size or SHA-256", ErrInvalidRequest)
		}
		inputs[item.Key] = item
	}
	used := make(map[string]bool, len(inputs))
	var total int64
	for _, key := range InputKeys(task.Request) {
		item, found := inputs[key]
		if !found {
			return fmt.Errorf("%w: missing input integrity record", ErrInvalidRequest)
		}
		total += item.SizeBytes // Repeated references require separate staged copies.
		used[key] = true
	}
	if len(used) != len(inputs) || total > limits.InputBytes || total+limits.OutputBytes+(8<<20) > limits.ScratchBytes {
		return fmt.Errorf("%w: extra inputs or insufficient input/scratch budget", ErrInvalidRequest)
	}
	return nil
}

func validTaskID(id string) bool {
	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == 16 && id == strings.ToLower(id)
}

// InputKeys enumerates every staged copy, including repeated visual inputs.
func InputKeys(req Request) []string {
	keys := append([]string(nil), req.Inputs...)
	if req.AudioInput != "" {
		keys = append(keys, req.AudioInput)
	}
	if req.SubtitleInput != "" {
		keys = append(keys, req.SubtitleInput)
	}
	if req.Overlay != nil {
		keys = append(keys, req.Overlay.Input)
	}
	return keys
}

// RunTask freezes caller-owned data, verifies every staged input and only returns
// success after validated output publication. Durable task state belongs to the backend.
func (r *Renderer) RunTask(ctx context.Context, store storage.Store, spec TaskSpec) (TaskResult, error) {
	if store == nil {
		return TaskResult{}, fmt.Errorf("artifact storage is required")
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return TaskResult{}, fmt.Errorf("encode task snapshot: %w", err)
	}
	task, err := DecodeTask(raw)
	if err != nil {
		return TaskResult{}, err
	}
	return r.runValidatedTask(ctx, store, task)
}

func (r *Renderer) runValidatedTask(ctx context.Context, store storage.Store, task TaskSpec) (result TaskResult, runErr error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(task.Limits.TimeoutSeconds)*time.Second)
	defer cancel()
	logger := slog.With("task_id", task.TaskID, "attempt_id", task.AttemptID, "stage", "render", "mode", task.Mode)
	logger.InfoContext(ctx, "render task started")
	defer func() {
		if runErr != nil {
			logger.ErrorContext(ctx, "render task failed", "error", runErr)
		}
	}()
	scoped := newTaskStore(store, task)
	runner := *New()
	if r != nil {
		runner = *r
	}
	runner.OutputMaxBytes = task.Limits.OutputBytes
	if err := runner.Render(ctx, scoped, task.Request, task.OutputKey); err != nil {
		return result, err
	}
	result = TaskResult{TaskID: task.TaskID, AttemptID: task.AttemptID, Mode: task.Mode, Output: scoped.output}
	logger.InfoContext(ctx, "render task published", "size_bytes", result.Output.SizeBytes)
	return result, nil
}

func (r *Renderer) RunTaskFile(ctx context.Context, store storage.Store, key string) (TaskResult, error) {
	if store == nil {
		return TaskResult{}, fmt.Errorf("artifact storage is required")
	}
	raw, err := readBoundedRequest(ctx, store, key)
	if err != nil {
		return TaskResult{}, err
	}
	task, err := DecodeTask(raw)
	if err != nil {
		return TaskResult{}, err
	}
	return r.runValidatedTask(ctx, store, task)
}

func decodeSpec(raw []byte, target any) error {
	if len(raw) == 0 || len(raw) > maxRequestBytes {
		return fmt.Errorf("%w: specification must contain 1–%d bytes", ErrInvalidRequest, maxRequestBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: decode specification: %v", ErrInvalidRequest, err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing JSON data", ErrInvalidRequest)
	}
	return nil
}
