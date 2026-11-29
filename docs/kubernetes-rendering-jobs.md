# Rendering Job foundation

R10 builds deterministic CPU rendering workloads from persisted task/attempt snapshots. Each workload comprises one batch/v1 Job and an immutable ConfigMap containing its canonical runner specification. The control plane remains a single permanent application container; rendering Jobs are temporary workloads using the same Go executable and image.

Job names derive from SHA-256 of task ID and attempt ID, with both full IDs retained as labels. Different attempts produce different names. Creation first resolves the deterministic Job, checks its identity, and then creates or validates its immutable specification. A retry after an API failure can resolve existing resources rather than create a duplicate. Existing ConfigMap data, owner UID and identity must match. Its owner reference lets Kubernetes garbage-collect the specification with the Job. Durable SQLite task intent must exist before calling this creation boundary; reconciliation and persisted Job adoption are R11.

## Isolation and bounds

- Exactly one render container, parallelism/completions 1, restartPolicy Never and Job backoff 0. Application retries remain independent of Kubernetes Job retries.
- CPU request 1/limit 2, memory request 256 MiB/limit 1 GiB and explicit ephemeral-storage requests/limits from the task's scratch budget.
- Local emptyDir scratch with a size limit; no worker PVC, host path, S3 credentials, control-plane affinity or manual node assignment.
- A read-only task specification mounted into scratch; the render command uses DATA_DIR and TMPDIR under that writable scratch volume.
- Non-root UID/GID/FSGroup 10001, default seccomp, all capabilities dropped, privilege escalation disabled and read-only root filesystem.
- Service-account token automount disabled. Workers do not call the Kubernetes API.
- Linux node selector and an explicit image architecture, default amd64; optional arm64 requires a matching image. A selector does not establish image availability.
- Active deadline equals task timeout plus 120 seconds; TTL is supplied by execution configuration. The builder validates identity, snapshot, namespace, image and pull policy.

The Helm Role adds only get/create for namespaced ConfigMaps used by this boundary. Existing Job permissions remain in place. No cluster-level permissions are introduced. The test-only client-go kubeconfig loader introduces pflag as an indirect dependency; the backend does not gain a CLI runtime dependency.

## Current transport boundary

The Job and local runner can execute a prepared immutable specification with available local inputs. Production workers do not yet receive uploaded backend assets or publish backend output. Scene Job dispatch remains disabled until task-scoped HTTP transfers in R13. R10 does not mount the control-plane PVC or embed source media into production ConfigMaps. ConfigMaps carry task metadata only.

A disposable-cluster test injects a tiny generated PNG into its ConfigMap and read-only file mount solely as a deterministic fixture. It runs the actual CPU runner in the same image, verifies Job success, scheduled node identity and the runner's validated output digest. Its output remains in disposable scratch; this is not an application task-completion or distributed-backend claim. Backend completion still requires the validated publication transaction from R07.

Run the opt-in test through:

```sh
docker build -t kubereel:local .
PATH="$HOME/go/bin:$PATH" ./tests/render-job-kind.sh kubereel:local
```

The script creates and deletes its own pinned Kind cluster and uses an explicit temporary kubeconfig. Normal go test skips the live test unless KUBEREEL_RENDER_INTEGRATION=1, KUBECONFIG and KUBEREEL_RENDER_IMAGE are supplied. It never falls back silently to the user's default cluster.

## Recorded validation

The isolated Kind v1.32.2 CPU Job completed using the KubeReel rendering image on an amd64 node. It produced a validated 1881-byte MP4 with SHA-256 5f8f690aeaaae2d0339eb8907cdd36f2d6d9b6c097afa0b58a7df9b82f6b821d, without a worker PVC mount. This is a fixture validation, not a throughput benchmark. Heterogeneous multi-node and GPU validation remain pending their roadmap tasks.
