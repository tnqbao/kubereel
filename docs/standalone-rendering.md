# Standalone CPU scene rendering

R08 executes uploaded scene media through a bounded in-process CPU worker pool. It uses the same renderer and durable publication boundary as the task runner. It runs inside the control-plane container, without external AI credentials, a worker daemon or another infrastructure service. Standalone mode does not distribute work across Kubernetes nodes.

The default execution mode is standalone; EXECUTION_MODE=standalone is also accepted explicitly. RENDER_CONCURRENCY defaults to 2 and accepts 1–32. The container image includes FFmpeg/FFprobe and fonts. Running the Go backend directly requires those tools on the development host. Administrator setup and API authentication remain required.

## Workflow through the API

1. Create a project and scene through the project API.
2. Upload source files through the asset API and attach their asset IDs to the scene.
3. Set scene resolution, aspect ratio, FPS and timing. A still-image scene requires a positive duration.
4. Submit the current scene revision.
5. Poll the returned task URL and preview/download the completed output.

```http
POST /api/v1/projects/{project-id}/scenes/{scene-id}/render
Content-Type: application/json
Authorization: Bearer <application-api-token>

{"revision":1,"render":{"preset":"balanced"}}
```

The response is 202 Accepted with a Location header pointing to /api/v1/render-tasks/{task-id}. Its executionMode is standalone. GET that URL returns durable status, attempt metadata and validated output metadata after completion. GET /api/v1/render-tasks supports projectId, limit and continue filters. GET/HEAD /api/v1/render-tasks/{task-id}/output requires COMPLETED state and supports authenticated Range previews and a SHA-256 ETag.

Render inputs and auxiliary media are asset IDs, not storage keys. The selected inputs must belong to the scene revision. By default, visual assets are selected in scene order, excluding explicitly selected background/overlay assets. For an explicit composition, supply inputs, audioInput, subtitleInput and overlay.input as asset IDs. Other composition settings follow the CPU renderer contract. Optional timing/dimension fields must match the scene; the scene preset cannot be silently overridden by submission options.

Enqueue commits a fully validated task and its QUEUED attempt atomically. A transaction rechecks the current revision and owned READY asset snapshots, preventing stale edits and concurrent duplicate submission. A scene revision can be submitted only once. To re-render, update the scene first to create a new revision, then submit that revision. Existing completed task files remain unchanged. Automatic revision actions and approval/history UI remain R17.

## Scheduling, restart and failure behavior

SQLite is the shared logical queue for local workers. Workers claim pending tasks using state compare-and-swap, then execute immutable snapshots. Completed validated output passes through the R07 publication service before task completion. Pending work advances when a worker becomes available. Configured concurrency bounds active rendering processes; FFmpeg decoder/filter/encoder thread limits also apply.

Process cancellation stops the pool and rendering subprocesses. Interrupted RUNNING attempts are persisted as FAILED with a transient interruption error. Queued tasks survive shutdown and run after restart. Startup completes pending output recovery before consuming the queue, recovers an existing DRAFT intent and marks abandoned RUNNING attempts interrupted. Rendering is restarted from its inputs only when a later retry/re-render action is authorized; FFmpeg checkpoint recovery is not claimed. User cancellation/retry actions and automated retry policy remain R18.

A configured output store limit below 1024 bytes makes rendering unavailable. Invalid source references or incompatible settings fail submission. Runtime errors remain visible as structured task failure metadata; backend logs contain correlated task/attempt diagnostics. Requests cannot preview unfinished output or override another project's asset scope. Browser writes retain session CSRF protection; application Bearer tokens remain available for scripts.

The maximum source, output, scratch and timeout bounds from the runner still apply. Concurrency multiplies local CPU, memory and scratch needs, so standalone deployments must provision adequate resources. The queue is durable metadata, not an external broker. Storage capacity is an infrastructure limit; centralized output ingestion is serialized in R07.

## Current boundary

Kubernetes-mode scene submission returns 503 until the Kubernetes task executor and worker transport are integrated in R09–R13. Read access to existing task history remains available. Existing CRD fixtures are transitional; they do not turn the standalone scene pool into distributed execution.

The project/rendering workspace UI, real-time progress, approved scene history, user retry/cancellation and final export remain their roadmap tasks. R08 supplies the authenticated CPU submission, durable execution and output APIs independently of those features. The contract is documented in [scene-render-api.yaml](scene-render-api.yaml).
