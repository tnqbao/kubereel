package kubernetes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/task"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	RenderTaskLabel    = "kubereel.io/render-task"
	RenderAttemptLabel = "kubereel.io/render-attempt"
	renderSpecFilename = "task.json"
)

type RenderJobConfig struct {
	Namespace      string
	Image          string
	ServiceAccount string
	Architecture   string
	PullPolicy     corev1.PullPolicy
	TTLSeconds     int32
}

type RenderWorkload struct {
	Job  *batchv1.Job
	Spec *corev1.ConfigMap
}

func RenderJobName(taskID, attemptID string) string {
	digest := sha256.Sum256([]byte(taskID + "/" + attemptID))
	return "kr-render-" + hex.EncodeToString(digest[:24])
}

// RenderingWorkload builds an immutable, CPU-only Job and specification. The
// runner uses local scratch; worker HTTP transfer is added independently in R13.
func RenderingWorkload(item task.Task, cfg RenderJobConfig) (RenderWorkload, error) {
	if len(validation.IsDNS1123Label(cfg.Namespace)) != 0 || cfg.Image == "" || strings.ContainsAny(cfg.Image, " \t\r\n") || !isValidServiceAccountName(cfg.ServiceAccount) || cfg.TTLSeconds < 0 {
		return RenderWorkload{}, fmt.Errorf("invalid rendering Job configuration")
	}
	if cfg.Architecture == "" {
		cfg.Architecture = "amd64"
	}
	if cfg.Architecture != "amd64" && cfg.Architecture != "arm64" {
		return RenderWorkload{}, fmt.Errorf("unsupported rendering image architecture")
	}
	if cfg.PullPolicy == "" {
		cfg.PullPolicy = corev1.PullIfNotPresent
	}
	if !isValidPullPolicy(cfg.PullPolicy) {
		return RenderWorkload{}, fmt.Errorf("invalid rendering image pull policy")
	}
	if !project.ValidID(item.ID) || !project.ValidID(item.Attempt.ID) || item.ExecutionMode != "kubernetes" || item.Attempt.Spec.TaskID != item.ID || item.Attempt.Spec.AttemptID != item.Attempt.ID {
		return RenderWorkload{}, fmt.Errorf("invalid rendering task identity")
	}
	raw, err := json.Marshal(item.Attempt.Spec)
	if err != nil {
		return RenderWorkload{}, fmt.Errorf("encode Job specification: %w", err)
	}
	spec, err := renderer.DecodeTask(raw)
	if err != nil {
		return RenderWorkload{}, err
	}
	raw, err = json.Marshal(spec)
	if err != nil {
		return RenderWorkload{}, fmt.Errorf("encode canonical Job specification: %w", err)
	}
	name := RenderJobName(item.ID, item.Attempt.ID)
	labels := map[string]string{"app.kubernetes.io/name": "kubereel", "app.kubernetes.io/component": "renderer", RenderTaskLabel: item.ID, RenderAttemptLabel: item.Attempt.ID}
	immutable := true
	configMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: cfg.Namespace, Labels: labels}, Immutable: &immutable, Data: map[string]string{renderSpecFilename: string(raw)}}
	parallelism, backoff := int32(1), int32(0)
	deadline := int64(spec.Limits.TimeoutSeconds) + 120
	scratch := resource.NewQuantity(spec.Limits.ScratchBytes, resource.BinarySI)
	security := newContainerSecurityContext()
	security.ReadOnlyRootFilesystem = boolPtr(true)
	container := corev1.Container{
		Name: "render", Image: cfg.Image, ImagePullPolicy: cfg.PullPolicy,
		Command: []string{"kubereel"}, Args: []string{"render", "--task", "/scratch/task.json"}, WorkingDir: "/scratch",
		Env:             []corev1.EnvVar{{Name: config.EnvDataDir, Value: "/scratch"}, {Name: "TMPDIR", Value: "/scratch"}, {Name: config.EnvArtifactMaxBytes, Value: fmt.Sprint(spec.Limits.OutputBytes)}},
		SecurityContext: security,
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("256Mi"), corev1.ResourceEphemeralStorage: *scratch},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("1Gi"), corev1.ResourceEphemeralStorage: *scratch},
		},
		VolumeMounts: []corev1.VolumeMount{{Name: "scratch", MountPath: "/scratch"}, {Name: "spec", MountPath: "/scratch/task.json", SubPath: renderSpecFilename, ReadOnly: true}},
	}
	pod := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		ServiceAccountName:           cfg.ServiceAccount,
		AutomountServiceAccountToken: boolPtr(false),
		SecurityContext:              newPodSecurityContext(),
		NodeSelector:                 map[string]string{"kubernetes.io/os": "linux", "kubernetes.io/arch": cfg.Architecture},
		Containers:                   []corev1.Container{container},
		Volumes: []corev1.Volume{
			{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: scratch}}},
			{Name: "spec", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}},
		},
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: cfg.Namespace, Labels: labels},
		Spec: batchv1.JobSpec{
			Parallelism:             &parallelism,
			Completions:             &parallelism,
			BackoffLimit:            &backoff,
			ActiveDeadlineSeconds:   &deadline,
			TTLSecondsAfterFinished: &cfg.TTLSeconds,
			Template:                corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: pod},
		},
	}
	return RenderWorkload{Job: job, Spec: configMap}, nil
}

// CreateRenderingWorkload resolves a deterministic existing Job after an API
// timeout/retry and verifies ownership before creating its immutable ConfigMap.
// Durable task intent must already exist before this method is called.
func (c *RenderClients) CreateRenderingWorkload(ctx context.Context, item task.Task, cfg RenderJobConfig) (*batchv1.Job, error) {
	if c == nil || c.Jobs == nil || c.core == nil || cfg.Namespace != c.namespace {
		return nil, fmt.Errorf("render workload namespace does not match its client")
	}
	workload, err := RenderingWorkload(item, cfg)
	if err != nil {
		return nil, err
	}
	job, err := c.Jobs.Get(ctx, workload.Job.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		job, err = c.Jobs.Create(ctx, workload.Job, metav1.CreateOptions{})
	}
	if apierrors.IsAlreadyExists(err) {
		job, err = c.Jobs.Get(ctx, workload.Job.Name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, fmt.Errorf("create or resolve rendering Job: %w", err)
	}
	if job.UID == "" {
		return nil, fmt.Errorf("rendering Job has no API identity")
	}
	if job.Labels[RenderTaskLabel] != item.ID || job.Labels[RenderAttemptLabel] != item.Attempt.ID {
		return nil, fmt.Errorf("rendering Job identity conflict")
	}
	controller, block := true, true
	workload.Spec.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID, Controller: &controller, BlockOwnerDeletion: &block}}
	maps := c.core.ConfigMaps(c.namespace)
	stored, err := maps.Get(ctx, workload.Spec.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		stored, err = maps.Create(ctx, workload.Spec, metav1.CreateOptions{})
	}
	if apierrors.IsAlreadyExists(err) {
		stored, err = maps.Get(ctx, workload.Spec.Name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, fmt.Errorf("create or resolve render specification: %w", err)
	}
	if stored.Labels[RenderTaskLabel] != item.ID || stored.Labels[RenderAttemptLabel] != item.Attempt.ID || stored.Data[renderSpecFilename] != workload.Spec.Data[renderSpecFilename] || stored.Immutable == nil || !*stored.Immutable || !ownedByRenderJob(stored.OwnerReferences, job) {
		return nil, fmt.Errorf("render specification identity conflict")
	}
	return job, nil
}

func ownedByRenderJob(owners []metav1.OwnerReference, job *batchv1.Job) bool {
	for _, owner := range owners {
		if owner.UID == job.UID && owner.Name == job.Name && owner.Kind == "Job" && owner.APIVersion == "batch/v1" && owner.Controller != nil && *owner.Controller {
			return true
		}
	}
	return false
}
