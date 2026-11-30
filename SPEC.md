# KubeReel — Distributed Video Rendering Specification

- Version 3.0.0
- Updated 2026-11-30
- Status R11 foundation and R20a production workspace slice
- Baseline v0.1.3 at 8653331b8f6fcbd805841dea4e9d08668c31f49b

## 1. Product vision

KubeReel is a local-first, self-hosted, Kubernetes-native distributed video rendering and processing platform. Users turn their existing computers into a cluster that renders independent scenes from uploaded media and assembles them into a final video.

**Your machines. One cluster. One video production workspace.**

A user with five computers currently installs rendering tools, distributes tasks, monitors machines, transfers results and redistributes interrupted work manually. KubeReel centralizes the workspace and artifact management. Kubernetes places rendering workloads on eligible resources as capacity becomes available. Faster machines can complete more scenes while slower machines continue processing their existing work.

The product uses existing hardware, supports heterogeneous CPU and GPU capabilities, automatically uses eligible newly joined nodes and installs through one Helm command. A functional Kubernetes cluster, container runtime, networking, persistent storage and compatible hardware drivers are infrastructure prerequisites. Zero configuration applies to the application layer.

This specification supersedes the external AI orchestration specification and F-series roadmap. Preserve Git history and reusable implementation. Implement the R-series roadmap incrementally in the existing repository.

## 2. Design constraints

- Go-first modular monolith with one permanent application control-plane container and one replica by default.
- Embedded React, TypeScript, Vite and Tailwind frontend consuming an authenticated REST API.
- SQLite stores metadata and durable rendering task state. Files are stored outside SQLite.
- On-demand Kubernetes batch/v1 Jobs perform rendering. Each task receives an immutable specification.
- Kubernetes schedules Pods and manages resource allocation, container lifecycle and replacement.
- CPU rendering is the default. Compatible NVIDIA NVENC rendering is optional.
- A dedicated rendering container contains FFmpeg, FFprobe, codecs and a lightweight Go runner. Hosts need only the documented Kubernetes prerequisites.
- A single Go executable supports serve and render. Reuse the existing render entry point. Retire the generation-specific worker command during migration after callers are removed.
- One Dockerfile may expose control-plane and rendering image targets using the same Go executable. CPU rendering may initially reuse the existing image. Additional image targets require an execution or packaging need, such as NVENC runtime compatibility.
- All internal components support context cancellation, bounded concurrency and graceful shutdown.
- No persistent KubeReel worker agent, manual worker registration or backend restart when nodes join.
- No mandatory external AI services or AI API keys, Redis, RabbitMQ, PostgreSQL, S3, MinIO, NFS, GPU Operator, ComfyUI, PyTorch, CUDA AI inference or local generative models.
- No Google Flow, external generation providers, Google OAuth, browser automation, browser profiles, generation credits or generation polling in the completed rendering product.

Retire code exclusively supporting those discontinued features through R02 and dependent migrations. Inspect callers first. Application administrator authentication remains required for management and media access.

## 3. User workflow

1. Install KubeReel through Helm and complete secure administrator setup.
2. Create a video project with aspect ratio, resolution and frame rate.
3. Upload source video, image, audio and subtitle assets.
4. Configure independent scenes and rendering presets.
5. Render selected scenes or all scenes.
6. Monitor queue state, rendering progress and assigned nodes.
7. Preview completed scenes and approve output revisions.
8. Modify and re-render scenes while keeping successful prior revisions.
9. Arrange approved scenes and submit a final assembly task.
10. Preview and download the exported video.

Normal usage must work through the UI and REST API without selecting a worker machine or creating Kubernetes Jobs manually.

## 4. Control plane

The Go process contains the embedded Web UI, HTTP API, project, scene and asset services, render task manager, workflow dependency engine, Kubernetes executor, Job reconciler, artifact manager, progress manager and SQLite repositories. Reuse Echo controller/service/repository boundaries and log/slog observability.

SQLite is authoritative for project, scene, asset, task, attempt, revision and export records. Kubernetes Jobs and Pods describe execution infrastructure. Reconciliation maps Kubernetes observations back to durable task state. Rendering containers use authenticated task and artifact APIs rather than direct SQLite access.

Use explicit schema migrations and transactions. Persist work before making Kubernetes API calls. On startup, reconcile unfinished tasks and owned Jobs. Existing VideoWorkflow, VideoRun and VideoProvider CRDs are transitional. The new product must not require them as a second authoritative application database. Document CRD retirement and old-data handling before removing their integration. Preserve existing user accounts and media, and provide clear handling of unsupported old workflow definitions.

## 5. Distributed execution

Persist tasks in a shared logical queue with bounded admission. Create pending rendering Jobs using client-go. Eligibility follows resources, runtime support, node readiness, affinities, selectors and taints/tolerations. Leave Pod placement to the Kubernetes scheduler.

For ten independent scenes and five nodes each capable of one task, up to five tasks may initially run. When a task completes, its resources become available for pending work. There are no fixed per-node queues or static two-scenes-per-node assignment. Active FFmpeg processes remain on their assigned nodes. Interrupted attempts may restart from the beginning elsewhere.

Admission bounds must be revisited as work finishes so pending tasks progress. Job requests and limits reflect validated scene presets. CPU, memory, scratch space, deadlines, retry counts and maximum active Jobs are bounded. Report scheduling constraints and unschedulable Pods to users.

New eligible nodes can receive pending Jobs without worker registration, application configuration edits or backend restart. Linux node OS and architecture must match published rendering images. Heterogeneous machines may have different CPU and GPU capacities. Unsupported drivers or image architectures must produce actionable errors.

Kubernetes does not infer GPU encoding performance. Throughput depends on resource availability and completion times. Equal distribution, linear speedup and checkpoint-based FFmpeg migration are outside the execution contract.

## 6. CPU and GPU rendering

CPU mode uses FFmpeg software encoding with a validated default preset. Installation and all CPU workflows must work without a GPU or AI credentials.

NVIDIA mode requests and limits nvidia.com/gpu as appropriate, selects compatible runtime infrastructure and verifies encoder availability and runtime initialization. A listed encoder or allocatable GPU alone is insufficient evidence that NVENC can run. Validate output codec, resolution and quality settings.

If requested GPU rendering cannot execute, return a clear error. CPU fallback requires explicit configuration and records the actual execution mode. Preserve requested output quality and report settings that cannot be honored. Design simple extension points for Intel Quick Sync, AMD and VAAPI while keeping their implementations outside the initial backend scope.

## 7. Rendering runner

The rendering container performs the following steps with bounded resources and context-aware process execution.

1. Fetch the immutable task specification using its attempt credential.
2. Download only authorized input assets through the internal Artifact API.
3. Validate checksums, sizes and media metadata using FFprobe.
4. Create an isolated temporary workspace.
5. Construct validated FFmpeg arguments from typed rendering settings.
6. Execute FFmpeg and report structured progress.
7. Validate output streams, duration, container, dimensions and expected audio using FFprobe.
8. Stream the output to the backend with an integrity digest and attempt identity.
9. Confirm artifact publication and report terminal status.
10. Clean temporary files and exit with an appropriate code.

Run FFmpeg and FFprobe using exec.CommandContext with argument arrays. Restrict media protocols and file access, bound stderr and diagnostic output, and validate media/filter settings. User text must never become shell commands or arbitrary filter scripts. Enforce disk, input, output and execution time limits.

MVP operations comprise trimming, encoding/transcoding, resolution and aspect ratio adjustment, audio mixing and background music, subtitle rendering, image/logo overlays, scene concatenation and final export. Probe compatibility before stream-copy concatenation. Re-encode incompatible streams using explicit output settings. Reuse working renderer operations and add focused tests for each missing operation.

## 8. Storage and artifact transport

The control plane owns centralized filesystem artifact storage on its PVC. A target layout is shown below. IDs and relative paths are generated and validated by the backend.

```text
/data
├── kubereel.db
├── projects
│   └── project-id
│       ├── assets
│       ├── scenes
│       │   └── scene-id
│       │       ├── revision-1.mp4
│       │       └── revision-2.mp4
│       └── exports
└── temporary
```

Rendering Jobs use local temporary storage, such as emptyDir, and download/upload through the internal Service. Workers must not require a shared PVC mount. RWO storage may pin the control plane to compatible storage topology but must not pin render Jobs to the control-plane node. S3/RWX are unnecessary for multi-node rendering in this architecture. Existing S3 support is a migration candidate whose retention must not dictate worker transport or installation.

Stream transfers with bounded buffers. Enforce request and storage quotas, byte limits, integrity checks, path traversal and symlink protection, atomic publication, interrupted-transfer cleanup and cancellation. Serve authenticated HTTP Range and HEAD requests for previews and downloads. Treat uploaded names as metadata rather than filesystem paths. Never store video as SQLite BLOBs.

Task-scoped short-lived credentials bind an attempt to its input IDs and expected output. Workers cannot use administrator credentials, access unrelated media, overwrite approved revisions or publish after cancellation/supersession. Record only credential hashes or verifiable claims in durable state, and redact credentials from logs. Define renewal and restart behavior within the task lifetime. Worker identity and upload idempotency are required before enabling cross-node transport.

Stage and validate uploads before publication. Couple artifact metadata and terminal task updates transactionally, with startup cleanup/recovery for the filesystem/SQLite crash boundary. Repeating a valid upload or callback returns the original result. A stale attempt must not publish over a newer attempt. Incomplete or failed uploads never become previewable successful outputs.

Centralized storage introduces transfer overhead, a possible network bottleneck and a single point of failure. Back up SQLite and files consistently, retain the PVC on uninstall, and document capacity and availability limits. One replica is the default until a separate high-availability design is validated.

## 9. Domain and durable task lifecycle

A project stores its ID, name, description, target aspect ratio, resolution, frame rate, assets, ordered scenes, presets and export history.

An asset stores project ownership, original name, media type, validated probe metadata, byte size, digest and storage reference. Uploads support video, image, audio and subtitle formats from a documented allowlist. Deletion must respect active tasks, scene revisions and exports that reference an asset.

A scene stores ID, project ID, position, name, source asset references, typed rendering configuration, duration, revision, current task status, approved output and rendering history. Support individual and batch rendering, reordering, preview, cancellation, retry and re-rendering. Optimistic concurrency must prevent stale edits from changing an in-flight snapshot.

A render task stores ID, scene ID/revision or assembly snapshot, task specification version, immutable configuration and input digests, execution mode, progress, attempt count, Job name/UID, Pod identity, assigned node, timestamps, output reference and structured errors. Each attempt has its own identity and authorization scope.

```text
DRAFT → QUEUED → SCHEDULED → RUNNING → UPLOADING → COMPLETED
```

FAILED, CANCELLED and RETRYING cover unsuccessful or repeated execution. SCHEDULED means the Pod has a node assignment, not merely that the Job was created. Persist Job identity while a queued Pod remains pending. RETRYING creates a new bounded attempt and returns eligible work to QUEUED. Explicit re-rendering creates a new scene revision/task. Store start and completion timestamps per attempt and task.

A task reaches COMPLETED only after the backend has uploaded, validated and persisted the output artifact. Job success without a valid output is an incomplete execution requiring reconciliation or failure handling. Previous successful and approved revisions survive failed re-renders. Store progress per attempt and reject stale updates or terminal-state reversals.

## 10. Reliability

- Reconcile idempotently with deterministic task/attempt Job names and ownership labels.
- Persist task intent before Job creation. Resolve API timeouts by querying the expected Job before retrying creation.
- Verify Job UID and labels before adopting observations. Prevent duplicate workload creation and duplicate completion publication.
- Recover interrupted watches/informers using relists and bounded backoff. Handle temporary Kubernetes API failures.
- Distinguish invalid media, unsupported encoder and invalid settings from transient API, network or node failures.
- Use bounded attempts, deadlines and transfer retries. Coordinate application retries and Job backoff to avoid two independent retry loops.
- Persist cancellation before deleting work and revoking attempt access. Reject late progress and uploads after cancellation, including races during final publication.
- Reconcile Pod replacement within a Job and fence stale worker credentials/results. Account for Job UID, Pod identity and the current attempt before publication.
- Restart interrupted rendering from its inputs when retry policy permits. Preserve completed artifacts and scene revisions.
- Clean completed/expired Jobs and abandoned temporary files while retaining useful history. Do not expire assets still referenced by approved revisions or exports.

## 11. Workspace and progress

Reuse existing UI components and media preview. Navigation centers on Projects, project Overview/Assets/Scenes/Exports, Render Queue, Cluster and Settings. The creative workflow provides upload, ordered scene thumbnails, render settings, batch render, per-scene progress, preview, approval, re-render and export.

Render Queue displays pending, running, uploading, completed, failed and cancelled work, node assignment, CPU/GPU mode, errors, retries and cancellation actions. Settings retains application administration and rendering defaults.

Use SSE or an existing validated real-time mechanism. Persist meaningful progress checkpoints, coalesce frequent updates and bound subscriber buffers. Reconnect with a current snapshot or replay cursor. Polling remains an explicitly documented transitional behavior until R16. Node/job observation is distinct from FFmpeg media progress.

The Cluster view reads node names, readiness, allocatable CPU/memory, advertised extended GPU resources, running KubeReel Pods and pending workloads from Kubernetes. Optional cluster-level read-only permissions enable discovery. Missing permissions produce a clear unavailable state. GPU model and utilization are displayed only when verified data sources supply them. Live utilization is optional.

## 12. Final assembly

Create an immutable assembly task from selected successful scene revisions in project order. Validate all required outputs before enqueueing. Download and probe the scene artifacts, stream-copy compatible media or normalize incompatible settings, concatenate and apply project audio/subtitle settings. Validate, upload and publish the export using the same attempt and artifact completion rules as scenes.

Assembly runs as a Kubernetes Job or through the standalone runner. Changes to scene ordering or approval after submission cannot mutate an existing export snapshot. Reuse successful scene artifacts to avoid unnecessary re-rendering and encoding.

## 13. API and security

Retain Echo, /api/v1, administrator authentication, secure session cookies, CSRF protection for browser writes, hashed API tokens, request validation, pagination and structured errors. Evolve contracts for projects, assets, ordered scenes, revisions, render tasks, exports, task-scoped worker transfers, progress and cluster discovery incrementally. Document OpenAPI with each implemented contract.

Enforce project ownership and artifact authorization server-side. Restrict worker access to task operations. Validate input/output sizes, file content and FFprobe metadata. Apply least-privilege RBAC, non-root containers, resource limits, restricted privileges and bounded process execution. NetworkPolicies must permit required Pod-to-Service transfers and DNS. Avoid arbitrary URL fetching, host paths and privileged rendering containers. Kubernetes hardware device plugins and runtime drivers are administrator-managed infrastructure.

Use structured slog fields for project/task/attempt/scene/revision/Job correlation. Preserve health/readiness endpoints and adapt existing metrics to rendering. Bound metric label cardinality. Expose task backlog, outcomes, durations, retries, artifact transfer and active Jobs. Report actual errors and measurements without credentials.

## 14. Deployment

Target installation on a compatible cluster is one Helm command.

```sh
helm install kubereel ./charts/kubereel
```

The chart creates one control-plane Deployment and application container, Service, PVC, ServiceAccount, namespaced Role/RoleBinding, configuration and probes. Rendering containers exist only as dynamic Jobs. Optional least-privilege ClusterRole/ClusterRoleBinding permits get/list/watch of nodes. Never grant cluster-admin.

Provide CPU defaults, pinned image versions, configurable concurrency/resources/deadlines and optional GPU settings. Infrastructure includes supported Linux nodes, image pull access, networking, a compatible StorageClass/PVC and optional NVIDIA drivers/device-resource exposure. Applications and FFmpeg require no per-node manual installation.

Maintain local Docker development and standalone CPU rendering. Standalone mode uses the same renderer and task rules within a bounded local execution path and reports its mode explicitly. Kubernetes distribution is available only in Kubernetes mode.

Document install, upgrade, rollback, backups, restore, PVC retention, CRD retirement and removal of old external-provider credentials. Migration must not silently delete user media, accounts or database files.

## 15. Repository reuse and architectural assessment

The audited baseline is v0.1.3. Backup branch backup/pre-distributed-rendering-2026-11-30 preserves commit 8653331b8f6fcbd805841dea4e9d08668c31f49b. Existing runtime still implements the prior architecture during R01. Detailed evidence and reusable boundaries are recorded in docs/architecture-migration.md.

Reuse SQLite migrations/auth, filesystem storage, FFmpeg/FFprobe validation, safe process execution, Kubernetes clients/Job builders/reconciliation, bounded retry/cancellation patterns, media UI, REST structure, Helm and test infrastructure.

Adapt CRD-owned execution records to SQLite tasks, PVC/S3 worker binding to the internal Artifact API, synthetic prompt workflows to uploaded project media, polling UI to scene progress and current single-image assumptions to rendering-container packaging.

Retire external Gemini/fal and AI provider management, generation polling/credits/keys, AI-only UI and contracts, and their exclusive tests/dependencies after call-site inspection. Mock generation is an old-product test aid. Replace generation-only fixtures with locally produced media fixtures while preserving useful renderer tests and fake Kubernetes clients. Existing S3 code must not become a required dependency of the new renderer.

R01 records intended requirements and actual gaps. It does not claim the scene domain, task authorization, HTTP worker transfers, GPU support or multi-node MVP already works.

## 16. Architectural references

Tdarr documents distributed transcoding using server-connected nodes and workers. It provides a reference for queue visibility and resource use. [Tdarr architecture](https://docs.tdarr.io/docs/welcome/why/)

Clustercode documents concurrent encoding and merging with Kubernetes Jobs. It provides a reference for Job-based media processing. [Clustercode execution](https://ccremer.github.io/clustercode-docs/clustercode/explanations/how-it-works.html)

Flamenco documents converting job types into tasks executed by workers. It provides a reference for render task decomposition and tracking. [Flamenco job types](https://flamenco.blender.org/usage/job-types/)

These references establish existing architectural patterns. KubeReel combines Kubernetes-native installation, on-demand rendering containers, project scenes, centralized file transfer, revision previews and automatic eligibility of cluster resources. Distributed rendering and dynamic scheduling are established techniques.

## 17. Incremental roadmap

R01–R11 are complete. Existing implementation is reusable groundwork. R12–R26 remain pending until their rendering-specific requirements and tests pass. R20a is an early workspace slice prioritized to expose existing project, asset, scene and standalone rendering APIs; it does not complete R20 or advance the intervening backend tasks. Existing F-series commits preserve historical functionality and test results rather than completion evidence for the new roadmap.

| Task | Deliverable and completion gate | Current status |
| --- | --- | --- |
| R01 | Audit repository/history, push baseline backup, update SPEC, README, AGENTS and migration assessment | Complete |
| R02 | Retire external generation/provider runtime, UI, contracts, config and exclusive dependencies/tests, preserve reusable infrastructure and user data, keep build/tests working | Complete |
| R03 | SQLite project/scene/asset-reference domain, revision/order constraints, migrations, repositories and authenticated management contracts | Complete |
| R04 | Local streamed uploads for video/image/audio/subtitles, probe metadata, ownership, bounds, atomic publication and asset deletion rules | Complete |
| R05 | Adapt existing FFmpeg/FFprobe for all MVP operations and CPU presets, validate media and add missing mixing/subtitle/overlay behavior | Complete |
| R06 | Immutable task runner and dedicated CPU rendering container, local scratch, bounded execution, validated output, exit behavior and cleanup | Complete |
| R07 | Durable SQLite task/attempt state machine, snapshots, publication crash recovery and transition tests | Complete |
| R08 | Standalone CPU task execution with bounded concurrency and persisted results using uploaded media | Complete |
| R09 | Adapt client-go bootstrap/in-cluster config for SQLite-owned rendering tasks, scoped clients and availability errors | Complete |
| R10 | Deterministic scene/attempt Jobs with limits, labels, deadlines, least privilege and local scratch, tested against Kubernetes | Complete |
| R11 | Reconcile task records with Jobs/Pods, watch recovery, assignment, startup recovery and duplicate prevention | Complete |
| R12 | Submit independent scene batches through shared admission, verify ready work advances as capacity frees, prepare cross-node integration | Pending |
| R13 | Task-scoped streaming Artifact API transport and runner integration, fenced/idempotent uploads, eliminate worker PVC/S3 binding, verify multi-node CPU rendering | Pending |
| R14 | Optional NVENC image/runtime, extended resources, encoder initialization checks, explicit fallback and GPU output validation | Pending, GPU host required for live test |
| R15 | Optional read-only node discovery and resource/assigned-workload views, permission-aware degradation | Pending |
| R16 | FFmpeg progress ingestion, persistent checkpoints and bounded reconnectable UI event stream | Pending |
| R17 | Scene preview, approved output pointers and revision history that survives failed re-renders | Pending, media UI reuse |
| R18 | End-to-end retry/cancel/node-loss recovery, stale-result fencing, cleanup and bounded failure policies | Pending, reusable failure patterns |
| R19 | Immutable ordered assembly, compatible stream copy, explicit normalization, project audio/subtitles and export publication | Pending, FFmpeg concat reuse |
| R20a | Early production workspace: Projects, streamed source uploads, ordered scene editing, source/output preview, standalone scene submission, queue and account settings | Complete; existing R03–R08 APIs, authenticated in both execution modes |
| R20 | Complete Projects/Assets/Scenes/Exports workspace, Render Queue, Cluster and Settings through REST API | Partial via R20a; assembly, cluster view, approval/history, retries/cancellation and real-time progress await their backend tasks |
| R21 | Finalize control-plane/runner packaging, supported architecture/codec matrix and Docker development smoke tests | Pending |
| R22 | Update Helm/RBAC/NetworkPolicy for artifact transfers and optional node discovery, retire obsolete CRD/provider installation paths | Pending, Helm reuse |
| R23 | Fresh CPU Helm install and upgrade/backup/restore validation with uploaded media, one permanent application container and temporary render Jobs | Pending |
| R24 | Heterogeneous multi-node scene/assembly execution without shared worker storage, inspect placement and collect evidence | Pending, multi-node environment required |
| R25 | Node-loss recovery, restart persistence, dynamic expansion, late-result rejection and no duplicate published outputs | Pending, real cluster scenarios required |
| R26 | Comparable measured throughput/recovery/transfer benchmarks and documented limits | Pending, measured workloads required |

R06 may initially exercise the runner against local storage. R10–R12 validate scheduling and orchestration incrementally. R13 completes the cross-node worker transport and is a prerequisite for claiming distributed rendering without shared storage. Reuse existing tests where they validate the new contract and add focused regression tests for changed behavior. Every task remains independently buildable. Validate, commit and push each task separately. Continue the sequence when explicitly authorized by the user.

## 18. MVP acceptance and performance evidence

The completed MVP must demonstrate all of the following with actual uploaded source media.

1. One-command Helm installation on a documented compatible cluster with one permanent application container.
2. CPU rendering without external AI API keys, GPU dependencies or FFmpeg installed on worker hosts.
3. Concurrent independent scenes distributed through Kubernetes Jobs without manual machine assignment or shared worker PVC mounts.
4. Pending tasks advance when resources become available and faster nodes can process further work.
5. Different node capacities and newly joined eligible nodes work without worker registration or backend restart.
6. Optional compatible NVIDIA rendering succeeds with explicit resource requirements, or reports a clear unsupported configuration.
7. Interrupted tasks recover with bounded retries, durable task state survives backend restart and duplicate/stale results remain fenced.
8. Validated output becomes previewable only after backend persistence. Failed re-renders preserve approved revisions.
9. Scene reordering, per-scene re-rendering, final assembly and export work through the workspace.
10. Centralized artifact transfers enforce streaming bounds, integrity, authorization, atomic publication, cleanup and Range previews.
11. No mandatory infrastructure beyond documented Kubernetes, storage, network and optional GPU prerequisites.

Benchmark identical inputs and presets under comparable conditions. Record hardware, CPU/GPU mode, codecs, resolution, scene count, resource/concurrency limits, network/storage conditions and tool versions. Measure single-node and multi-node rendering time, total batch duration, throughput, Job startup overhead, artifact transfer time, CPU/GPU encoding performance and failed-task recovery time. Report repeated-run methodology and actual measurements. Five nodes do not guarantee fivefold speedup, and batch concurrency does not imply faster rendering of an individual scene.

## 19. Engineering and validation

Follow AGENTS.md, inspect before edits and preserve unrelated user changes and Git history. Reuse the existing Go modules and UI. Keep error context, guard clauses, simple composition, context cancellation and bounded goroutines. Do not introduce speculative abstractions or dependencies.

Run Go formatting, vet, tests and build after implementation tasks. Apply race tests to concurrency changes, frontend unit/build checks to UI changes, Helm rendering tests to packaging changes, and real FFmpeg/FFprobe validation to media changes. Use deterministic local media fixtures and fake Kubernetes clients for automated tests. Verify changes against a real disposable Kubernetes environment when applicable and available. Report live cluster/GPU/benchmark validation as pending when infrastructure is absent.

Publish only verified functionality. Require evidence before marking roadmap gates complete. Commit each task atomically with the existing #feat:, #fix:, #refactor:, #test:, #docs: or #chore: formats and push develop. Keep credentials, databases and rendered media outside Git.
