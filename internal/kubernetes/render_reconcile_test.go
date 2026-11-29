package kubernetes

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tnqbao/kubereel/internal/database"
	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/task"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/fake"
	clienttest "k8s.io/client-go/testing"
)

func observedTaskFixture(t *testing.T) (*repository.RenderTasks, task.Task) {
	t.Helper()
	item, _ := renderWorkloadFixture()
	return persistObservedTask(t, item)
}

func persistObservedTask(t *testing.T, item task.Task) (*repository.RenderTasks, task.Task) {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "render.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	item.ProjectID, item.SceneID, item.Revision = strings.Repeat("c", 32), strings.Repeat("d", 32), 1
	item.State, item.Attempt.State, item.Attempt.Number = task.Draft, task.Draft, 1
	item.CreatedAt, item.UpdatedAt = time.Now().UTC(), time.Now().UTC()
	item.Attempt.Spec.OutputKey = task.OutputKey(item.ProjectID, item.SceneID, 1, item.ID, item.Attempt.ID)
	sourceID := strings.Repeat("e", 32)
	_, err = db.Exec(`INSERT INTO users(id,username,password_hash,created_at,updated_at) VALUES('fixture','admin','fixture','2026-11-30T00:00:00Z','2026-11-30T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	projects := repository.NewProjectRepository(db)
	parent := project.Project{ID: item.ProjectID, Spec: project.ProjectSpec{Name: "Observed", Settings: project.Settings{Width: 64, Height: 64, FPS: 24, AspectRatio: "1:1"}}, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt}
	if err = projects.Create(ctx, "fixture", parent); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO project_assets(id,project_id,name,state,size_bytes,sha256,storage_key) VALUES(?,?,'source.png','READY',?,?,'source.png')`, sourceID, parent.ID, item.Attempt.Spec.Inputs[0].SizeBytes, item.Attempt.Spec.Inputs[0].SHA256)
	if err != nil {
		t.Fatal(err)
	}
	scene := project.Scene{Revision: 1, ID: item.SceneID, ProjectID: parent.ID, Spec: project.SceneSpec{Name: "Observed scene", AssetIDs: []string{sourceID}, Settings: parent.Spec.Settings, DurationSeconds: 0.5}, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt}
	if _, err = projects.CreateScene(ctx, "fixture", 1, scene); err != nil {
		t.Fatal(err)
	}
	tasks := repository.NewRenderTasks(db)
	if err = tasks.Enqueue(ctx, "fixture", item); err != nil {
		t.Fatal(err)
	}
	item, err = tasks.Get(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	return tasks, item
}

func observedJobAndPod(item task.Task) (*batchv1.Job, *corev1.Pod) {
	controller := true
	labels := map[string]string{RenderTaskLabel: item.ID, RenderAttemptLabel: item.Attempt.ID}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: RenderJobName(item.ID, item.Attempt.ID), Namespace: "rendering", UID: types.UID("job-uid"), Labels: labels}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "render-pod", Namespace: job.Namespace, UID: types.UID("pod-uid"), Labels: labels, OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID, Controller: &controller}}}}
	return job, pod
}

func TestRenderReconcileAssignmentRestartAndNoDuplicateJobs(t *testing.T) {
	tasks, item := observedTaskFixture(t)
	job, pod := observedJobAndPod(item)
	client := fake.NewSimpleClientset(job, pod)
	reconciler := &RenderReconciler{Tasks: tasks, Jobs: client.BatchV1().Jobs(job.Namespace), Pods: client.CoreV1().Pods(job.Namespace)}
	ctx := context.Background()
	if err := reconciler.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := tasks.Get(ctx, item.ID)
	if err != nil || current.State != task.Queued || current.Attempt.JobUID != "job-uid" || current.Attempt.Node != "" {
		t.Fatalf("queued=%+v %v", current, err)
	}
	pod.Spec.NodeName = "node-a"
	pod.Status.Phase = corev1.PodRunning
	if _, err = client.CoreV1().Pods(job.Namespace).Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = reconciler.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	current, err = tasks.Get(ctx, item.ID)
	if err != nil || current.State != task.Running || current.Attempt.PodUID != "pod-uid" || current.Attempt.Node != "node-a" || current.StartedAt == nil {
		t.Fatalf("running=%+v %v", current, err)
	}
	restarted := &RenderReconciler{Tasks: tasks, Jobs: client.BatchV1().Jobs(job.Namespace), Pods: client.CoreV1().Pods(job.Namespace)}
	if err = restarted.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() == "create" {
			t.Fatal("observation recreated a Job")
		}
	}
	job.Status.Succeeded = 1
	if _, err = client.BatchV1().Jobs(job.Namespace).UpdateStatus(ctx, job, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = restarted.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	current, err = tasks.Get(ctx, item.ID)
	if err != nil || current.State != task.Failed || current.Output != nil || current.Error == nil || current.Error.Code != "output_unpublished" {
		t.Fatalf("Job success completed without publication: %+v %v", current, err)
	}
}

func TestRenderReconcileUIDAndPodReplacementFences(t *testing.T) {
	for _, mode := range []string{"job-uid", "pod-uid", "node", "missing"} {
		t.Run(mode, func(t *testing.T) {
			tasks, item := observedTaskFixture(t)
			job, pod := observedJobAndPod(item)
			pod.Spec.NodeName = "node-a"
			pod.Status.Phase = corev1.PodRunning
			client := fake.NewSimpleClientset(job, pod)
			ctx := context.Background()
			observer := &RenderReconciler{Tasks: tasks, Jobs: client.BatchV1().Jobs(job.Namespace), Pods: client.CoreV1().Pods(job.Namespace)}
			if err := observer.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			var err error
			switch mode {
			case "job-uid":
				job.UID = types.UID("other")
				_, err = client.BatchV1().Jobs(job.Namespace).Update(ctx, job, metav1.UpdateOptions{})
			case "pod-uid":
				pod.UID = types.UID("other")
				_, err = client.CoreV1().Pods(job.Namespace).Update(ctx, pod, metav1.UpdateOptions{})
			case "node":
				pod.Spec.NodeName = "other"
				_, err = client.CoreV1().Pods(job.Namespace).Update(ctx, pod, metav1.UpdateOptions{})
			case "missing":
				err = client.BatchV1().Jobs(job.Namespace).Delete(ctx, job.Name, metav1.DeleteOptions{})
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = observer.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			result, err := tasks.Get(ctx, item.ID)
			if err != nil || result.State != task.Failed || result.Output != nil {
				t.Fatalf("identity change was adopted: %+v %v", result, err)
			}
		})
	}
}

func TestRenderingWatchCancellationAndRestart(t *testing.T) {
	tasks, _ := observedTaskFixture(t)
	client := fake.NewSimpleClientset()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	watches := make(chan *watch.RaceFreeFakeWatcher, 8)
	client.PrependWatchReactor("jobs", func(clienttest.Action) (bool, watch.Interface, error) {
		w := watch.NewRaceFreeFake()
		watches <- w
		return true, w, nil
	})
	observer := &RenderReconciler{Tasks: tasks, Jobs: client.BatchV1().Jobs("rendering"), Pods: client.CoreV1().Pods("rendering")}
	stopped := make(chan struct{})
	go func() { defer close(stopped); observer.Run(ctx) }()
	var first *watch.RaceFreeFakeWatcher
	select {
	case first = <-watches:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	first.Stop()
	select {
	case <-watches:
	case <-ctx.Done():
		t.Fatal("closed watch was not restarted")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("watcher leaked after cancellation")
	}
}
