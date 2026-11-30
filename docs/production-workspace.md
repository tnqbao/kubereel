# Production workspace — R20a

R20a prioritizes a usable workspace over the old fixture DAG editor. It uses the existing React frontend embedded in the single Go executable. Both standalone and Kubernetes modes serve the authenticated dashboard at /dashboard, with Projects as the default page.

## Working flow

1. Create a project and choose output dimensions, aspect ratio and frame rate.
2. Open Assets to drop or select source media. Uploads use raw streamed file bodies, session authentication and CSRF protection. The backend enforces size, format, quota and integrity rules. Upload cancellation aborts the browser request.
3. Open Scenes to create an independent scene using one still image or video clips. Set timing and output settings. A still image requires a positive duration. Empty scenes can be saved as drafts.
4. Move scenes Earlier/Later to persist their project order. Edits use expected versions/revisions and show server conflicts.
5. In standalone mode select Render scene. The existing bounded CPU pool persists the task and output. Open Render queue to inspect real task states and failures.
6. Preview a completed scene or download its authenticated output. Editing creates a new scene revision; render that revision again. Failed or unfinished re-renders retain the previous successful output for preview.

Library previews support images, video and audio. Subtitle files display metadata and a download link. Source deletion reports reference conflicts rather than removing media needed by scene history.

The workspace uses existing administrator sessions, protected Range-capable media URLs and account settings. No external services, browser automation or frontend runtime container are introduced.

## Current limits

Kubernetes mode supports project, asset and scene organization and read-only task history. Its rendering action remains disabled until R12/R13 complete admission and worker HTTP transport. Standalone mode is CPU-only and does not claim distributed execution.

Task lists refresh every four seconds. They show persisted lifecycle state without fabricated FFmpeg progress percentages. SSE remains R16. The preview is the latest successful output, not an approved revision pointer; approval and full revision history remain R17.

The UI currently configures visual sources and basic timing/output settings. Advanced audio mixing, subtitle and overlay composition stays API-driven. Batch rendering, retry/cancel, cluster discovery and final assembly/export require their backend roadmap tasks. Exports is visibly unavailable. Transitional fixture APIs remain reusable migration infrastructure, outside the primary navigation.

## Capability contract

[workspace-api.yaml](workspace-api.yaml) documents authenticated GET /api/v1/workspace. It reports the execution mode, render availability, configured upload limit and local render concurrency. The browser uses this response to gate rendering instead of inferring deployment mode from errors. The response is not cached and contains no credentials.

Build the embedded bundle with Node.js 24 using npm test and npm run build inside web. The same Go server serves the UI and API in both modes.

## Validation evidence

R20a passed Go formatting, vet, unit/integration tests, build and race checks, plus 15 frontend tests and the TypeScript/Vite production build. The current image was built and deployed to the existing local Kind development cluster; authenticated dashboard assets, session/CSRF handling and Kubernetes capability gating were checked over HTTP.

A separate local standalone container exercised real PNG ingestion, scene creation/reordering, CPU FFmpeg output, SHA-256 validation, Range downloads, optimistic concurrency and preservation of previous output after a scene edit. These checks exercise the API paths used by the workspace. Interactive browser visual and accessibility review remains manual. GPU, multi-node scene execution and performance benchmarks were not validated by this UI task.
