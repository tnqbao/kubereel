package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/tnqbao/kubereel/internal/project"
	"github.com/tnqbao/kubereel/internal/repository"
	"github.com/tnqbao/kubereel/internal/task"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
)

// RenderReconciler observes infrastructure for durable SQLite tasks. Admission
// creates Jobs separately; a successful Job never publishes an artifact here.
type RenderReconciler struct {
	Tasks *repository.RenderTasks
	Jobs  Jobs
	Pods  coreclient.PodInterface
}

func (r *RenderReconciler) Reconcile(ctx context.Context) error {
	if r == nil || r.Tasks == nil || r.Jobs == nil || r.Pods == nil {
		return fmt.Errorf("invalid rendering reconciler configuration")
	}
	jobs, err := r.managedJobs(ctx)
	if err != nil {
		return err
	}
	cursor := ""
	for {
		items, err := r.Tasks.Unfinished(ctx, "kubernetes", cursor)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			cursor = item.ID
			if err = r.observe(ctx, item, jobs[RenderJobName(item.ID, item.Attempt.ID)]); err != nil && !errors.Is(err, project.ErrConflict) {
				return err
			}
		}
	}
}

func (r *RenderReconciler) observe(ctx context.Context, item task.Task, job *batchv1.Job) error {
	if job == nil && item.Attempt.JobUID == "" {
		return nil
	}
	if job == nil {
		return r.fail(ctx, item, "job_missing", "previously observed rendering Job is missing", true)
	}
	var err error
	if job.UID == "" || job.Labels[RenderTaskLabel] != item.ID || job.Labels[RenderAttemptLabel] != item.Attempt.ID || (item.Attempt.JobUID != "" && item.Attempt.JobUID != string(job.UID)) {
		return r.fail(ctx, item, "job_identity", "rendering Job identity does not match its persisted attempt", false)
	}
	if err = r.bindJob(ctx, &item, job); err != nil {
		return err
	}
	pods, err := r.Pods.List(ctx, metav1.ListOptions{LabelSelector: RenderTaskLabel + "=" + item.ID + "," + RenderAttemptLabel + "=" + item.Attempt.ID})
	if err != nil {
		return fmt.Errorf("observe rendering Pods: %w", err)
	}
	pod, err := renderPod(item, job, pods.Items)
	if err != nil {
		return r.fail(ctx, item, "pod_identity", err.Error(), true)
	}
	if err = r.observePod(ctx, &item, job, pod); err != nil {
		return err
	}
	if job.Status.Failed > 0 {
		return r.fail(ctx, item, "job_failed", "rendering Job failed; inspect its Pod diagnostics", false)
	}
	if job.Status.Succeeded > 0 {
		return r.fail(ctx, item, "output_unpublished", "rendering Job succeeded without a published backend artifact", false)
	}
	return nil
}

func renderPod(item task.Task, job *batchv1.Job, pods []corev1.Pod) (*corev1.Pod, error) {
	var candidate *corev1.Pod
	count := 0
	for i := range pods {
		pod := &pods[i]
		if !ownedByRenderJob(pod.OwnerReferences, job) {
			continue
		}
		if item.Attempt.PodUID != "" && string(pod.UID) == item.Attempt.PodUID {
			return pod, nil
		}
		candidate = pod
		count++
	}
	if count == 0 {
		return nil, nil
	}
	if item.Attempt.PodUID != "" {
		return nil, fmt.Errorf("a different Pod replaced the persisted rendering identity")
	}
	if count > 1 {
		return nil, fmt.Errorf("multiple Pods claim the rendering attempt")
	}
	return candidate, nil
}

func (r *RenderReconciler) observePod(ctx context.Context, item *task.Task, job *batchv1.Job, pod *corev1.Pod) error {
	if pod == nil {
		return nil
	}
	if pod.UID == "" {
		return fmt.Errorf("observed rendering Pod has no UID")
	}
	if pod.Status.Phase == corev1.PodFailed {
		return r.fail(ctx, *item, "pod_failed", "rendering Pod failed: "+pod.Status.Reason, pod.Status.Reason == "Evicted" || pod.Status.Reason == "NodeLost")
	}
	if pod.Spec.NodeName == "" {
		return nil
	}
	if item.Attempt.Node != "" && item.Attempt.Node != pod.Spec.NodeName {
		return r.fail(ctx, *item, "node_identity", "a rendering Pod cannot migrate between nodes", true)
	}
	if item.State == task.Uploading {
		return nil
	}
	assignment := task.Assignment{JobName: job.Name, JobUID: string(job.UID), PodUID: string(pod.UID), Node: pod.Spec.NodeName}
	if err := r.Tasks.Assign(ctx, item.ID, item.Attempt.ID, assignment); err != nil {
		return err
	}
	if err := r.moveObserved(ctx, item, task.Queued, task.Scheduled, true); err != nil {
		return err
	}
	return r.moveObserved(ctx, item, task.Scheduled, task.Running, pod.Status.Phase == corev1.PodRunning || pod.Status.Phase == corev1.PodSucceeded)
}

func (r *RenderReconciler) fail(ctx context.Context, item task.Task, code, message string, transient bool) error {
	return r.Tasks.Transition(ctx, item.ID, item.Attempt.ID, item.State, task.Failed, &task.Failure{Code: code, Message: message, Transient: transient})
}

// Run relists at startup and periodically, while watch events accelerate refresh.
// Interrupted/expired watches are recreated with bounded backoff and cancellation.
func (r *RenderReconciler) Run(ctx context.Context) {
	if r == nil || r.Tasks == nil || r.Jobs == nil || r.Pods == nil {
		slog.Error("invalid rendering reconciler configuration")
		return
	}
	for ctx.Err() == nil {
		err := r.watchCycle(ctx)
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "watch rendering workloads", "error", err)
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (r *RenderReconciler) watchCycle(ctx context.Context) error {
	timeout := int64(30)
	options := metav1.ListOptions{LabelSelector: RenderTaskLabel, TimeoutSeconds: &timeout}
	jobs, err := r.Jobs.Watch(ctx, options)
	if err != nil {
		return fmt.Errorf("watch rendering Jobs: %w", err)
	}
	defer jobs.Stop()
	pods, err := r.Pods.Watch(ctx, options)
	if err != nil {
		return fmt.Errorf("watch rendering Pods: %w", err)
	}
	defer pods.Stop()
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	for {
		if err = r.Reconcile(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, open := <-jobs.ResultChan():
			if !open || event.Type == watch.Error {
				return fmt.Errorf("rendering Job watch interrupted")
			}
		case event, open := <-pods.ResultChan():
			if !open || event.Type == watch.Error {
				return fmt.Errorf("rendering Pod watch interrupted")
			}
		case <-ticker.C:
		}
	}
}

func (r *RenderReconciler) bindJob(ctx context.Context, item *task.Task, job *batchv1.Job) error {
	if item.Attempt.JobUID != "" || item.State != task.Queued {
		return nil
	}
	if err := r.Tasks.Assign(ctx, item.ID, item.Attempt.ID, task.Assignment{JobName: job.Name, JobUID: string(job.UID)}); err != nil {
		return err
	}
	item.Attempt.JobName, item.Attempt.JobUID = job.Name, string(job.UID)
	return nil
}
func (r *RenderReconciler) moveObserved(ctx context.Context, item *task.Task, from, to task.State, observed bool) error {
	if item.State != from || !observed {
		return nil
	}
	if err := r.Tasks.Transition(ctx, item.ID, item.Attempt.ID, from, to, nil); err != nil {
		return err
	}
	item.State = to
	return nil
}

func (r *RenderReconciler) managedJobs(ctx context.Context) (map[string]*batchv1.Job, error) {
	jobs := map[string]*batchv1.Job{}
	cursor := ""
	for {
		pageCtx, cancel := context.WithTimeout(ctx, clusterProbeTimeout)
		page, err := r.Jobs.List(pageCtx, metav1.ListOptions{LabelSelector: RenderTaskLabel, Limit: 100, Continue: cursor})
		cancel()
		if err != nil {
			return nil, fmt.Errorf("relist rendering Jobs: %w", err)
		}
		for i := range page.Items {
			job := &page.Items[i]
			jobs[job.Name] = job
		}
		cursor = page.Continue
		if cursor == "" {
			return jobs, nil
		}
	}
}
