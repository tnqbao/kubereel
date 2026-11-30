# KubeReel

A self-hosted, Kubernetes-native distributed video rendering platform.

**Your machines. One cluster. One video production workspace.**

KubeReel is migrating from external AI generation orchestration to rendering and processing uploaded video, images, audio and subtitles. Users will create projects and independent scenes, render them on eligible Kubernetes nodes, preview and re-render scenes, then assemble and export a final video.

The migration specification and incremental R-series roadmap are in [SPEC.md](SPEC.md). [AGENTS.md](AGENTS.md) defines engineering and Git rules. The repository audit and reuse decisions are in [the R01 assessment](docs/architecture-migration.md).

## Migration status

R01–R11 implement the migration foundation: project/scene metadata, streamed source assets, CPU rendering, durable tasks, standalone execution and Kubernetes Job construction/reconciliation. R20a exposes the new production workspace using those working APIs. Kubernetes scene dispatch and task-scoped HTTP transfers remain R12–R13. Full distributed rendering, exports and the remaining roadmap are not yet complete. See [retirement guidance](docs/retired-generation.md) before upgrading an existing installation.

The pre-pivot source is preserved at commit 8653331b8f6fcbd805841dea4e9d08668c31f49b on branch backup/pre-distributed-rendering-2026-11-30. [CHANGELOG.md](CHANGELOG.md) describes historical releases. Existing API and operations documents describe that runtime until their corresponding migration tasks update them.

| Target capability | Current evidence and migration work |
| --- | --- |
| Safe CPU FFmpeg/FFprobe processing | Existing trim, merge, resize, aspect ratio, audio addition, normalize and MP4 rendering. Mixing, subtitles, overlays and still images added in R05 |
| Projects, scenes and revision history | SQLite metadata API implemented in R03. Scene media approval/preview and output revision history remain R17 |
| Uploaded project media | R04 source API validates video/image/audio/subtitle uploads with checksums, quotas, owner guards and recoverable publication |
| Durable rendering tasks | SQLite scene tasks, immutable snapshots and fenced publication implemented in R07/R08 |
| Multi-node rendering with a central PVC | Current workers mount PVC or use S3. Task-scoped Artifact API transfers required in R13 |
| CPU and optional GPU execution | Existing CPU renderer. NVENC scheduling and runtime validation required in R14 |
| Creative workspace | R20a provides Projects/Assets/Scenes, preview and Render Queue. Full workspace completion remains R20 |
| Installation and measured scaling | Adapt current Docker/Helm in R21/R22 and validate the new contract in R23–R26 |

## Target architecture

One Go control plane runs the embedded Web UI, Echo REST API, project/scene/asset services, render task manager, Kubernetes executor, Job reconciler, artifact/progress managers and SQLite repositories. One replica owns the PVC containing application metadata and media.

On-demand rendering containers run the Go rendering runner, FFmpeg and FFprobe. They receive immutable specifications, download inputs from the internal Artifact API, process media in temporary local storage and upload validated outputs. Task-scoped credentials restrict transfers and publication to the current attempt. A task completes only after output validation and backend persistence.

Kubernetes schedules Jobs as requested resources become available. Faster nodes may finish more scenes and accept further work. Newly joined eligible nodes can receive pending work without a permanent KubeReel worker agent or manual registration. Rendering Jobs will operate without mounting the control-plane PVC.

CPU software encoding is the default. Optional NVIDIA NVENC requires compatible hardware, drivers, exposed resources and encoder validation. Application defaults require no external AI API keys, external database, broker, S3, MinIO or NFS. Infrastructure prerequisites include a functional Kubernetes cluster, container runtime, networking, image pull access and compatible persistent storage.

Central artifact storage can limit network throughput and is a single point of failure. Document and measure these limits before making scaling claims. Single-node and multi-node benchmarks are pending R26.

## Installation during migration

The existing local startup script builds the current image, creates or reuses a Kind cluster, installs the chart, bootstraps development administrator credentials and forwards the UI.

```sh
./scripts/dev-up.sh
```

Stop the local development cluster with the existing teardown script.

```sh
./scripts/dev-down.sh
```

The current chart can be installed from this checkout on a compatible cluster with a default StorageClass.

```sh
helm install kubereel ./charts/kubereel --namespace kubereel --create-namespace
kubectl -n kubereel port-forward service/kubereel-kubereel 8080:8080
```

Open http://localhost:8080 and complete administrator setup. The current-source UI opens Projects, with source uploads, scene editing, preview, Render Queue and account settings. Kubernetes scene rendering is disabled pending R12–R13. See [workspace usage and limits](docs/production-workspace.md). Helm currently uses pinned v0.1.3 image defaults. Packaging updates will publish images for the new rendering runtime.

The historical release remains available through the OCI chart.

```sh
helm install kubereel oci://registry-1.docker.io/iamqbao/kubereel-chart \
  --version 0.1.3 --namespace kubereel --create-namespace
```

For existing deployments, review [Helm lifecycle operations](docs/helm-operations.md) and back up application data before migrations. R02 and R22 will document retirement of provider settings and CRDs. Preserve existing user media and accounts when changing application domains.

## Local development

Use serve for the embedded workspace and render for immutable local task specifications. The transitional worker command serves legacy fixture workflows and is scheduled for retirement. Standalone CPU scene execution is implemented in R08.

```sh
DATA_DIR=./data go run . serve
docker compose up --build
```

Standalone serve exposes the authenticated production workspace and a bounded CPU rendering pool. Create a project, upload media, add a scene and select Render scene. Direct host execution requires FFmpeg and FFprobe; the Docker image includes them. Standalone mode does not distribute work across nodes.

After editing frontend source, use Node.js 24 to rebuild and commit the embedded bundle with the source changes.

```sh
npm ci --prefix web
npm test --prefix web
npm run build --prefix web
```

## Validation

Run applicable checks for each task and report actual results.

```sh
go fmt ./...
go vet ./...
go test ./...
go build ./...
go test -race ./...
helm lint ./charts/kubereel
helm template kubereel ./charts/kubereel > /dev/null
python3 charts/kubereel/tests/test_chart.py
```

The existing full integration suite creates an isolated Kind cluster and validates the pre-pivot workflow. Evolve it with the rendering roadmap to cover uploaded media, HTTP transfers, scene revisions, task recovery and dynamic node expansion.

```sh
./tests/e2e-kind.sh
```

Use deterministic local media and fake Kubernetes clients for automated rendering tests, with real FFmpeg/FFprobe output validation where applicable. Live NVIDIA, heterogeneous-node and throughput validation requires suitable infrastructure and measured evidence.

## Incremental implementation

R01 establishes the specification and migration assessment. R02 removes discontinued generation dependencies. R03–R08 build project/scene data, assets and durable CPU rendering. R09–R15 adapt Kubernetes execution, artifact transport and optional GPU/node discovery. R16–R20 complete progress, revisions, recovery, assembly and the workspace. R21–R26 finalize deployment and validate installation, distribution, failure recovery and performance.

Complete one task per request, keep each commit buildable and preserve useful existing code. See the detailed gates and pending statuses in [SPEC.md](SPEC.md).

## Project and scene metadata

The [Project API](docs/project-api.yaml) is available through the existing administrator session or Bearer token in standalone and Kubernetes modes. POST /api/v1/projects with a spec name creates a project with a 1280×720, 16:9, 24 fps preset. PUT replaces a complete project spec using its current version.

Append scenes through /api/v1/projects/{id}/scenes with the current project version. A scene edit supplies its expected revision and creates a new immutable specification. Scene mutations increment the project version. Re-fetch that version before replacing the complete scene order. Stale edits return 409, and ownership checks hide foreign projects with 404.

DELETE archives project or scene metadata and keeps prior scene revisions and asset references. Draft scenes can initially have no assets. Project-owned source uploads are available through the R04 asset API, and rendering task submission is available in standalone mode through R08. Metadata revision retrieval is already available through /scenes/{scene}/revisions/{revision}.

## Project sources

Use the [source Asset API](docs/project-asset-api.yaml) to POST raw file bytes to /api/v1/projects/{id}/assets?name=source.mp4, then list metadata or preview /assets/{asset}/download with HTTP Range support. Only READY sources can be referenced by scene assetIds. The backend validates media locally with FFprobe and checks SHA-256 before publication.

Defaults allow 1 GiB per source, 2 MiB per subtitle, two simultaneous uploads and a 5 GiB global source budget controlled by ASSET_QUOTA_BYTES. Current and historical scene references protect their sources from deletion. See [source storage and recovery](docs/source-assets.md) for supported formats, crash boundaries and preservation behavior.

CPU rendering operations, presets, composition settings and limits are documented in [CPU rendering](docs/cpu-rendering.md). R05 adds background mixing, burned subtitles, logo overlays and still-image scenes to the existing renderer. R08 task submission and the R20a workspace expose basic scene rendering; advanced composition remains available through the API.

The [immutable render task runner](docs/render-task-runner.md) accepts `kubereel render --task PATH`, verifies source integrity, applies bounded CPU rendering and emits the published output digest. The same image contains the control plane and runner; distributed task transport remains pending R13.

R07 adds the [durable rendering lifecycle](docs/render-task-lifecycle.md): SQLite task/attempt snapshots, fenced transitions and crash-safe output publication. Standalone scene submission and execution are implemented in R08; Kubernetes scene Jobs and task-scoped HTTP transfers remain R09–R13.

R08 enables [standalone CPU scene rendering](docs/standalone-rendering.md) from uploaded assets through the authenticated API. A bounded in-process pool persists status and validated output; Kubernetes scene execution remains R09–R13. `RENDER_CONCURRENCY` defaults to 2.

R09 adds the [namespace-scoped Kubernetes rendering client](docs/kubernetes-rendering-clients.md) with bounded Job/Pod availability checks. Scene Job creation, reconciliation and HTTP artifact transport remain R10–R13.

R10 adds [isolated rendering Job creation](docs/kubernetes-rendering-jobs.md) with deterministic task/attempt identities, resource limits, immutable specs and local scratch. An actual CPU fixture Job has passed on Kind without a worker PVC. Production scene dispatch still awaits R11–R13.

R11 adds [SQLite rendering reconciliation](docs/rendering-reconciliation.md): Job/Pod identity, node assignment, bounded watch recovery and publication-aware completion. Job admission and worker HTTP transfer remain R12–R13.

R20a adds the [production workspace](docs/production-workspace.md). It replaces the fixture workflow editor as the default landing page, with working project/asset/scene actions and standalone CPU rendering. Queue polling is transitional; exports, cluster discovery, approval/history and retry/cancellation actions remain pending.
