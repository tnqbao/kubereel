# AGENTS.md

## Project Identity

Project: KubeReel — Kubernetes-native Distributed Video Rendering Platform

The previous GoFlow project is discontinued.

SPEC.md is the only authoritative product and architecture specification.

Ignore superseded GoFlow and external AI generation requirements and F-series roadmaps.

Implement the R-series roadmap in SPEC.md. Reuse the existing codebase and verified infrastructure.

Never restore Google Flow integrations or browser automation.

## Task Rules

- Read SPEC.md and AGENTS.md before implementation.
- Implement one roadmap task per atomic commit.
- Implement only the requested task.
- Continue subsequent roadmap tasks automatically only when the user explicitly authorizes the sequence.
- Inspect existing code before making changes.
- Preserve unrelated user changes.
- Remove obsolete code instead of maintaining unnecessary compatibility.
- Report blockers rather than introducing workarounds.

## Code Quality

- Follow idiomatic Go conventions.
- Follow clean code principles.
- Avoid redundant code.
- Avoid duplicated logic.
- Avoid unnecessary abstractions.
- Avoid nested if statements.
- Prefer guard clauses and early returns.
- Keep functions focused.
- Handle errors explicitly.
- Preserve error context.
- Use context cancellation.
- Prevent goroutine leaks and data races.
- Do not introduce temporary hacks.
- Do not add dependencies without justification.

## Architecture Rules

- Single Go executable.
- One Dockerfile with control-plane and rendering targets when required, using the same Go executable.
- On-demand rendering containers include FFmpeg, FFprobe and the Go runner.
- Single permanent application container.
- Modular monolith.
- Kubernetes-native execution.
- Dynamic Kubernetes Jobs.
- No unnecessary microservices.
- No mandatory external database.
- No mandatory message broker.
- No browser automation.
- SQLite is authoritative for project, scene and rendering task metadata.
- Centralized PVC-backed artifact storage with streamed task-scoped worker transfers.
- Render Jobs use temporary local storage and must not require a shared PVC mount.
- CPU rendering by default with optional validated NVIDIA NVENC execution.
- No external AI generation providers or AI API key dependencies.
- Preserve administrator authentication and protected artifact access.
- API-first architecture.
- Minimal configuration.

## Testing Rules

Run applicable checks:

```bash
go fmt ./...
go vet ./...
go test ./...
go build ./...
```

When applicable:

```bash
go test -race ./...
helm lint ./charts/kubereel
helm template kubereel ./charts/kubereel
```

- Every feature must include appropriate tests.
- Use deterministic local media fixtures, fake Kubernetes clients and real FFmpeg/FFprobe checks for rendering tests.
- Preserve existing valid tests during incremental migration and replace generation-only fixtures with their corresponding retired functionality.
- Report live Kubernetes, GPU and performance validation as pending when the required infrastructure is unavailable.
- Do not make paid API calls without explicit approval.
- Do not disable valid failing tests.
- Remove tests for discontinued functionality only when the corresponding functionality is intentionally removed.
- Report actual test results.

## Git Rules

Development branch: develop

After completing each task:

1. Run applicable tests.
2. Review the Git diff.
3. Create an atomic commit.
4. Push to develop.
5. Report completion.

Commit formats:

```text
#feat: {task-description}
#fix: {task-description}
#refactor: {task-description}
#test: {task-description}
#docs: {task-description}
#chore: {task-description}
```

- Keep commits small and focused.
- Do not mix unrelated tasks.
- Do not force push.
- Do not rewrite Git history.
- Do not commit secrets.
- Do not commit generated media.
- Do not mark incomplete tasks as completed.

## Completion Report

Report:

- Task identifier.
- Implementation summary.
- Files changed.
- Tests executed.
- Actual test results.
- Known limitations.
- Blockers.
- Commit hash.
- Push status.
- Recommended next task.

Stop after completing the authorized task or sequence, or report a concrete blocker requiring user input or unavailable infrastructure.
