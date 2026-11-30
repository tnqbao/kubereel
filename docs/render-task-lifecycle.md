# Durable rendering lifecycle

R07 adds SQLite-owned rendering tasks, immutable attempt snapshots and recoverable output publication. It is backend groundwork; render submission/standalone execution arrives in R08, and Kubernetes execution and worker HTTP authorization remain R09–R13. Existing CRD workflow fixtures continue to exercise reusable infrastructure during migration. They are not the authoritative store for new scene tasks.

## Persistent records

Migration 5 creates render_tasks, render_attempts and render_publications without altering existing account, project, scene or asset records. Tasks reference an immutable scene revision. Attempts reference their task and contain a canonical versioned runner specification. The current attempt foreign key is deferred so task and first attempt can be inserted atomically. Database triggers prevent mutation of task identity or attempt specifications. Scene edits create new revisions independently of existing tasks.

Task metadata includes execution mode, state, first-start/completion timestamps, attempt cap, output metadata and structured errors. Attempts retain their number, state, specification, Kubernetes Job name/UID, Pod UID, node, progress and start/completion timestamps. Prior failed attempts retain their errors after retry. Internal storage keys and specifications are omitted from public JSON models.

Creation validates project ownership, current scene revision, output settings and every source's membership, READY state, size and SHA-256. A snapshot cannot substitute another project's asset or an unreferenced file. Deterministic project/scene/revision/task/attempt output keys prevent different attempts from sharing output paths. A partial unique index prevents concurrent active tasks for the same scene revision. All source references remain protected by immutable scene revisions.

## Transitions and retries

```text
DRAFT → QUEUED → SCHEDULED → RUNNING → UPLOADING → COMPLETED
```

Standalone execution moves directly from QUEUED to RUNNING. Kubernetes execution requires a persisted node/Pod assignment before SCHEDULED; creating a Job alone leaves the task QUEUED. Job/Pod identity cannot change implicitly. New infrastructure identities require a new attempt. Failure and cancellation terminate an active attempt, and stale attempt identifiers cannot change the current task.

Generic transitions cannot enter UPLOADING or COMPLETED. The publication service owns those transitions. A Kubernetes Job reporting success cannot complete an unpublished task. Terminal states cannot be reversed through generic transitions.

A failed task can receive a new immutable attempt through a bounded retry primitive. The task enters RETRYING, then QUEUED; its previous attempt stays FAILED. Default attempt cap is 3, with a maximum of 5 selected when the task is created. The first task start timestamp survives retry. Scheduling, API retry actions, automatic failure classification and infrastructure recovery policy remain R08/R18.

SQLite transactions acquire a writer lock before reading transition state. Current attempt and prior state are checked before updates, so concurrent claim, cancellation, retry and publication operations serialize safely. Both task and attempt updates commit together.

## Output publication

The backend serializes bounded publication/recovery operations using a context-aware gate. It stages the incoming output, streams SHA-256, and validates the MP4 container, H.264/AAC streams, resolution, frame rate and expected duration from the task and preserved input metadata. An explicit MOV demuxer, bounded metadata and a 30-second FFprobe deadline protect validation. Uploaded filenames never become filesystem paths or command arguments.

After validation, publication proceeds in this order:

1. Persist PENDING output metadata and move the task/attempt to UPLOADING in one transaction.
2. Atomically publish the file through the existing storage interface.
3. Mark publication READY, set output metadata and complete the task/attempt in one transaction.

Only completed task metadata exposes an output. Repeating the same valid publication returns the same artifact. A different output for the same publication conflicts. Cancellation committed before completion prevents publication from completing; leftover bytes retain a pending intent for cleanup. Previous successful tasks/artifacts use different paths and remain intact.

## Restart recovery

A separate single-writer staging lock protects publication cleanup. Startup and periodic recovery observe cancellation and stop before stores/databases close. Source ingestion reuses the same safe lock helper for its own namespace. Lock files and staging directories cannot be symlinks. A second writer is rejected rather than replacing ownership.

Pending files are re-staged, hashed and revalidated before completion after restart. Missing/corrupt output marks the attempt FAILED and removes its fenced publication. Cancelled and superseded attempts cannot complete; their pending output is fenced before deletion. A stale cleanup record cannot fence READY output. Temporary storage, database, tool or context errors leave recovery pending for a later bounded pass. Repeating recovery is safe.

Staging is cleaned after each operation, and abandoned upload folders are removed after restart or idle recovery. A process killed between file publication and SQLite completion may leave an uncertain client result; the durable task record and recovery outcome are authoritative. Existing filesystem temporary-file cleanup runs under backend startup ownership before accepting new transfers.

## Validation boundary

Tests use actual SQLite files and FFmpeg/FFprobe media. They cover schema upgrade from R04, preserved accounts/assets, immutable snapshots, ownership, invalid output rejection, concurrent claim, assignment semantics, retry caps/history, stale-attempt fencing, duplicate completion, interrupted/missing/corrupt publication, restart recovery and cancellation during file publication. New task submission endpoints, distributed rendering and approved scene pointers are not claimed by R07.
