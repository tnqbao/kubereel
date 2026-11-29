// Package task defines durable rendering tasks and their attempt lifecycle.
package task

import (
	"fmt"
	"path"
	"strconv"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
)

type State string

const (
	Draft     State = "DRAFT"
	Queued    State = "QUEUED"
	Scheduled State = "SCHEDULED"
	Running   State = "RUNNING"
	Uploading State = "UPLOADING"
	Completed State = "COMPLETED"
	Failed    State = "FAILED"
	Cancelled State = "CANCELLED"
	Retrying  State = "RETRYING"
)

func (s State) Terminal() bool { return s == Completed || s == Failed || s == Cancelled }

// CanTransition excludes completion: only validated publication can complete a task.
func CanTransition(from, to State, mode string) bool {
	if mode != "standalone" && mode != "kubernetes" {
		return false
	}
	switch from {
	case Draft, Queued, Scheduled, Running, Uploading, Retrying:
	default:
		return false
	}
	if to == Cancelled || to == Failed {
		return true
	}
	switch from {
	case Draft:
		return to == Queued
	case Queued:
		return to == Scheduled && mode == "kubernetes" || to == Running && mode == "standalone"
	case Scheduled:
		return to == Running && mode == "kubernetes"
	case Running:
		return to == Uploading
	case Retrying:
		return to == Queued
	default:
		return false
	}
}

type Failure struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Transient bool   `json:"transient"`
}

type Task struct {
	MaxAttempts   int        `json:"maxAttempts"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	ID            string     `json:"id"`
	ProjectID     string     `json:"projectId"`
	SceneID       string     `json:"sceneId"`
	Revision      int64      `json:"revision"`
	ExecutionMode string     `json:"executionMode"`
	State         State      `json:"state"`
	Attempt       Attempt    `json:"attempt"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	CompletedAt   *time.Time `json:"completedAt,omitempty"`
	Output        *Artifact  `json:"output,omitempty"`
	Error         *Failure   `json:"error,omitempty"`
}

type Attempt struct {
	Error       *Failure          `json:"error,omitempty"`
	ID          string            `json:"id"`
	Number      int               `json:"number"`
	State       State             `json:"state"`
	Spec        renderer.TaskSpec `json:"-"`
	JobName     string            `json:"jobName,omitempty"`
	JobUID      string            `json:"jobUid,omitempty"`
	PodUID      string            `json:"podUid,omitempty"`
	Node        string            `json:"node,omitempty"`
	Progress    int               `json:"progress"`
	StartedAt   *time.Time        `json:"startedAt,omitempty"`
	CompletedAt *time.Time        `json:"completedAt,omitempty"`
}

type Artifact struct {
	Key       string             `json:"-"`
	SHA256    string             `json:"sha256"`
	SizeBytes int64              `json:"sizeBytes"`
	Media     renderer.MediaInfo `json:"media"`
}

type Page struct {
	Items    []Task `json:"items"`
	Continue string `json:"continue,omitempty"`
}

type Assignment struct{ JobName, JobUID, PodUID, Node string }

func OutputKey(projectID, sceneID string, revision int64, taskID, attemptID string) string {
	return path.Join("projects", projectID, "scenes", sceneID, "revision-"+strconv.FormatInt(revision, 10), taskID, attemptID+".mp4")
}

func ValidateIdentity(item Task) error {
	for _, id := range []string{item.ID, item.ProjectID, item.SceneID, item.Attempt.ID} {
		if !project.ValidID(id) {
			return fmt.Errorf("%w: invalid rendering identity", project.ErrInvalid)
		}
	}
	if item.CreatedAt.IsZero() || item.UpdatedAt.Before(item.CreatedAt) || item.Revision < 1 {
		return fmt.Errorf("%w: invalid task revision or timestamps", project.ErrInvalid)
	}
	if item.MaxAttempts < 0 || item.MaxAttempts > 5 || item.Attempt.Number != 1 || item.State != Draft || item.Attempt.State != Draft {
		return fmt.Errorf("%w: invalid initial attempt", project.ErrInvalid)
	}
	if item.ExecutionMode != "standalone" && item.ExecutionMode != "kubernetes" {
		return fmt.Errorf("%w: invalid execution mode", project.ErrInvalid)
	}

	spec := item.Attempt.Spec
	if spec.TaskID != item.ID || spec.AttemptID != item.Attempt.ID || spec.OutputKey != OutputKey(item.ProjectID, item.SceneID, item.Revision, item.ID, item.Attempt.ID) {
		return fmt.Errorf("%w: task snapshot identity mismatch", project.ErrInvalid)
	}
	return nil
}
