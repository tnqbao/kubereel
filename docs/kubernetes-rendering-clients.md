# Kubernetes rendering client foundation

R09 reuses the official client-go dependency and existing bootstrap infrastructure to expose Job and Pod clients scoped to one validated namespace. The rendering client itself requires neither workflow CRDs, shared worker PVC mounts nor S3. Production configuration comes from Kubernetes' mounted in-cluster service-account identity; no manual credential configuration is introduced.

A copied REST configuration receives a rendering user agent without mutating caller configuration. Namespace validation rejects empty, invalid or cluster-wide resource scopes. The exposed Job/Pod interfaces are bound to that namespace. NewRenderClients accepts explicit REST configuration for controlled tests; NewRenderClientsFromCluster uses the official in-cluster loader.

CheckAvailability performs read-only Job and Pod lists with a ten-second deadline and one-item limits. It preserves Kubernetes status errors and context cancellation through wrapping. Missing RBAC permissions produce an error identifying the resource and namespace, rather than reporting a successful connection. The probe needs only namespaced list permissions; it does not read Secrets, Nodes or Namespaces, request cluster-admin, create workloads or access media.

The existing controller bootstrap now shares the same typed client construction and availability probe. Its legacy CRD workflow/storage checks remain during incremental migration. They do not become dependencies of the new rendering client. Removing legacy orchestration is coordinated with its replacement; R09 does not claim the entire running Kubernetes control plane is already free of CRDs or worker storage binding.

SQLite remains authoritative for scene tasks. R10 creates deterministic rendering Jobs, R11 reconciles their status, R12 controls admission and R13 connects task-scoped HTTP artifact transport. Kubernetes-mode scene submission remains unavailable until those execution boundaries are established. Node discovery remains optional R15 functionality.

Tests verify real client-go HTTP resource paths and namespace scope, authentication propagation using a synthetic fixture, unchanged caller configuration, error categorization, cancellation and invalid configuration. Kind E2E exercises the shared bootstrap through the existing control-plane ServiceAccount and Role; it validates client access without claiming new distributed scene execution.
