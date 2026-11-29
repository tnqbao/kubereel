package kubernetes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tnqbao/kubereel/internal/renderer"
	"github.com/tnqbao/kubereel/internal/task"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

func TestRenderingJobOnKubernetes(t *testing.T) {
	if os.Getenv("KUBEREEL_RENDER_INTEGRATION") != "1" {
		t.Skip("requires an explicitly configured disposable Kubernetes cluster")
	}
	imageName := os.Getenv("KUBEREEL_RENDER_IMAGE")
	if imageName == "" {
		t.Fatal("KUBEREEL_RENDER_IMAGE is required")
	}
	if os.Getenv("KUBECONFIG") == "" {
		t.Fatal("an explicit disposable-cluster KUBECONFIG is required")
	}
	restCfg, err := clientcmd.BuildConfigFromFlags("", os.Getenv("KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	namespace := "kr-render-" + time.Now().UTC().Format("150405")
	_, err = cluster.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		if err := cluster.CoreV1().Namespaces().Delete(cleanup, namespace, metav1.DeleteOptions{}); err != nil {
			t.Error(err)
		}
	}()
	_, err = cluster.CoreV1().ServiceAccounts(namespace).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "render"}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var pngSource bytes.Buffer
	if err = png.Encode(&pngSource, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(pngSource.Bytes())
	item, cfg := renderWorkloadFixture()
	cfg.Namespace, cfg.Image, cfg.PullPolicy = namespace, imageName, corev1.PullNever
	item.Attempt.Spec.Inputs[0].SizeBytes = int64(pngSource.Len())
	item.Attempt.Spec.Inputs[0].SHA256 = hex.EncodeToString(digest[:])
	item.Attempt.Spec.Limits = renderer.TaskLimits{InputBytes: 1 << 20, OutputBytes: 1 << 20, ScratchBytes: 128 << 20, TimeoutSeconds: 60}
	tasks, item := persistObservedTask(t, item)
	workload, err := RenderingWorkload(item, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Test-only media is injected as a read-only ConfigMap file. Production workers
	// will download task-scoped assets over HTTP in R13; no shared PVC is used.
	workload.Spec.BinaryData = map[string][]byte{"source.png": pngSource.Bytes()}
	workload.Job.Spec.Template.Spec.Containers[0].VolumeMounts = append(workload.Job.Spec.Template.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "spec", MountPath: "/scratch/source.png", SubPath: "source.png", ReadOnly: true})
	scoped, err := NewRenderClients(restCfg, namespace)
	if err != nil {
		t.Fatal(err)
	}
	job, err := scoped.Jobs.Create(ctx, workload.Job, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	controller := true
	workload.Spec.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID, Controller: &controller}}
	if _, err = cluster.CoreV1().ConfigMaps(namespace).Create(ctx, workload.Spec, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	observer := &RenderReconciler{Tasks: tasks, Jobs: scoped.Jobs, Pods: scoped.Pods}
	go func() { defer close(watchDone); observer.Run(watchCtx) }()
	defer func() { stopWatch(); <-watchDone }()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		observed, err := scoped.Jobs.Get(ctx, job.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if observed.Status.Succeeded > 0 {
			break
		}
		if observed.Status.Failed > 0 {
			t.Fatalf("render Job failed: %+v", observed.Status)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	pods, err := scoped.Pods.List(ctx, metav1.ListOptions{LabelSelector: RenderTaskLabel + "=" + item.ID})
	if err != nil || len(pods.Items) != 1 {
		t.Fatalf("render Pods=%d error=%v", len(pods.Items), err)
	}
	pod := pods.Items[0]
	if pod.Spec.NodeName == "" || pod.Status.Phase != corev1.PodSucceeded {
		t.Fatal("rendering did not execute on a scheduled node")
	}
	logs, err := scoped.Pods.GetLogs(pod.Name, &corev1.PodLogOptions{Container: "render"}).DoRaw(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var result renderer.TaskResult
	for _, line := range strings.Split(string(logs), "\n") {
		var candidate renderer.TaskResult
		if json.Unmarshal([]byte(line), &candidate) == nil && candidate.TaskID == item.ID && candidate.Output.SizeBytes > 0 {
			result = candidate
		}
	}
	if result.AttemptID != item.Attempt.ID || result.Output.SizeBytes < 1024 || len(result.Output.SHA256) != 64 || result.Mode != "cpu" {
		t.Fatalf("runner result missing: %s", logs)
	}
	for {
		state, err := tasks.Get(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state.State == task.Failed && state.Error != nil && state.Error.Code == "output_unpublished" {
			break
		}
		if state.State == task.Completed {
			t.Fatal("reconciler completed an unpublished fixture output")
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	t.Log("SQLite reconciler persisted Job/Pod identity and rejected completion without backend publication")
	t.Logf("CPU rendering Job succeeded on %s; output=%d bytes, SHA-256=%s; no worker PVC", pod.Spec.NodeName, result.Output.SizeBytes, result.Output.SHA256)
}
