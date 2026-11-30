# R01 architecture migration assessment

Audited 2026-11-30 against develop commit 8653331b8f6fcbd805841dea4e9d08668c31f49b, released as v0.1.3. The source snapshot is preserved on origin/backup/pre-distributed-rendering-2026-11-30. This assessment is based on implementation, schema, tests and Git history. SPEC.md version 3 defines the target requirements.

## Repository findings

| Component | Evidence in existing repository | Migration disposition |
| --- | --- | --- |
| Process and HTTP lifecycle | main.go, internal/config/, internal/api/, internal/web/ | Reuse Go serve/render dispatch, Echo controller/service/repository structure, shutdown and embedded assets |
| Administrator authentication | internal/repository/auth.go, internal/service/auth.go, internal/api/middleware/, internal/web/auth.go | Preserve users, hashed tokens, sessions, CSRF and management guards. Add a separate scoped worker credential contract |
| SQLite | internal/database/migrate.go | Reuse transactional versioned migrations. Current tables cover prototype workflows, users and auth tokens. Project/scene/render-task persistence is missing |
| FFmpeg renderer | internal/renderer/spec.go, renderer.go, mp4.go | Reuse strict JSON, allowlisted operations, argument arrays, isolated scratch, FFprobe input/output checks and atomic publication. Extend software presets, mixing, subtitles, overlays and progress |
| Filesystem artifacts | internal/storage/filesystem.go, store.go | Reuse streaming Put/Open, size limits, no-follow path protection and atomic publication. Add project ownership, digest metadata, revision retention and crash recovery |
| Existing image upload | internal/service/reference.go | Detects PNG/JPEG/WebP up to 10 MiB but buffers the complete image. Generalize validation ideas into streaming project video/image/audio/subtitle assets |
| Artifact delivery | internal/api/controller/artifact.go, internal/service/artifact.go | Reuse authenticated download, HEAD/Range and metadata patterns. Existing catalog resolves CRD run artifacts. Task-scoped worker download/upload and idempotent completion are missing |
| Kubernetes bootstrap | internal/kubernetes/bootstrap.go | client-go, in-cluster configuration and scoped clients already exist. Current bootstrap also requires old provider/run/workflow resources and storage binding |
| Jobs and reconciliation | internal/kubernetes/job.go, controller.go, videorun.go, internal/repository/execution*.go | Reuse deterministic naming, labels, limits, watches, cancellation and restart recovery patterns. Current jobs execute old CRD/prototype workflows rather than SQLite scene attempts |
| Worker storage | internal/kubernetes/job.go, internal/config/storage.go | PVC mode mounts the control-plane claim and applies same-node affinity for RWO. S3 mode propagates object-storage settings. Replace both worker bindings with task-scoped HTTP transfers and local scratch |
| Task lifecycle | internal/service/execution.go, internal/kubernetes/videorun.go | Existing CRD lifecycle and SQLite prototype differ from required scene states. Introduce durable immutable scene attempts, Job/Pod identity and publication fencing |
| Frontend | web/src/main.tsx, workflowEditor.tsx, media.tsx, runs.tsx, ui.tsx | Reuse layout, forms, dialogs, graph helpers, media preview and execution components. New project/scene/revision domain and render queue/cluster views need implementation |
| Studio and providers | web/src/studio.tsx, studioPresets.ts, providers.tsx, internal/provider/, internal/service/provider_*.go | Retire Gemini/fal key setup, external submission/polling, AI-only workflow construction, provider CRD/controller/repository and exclusive tests/config/contracts |
| Storage alternatives | internal/storage/s3.go, go.mod AWS dependencies, Helm S3 settings | Existing optional S3 is unnecessary for the central-PVC MVP. Inspect other callers before removing dependencies and give existing deployments explicit migration instructions |
| Packaging | Dockerfile, charts/kubereel/, compose.yaml | Reuse non-root Go image, FFmpeg/FFprobe, probes, PVC, scoped RBAC and lifecycle docs. Dedicated rendering Jobs need no PVC mounts. Packaging can expose runner targets from one Dockerfile |
| Observability and scheduling | internal/observability/, internal/service/schedule.go | Reuse structured logging, bounded labels and task timing patterns. Old provider metrics and CRD schedules require retirement or deliberate adaptation |
| Validation | Go tests, web/test/, tests/docker-smoke.sh, tests/e2e-kind.sh, charts/kubereel/tests/test_chart.py | Reuse fake clients and real FFmpeg checks. Replace generation-only fixtures with local source media. Existing Kind tests prove the old workflow and do not establish the new multi-node contract |

## History and actual status

F01 removed GoFlow at 2533821. F13–F15 introduced Jobs, retries and recovery. F19 ddfaa7a added the renderer. F20 4c37553 completed the synthetic Mock MP4 path. F23–F29 added authentication, management APIs, schedules and observability. F30–F32 added the embedded dashboard, React Flow editor and Media Library. F33 9ba87a2 added Helm lifecycle validation. F34 b6feb72 added S3-compatible storage. Release automation and Studio work culminated in v0.1.3 at 8653331.

The F-series history is preserved. Live EKS validation and cloud benchmarks were deferred in the previous release documentation. The R-series roadmap evaluates a different product contract. R02–R26 remain pending even where existing code supplies useful groundwork.

There is no persisted project/scene model in the current SQLite schema. Studio builds AI-oriented workflow definitions in the frontend. Current distributed storage requires PVC sharing/placement or S3. No evidence establishes task-scoped HTTP transfers, NVIDIA validation, a project scene revision model or the new multi-node acceptance criteria.

## Architecture decisions

1. Keep the control plane as one process/container and preserve the existing Go module and remote.
2. Use SQLite as authoritative rendering state and Kubernetes Jobs/Pods as execution observations. Retire CRD ownership incrementally with explicit old-data handling.
3. Keep the filesystem artifact store on the control-plane PVC. Use authenticated streaming HTTP for render inputs, progress and outputs. Workers need local scratch and no shared volume.
4. Reuse the existing render CLI/engine. A dedicated rendering container executes the Go runner and FFmpeg/FFprobe. One Dockerfile can provide separate control-plane/runner targets if required, with the same Go executable.
5. Use Kubernetes resource availability for placement and bounded task admission for concurrency. Treat CPU rendering as the baseline and verify NVENC separately on suitable hardware.
6. Preserve approved outputs while attempts are retried, cancelled or superseded. Fence completion publication by task attempt, Pod and Job identity.
7. Retain administrator auth and media protection while retiring provider-specific credentials and APIs through R02. Specify safe handling of user data and Kubernetes Secrets rather than silently deleting them.
8. Track SPEC.md and AGENTS.md alongside implementation. They were ignored in v0.1.3. context.txt remains a local handoff file.

## Implementation boundary and next task

R01 changes SPEC.md, AGENTS.md, README.md, this assessment and their Git ignore rules. Runtime behavior remains at the audited v0.1.3 baseline until subsequent tasks pass their gates. The one-task-per-request rule in AGENTS.md limits this request to R01.

R02 must inspect direct and transitive provider callers across CLI, services, CRDs, bootstrap, frontend, chart, docs, smoke tests and release checks. Remove discontinued generation-specific behavior while preserving the renderer, storage, auth, media helpers, generic workflow infrastructure and the ability to build and test. Remove obsolete tests only with their associated code. Define handling of existing provider Secrets and unsupported workflow records before changing deployed resources.

New project CRUD belongs to R03, streaming user uploads to R04 and task-scoped worker artifact transfers to R13. R12 can verify batch orchestration incrementally, but cross-node scene completion without shared storage requires R13. Real NVENC, heterogeneous-node, node-expansion and throughput evidence remains pending the respective implementation and infrastructure.

## Reference review

Tdarr's documented nodes and workers show a central queue with multiple machines processing work. Its resource-use model informs capacity visibility. [Tdarr documentation](https://docs.tdarr.io/docs/welcome/why/)

Clustercode documents splitting, concurrent Kubernetes encoding Jobs and merging. This provides a concrete reference for distributing bounded media operations. [Clustercode architecture](https://ccremer.github.io/clustercode-docs/clustercode/explanations/how-it-works.html)

Flamenco documents expanding render job types into executable tasks, which informs scene and attempt tracking. [Flamenco job types](https://flamenco.blender.org/usage/job-types/)

Distributed rendering is established. The target combines Kubernetes installation, per-task rendering containers, a scene workspace and central artifact transfers. Performance and availability must be measured on the actual deployment.

## R01 validation

Passed Go formatting, vet, go test ./... and go build ./... on the unchanged runtime. Passed helm lint, helm template and all 15 chart tests. Local documentation links, fenced blocks and all 26 roadmap rows were checked for consistency. The backup branch was verified on origin at the audited baseline commit.

R01 changes documentation and Git tracking only. Live Kubernetes execution of the revised task contract, GPU rendering, node expansion and benchmarks remain pending their implementation tasks. Existing runtime tests passing do not establish those new capabilities.
