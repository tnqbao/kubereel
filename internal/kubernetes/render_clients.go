package kubernetes

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	batchclient "k8s.io/client-go/kubernetes/typed/batch/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
)

// RenderClients exposes the namespace-scoped resources needed by SQLite-owned
// rendering tasks. It does not depend on workflow CRDs, PVC placement or S3.
type RenderClients struct {
	Jobs      batchclient.JobInterface
	Pods      coreclient.PodInterface
	namespace string
	core      coreclient.CoreV1Interface
}

func NewRenderClientsFromCluster(namespace string) (*RenderClients, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("configure rendering Kubernetes client: %w", err)
	}
	return NewRenderClients(cfg, namespace)
}

// NewRenderClients accepts explicit REST configuration for controlled integration
// tests. Production uses the mounted in-cluster service-account identity.
func NewRenderClients(cfg *rest.Config, namespace string) (*RenderClients, error) {
	if cfg == nil || len(validation.IsDNS1123Label(namespace)) != 0 {
		return nil, fmt.Errorf("rendering requires REST configuration and a valid namespace")
	}
	scoped := rest.CopyConfig(cfg)
	scoped.UserAgent = rest.DefaultKubernetesUserAgent() + " kubereel-rendering"
	batch, err := batchclient.NewForConfig(scoped)
	if err != nil {
		return nil, fmt.Errorf("create rendering Job client: %w", err)
	}
	core, err := coreclient.NewForConfig(scoped)
	if err != nil {
		return nil, fmt.Errorf("create rendering Pod client: %w", err)
	}
	return &RenderClients{Jobs: batch.Jobs(namespace), Pods: core.Pods(namespace), namespace: namespace, core: core}, nil
}

// CheckAvailability is a bounded read-only probe. Kubernetes status errors and
// context cancellation remain inspectable by callers through error wrapping.
func (c *RenderClients) CheckAvailability(ctx context.Context) error {
	if c == nil || c.Jobs == nil || c.Pods == nil {
		return fmt.Errorf("rendering Kubernetes clients are unavailable")
	}
	probe, cancel := context.WithTimeout(ctx, clusterProbeTimeout)
	defer cancel()
	if _, err := c.Jobs.List(probe, metav1.ListOptions{Limit: 1}); err != nil {
		return fmt.Errorf("rendering Job access in namespace %q: %w", c.namespace, err)
	}
	if _, err := c.Pods.List(probe, metav1.ListOptions{Limit: 1}); err != nil {
		return fmt.Errorf("rendering Pod access in namespace %q: %w", c.namespace, err)
	}
	return nil
}
