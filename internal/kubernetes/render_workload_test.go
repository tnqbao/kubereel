package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tnqbao/kubereel/internal/config"
	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/task"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	clienttest "k8s.io/client-go/testing"
)

func renderWorkloadFixture() (task.Task, RenderJobConfig) {
	id, attempt := strings.Repeat("a", 32), strings.Repeat("b", 32)
	return task.Task{ID: id, ExecutionMode: "kubernetes", Attempt: task.Attempt{ID: attempt, Spec: renderer.TaskSpec{Version: 1, TaskID: id, AttemptID: attempt, Request: renderer.Request{Operation: renderer.OpRenderMP4, Inputs: []string{"source.png"}, Width: 64, Height: 64, FPS: 24, DurationSeconds: 0.5}, Inputs: []renderer.TaskInput{{Key: "source.png", SizeBytes: 90, SHA256: strings.Repeat("c", 64)}}, OutputKey: "output.mp4"}}}, RenderJobConfig{Namespace: "rendering", Image: "kubereel:fixture", ServiceAccount: "render", TTLSeconds: 300}
}

func TestRenderingWorkloadBoundsAndIsolation(t *testing.T) {
	item, cfg := renderWorkloadFixture()
	workload, err := RenderingWorkload(item, cfg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := RenderingWorkload(item, cfg)
	if err != nil || again.Job.Name != workload.Job.Name {
		t.Fatal("non-deterministic Job identity")
	}
	pod := workload.Job.Spec.Template.Spec
	if len(pod.Containers) != 1 || len(pod.InitContainers) != 0 || pod.Affinity != nil || pod.NodeName != "" {
		t.Fatal("rendering requires one independently scheduled container")
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken || pod.SecurityContext.RunAsUser == nil || *pod.SecurityContext.RunAsUser != 10001 {
		t.Fatal("unsafe Pod identity")
	}
	container := pod.Containers[0]
	if container.SecurityContext.ReadOnlyRootFilesystem == nil || !*container.SecurityContext.ReadOnlyRootFilesystem || *container.SecurityContext.AllowPrivilegeEscalation {
		t.Fatal("unsafe renderer security context")
	}
	if strings.Join(container.Command, " ") != "kubereel" || strings.Join(container.Args, " ") != "render --task /scratch/task.json" {
		t.Fatal("unexpected render executable")
	}
	foundRoot := false
	for _, env := range container.Env {
		foundRoot = foundRoot || env.Name == config.EnvDataDir && env.Value == "/scratch"
	}
	if !foundRoot {
		t.Fatal("runner storage root is not its scratch volume")
	}
	for _, volume := range pod.Volumes {
		if volume.PersistentVolumeClaim != nil || volume.HostPath != nil || volume.Secret != nil {
			t.Fatal("rendering depends on shared credentials or host storage")
		}
	}
	if pod.Volumes[0].EmptyDir == nil || pod.Volumes[0].EmptyDir.SizeLimit == nil || container.Resources.Limits.Cpu().IsZero() || container.Resources.Limits.Memory().IsZero() || container.Resources.Limits.StorageEphemeral().IsZero() {
		t.Fatal("unbounded rendering resources")
	}
	if *workload.Job.Spec.BackoffLimit != 0 || *workload.Job.Spec.Parallelism != 1 || *workload.Job.Spec.ActiveDeadlineSeconds != 1920 {
		t.Fatal("Job retry/deadline bounds lost")
	}
	if workload.Spec.Immutable == nil || !*workload.Spec.Immutable {
		t.Fatal("mutable task specification")
	}
	var spec renderer.TaskSpec
	if err = json.Unmarshal([]byte(workload.Spec.Data[renderSpecFilename]), &spec); err != nil || spec.TaskID != item.ID || spec.Limits.ScratchBytes != 4<<30 {
		t.Fatal("invalid canonical snapshot")
	}
	next := item
	next.Attempt.ID = strings.Repeat("d", 32)
	next.Attempt.Spec.AttemptID = next.Attempt.ID
	different, err := RenderingWorkload(next, cfg)
	if err != nil || different.Job.Name == workload.Job.Name {
		t.Fatal("attempt identities share a Job")
	}
}

func TestRenderWorkloadCreationIsIdempotentAndFenced(t *testing.T) {
	item, cfg := renderWorkloadFixture()
	client := fake.NewSimpleClientset()
	client.PrependReactor("create", "jobs", func(action clienttest.Action) (bool, runtime.Object, error) {
		job := action.(clienttest.CreateAction).GetObject().(*batchv1.Job)
		job.UID = types.UID("fixture-job-uid")
		return false, nil, nil
	})
	scoped := &RenderClients{Jobs: client.BatchV1().Jobs(cfg.Namespace), Pods: client.CoreV1().Pods(cfg.Namespace), core: client.CoreV1(), namespace: cfg.Namespace}
	first, err := scoped.CreateRenderingWorkload(context.Background(), item, cfg)
	if err != nil {
		t.Fatal(err)
	}
	second, err := scoped.CreateRenderingWorkload(context.Background(), item, cfg)
	if err != nil || first.UID != second.UID {
		t.Fatalf("idempotence failed: %v", err)
	}
	jobs, err := client.BatchV1().Jobs(cfg.Namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil || len(jobs.Items) != 1 {
		t.Fatal("duplicate Jobs created")
	}
	maps, err := client.CoreV1().ConfigMaps(cfg.Namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil || len(maps.Items) != 1 || !ownedByRenderJob(maps.Items[0].OwnerReferences, first) {
		t.Fatal("specification not owned by its Job")
	}
	changed := maps.Items[0].DeepCopy()
	changed.Data[renderSpecFilename] = "{}"
	if _, err = client.CoreV1().ConfigMaps(cfg.Namespace).Update(context.Background(), changed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = scoped.CreateRenderingWorkload(context.Background(), item, cfg); err == nil {
		t.Fatal("adopted a mismatched snapshot")
	}
	first.Labels[RenderAttemptLabel] = strings.Repeat("f", 32)
	if _, err = client.BatchV1().Jobs(cfg.Namespace).Update(context.Background(), first, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = scoped.CreateRenderingWorkload(context.Background(), item, cfg); err == nil {
		t.Fatal("adopted a different attempt")
	}
	cfg.Namespace = "different"
	if _, err = scoped.CreateRenderingWorkload(context.Background(), item, cfg); err == nil {
		t.Fatal("crossed namespace boundary")
	}
}

func TestRenderJobAPIFailurePreservesCause(t *testing.T) {
	item, cfg := renderWorkloadFixture()
	client := fake.NewSimpleClientset()
	denied := apierrors.NewForbidden(schema.GroupResource{Group: "batch", Resource: "jobs"}, "fixture", errors.New("fixture role denied"))
	client.PrependReactor("get", "jobs", func(clienttest.Action) (bool, runtime.Object, error) { return true, nil, denied })
	scoped := &RenderClients{Jobs: client.BatchV1().Jobs(cfg.Namespace), core: client.CoreV1(), namespace: cfg.Namespace}
	if _, err := scoped.CreateRenderingWorkload(context.Background(), item, cfg); !apierrors.IsForbidden(err) {
		t.Fatalf("API cause lost: %v", err)
	}
}
