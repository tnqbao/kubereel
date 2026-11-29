# Immutable CPU rendering runner

R06 introduces `kubereel render --task PATH` in the existing Go executable and Docker image. The image already packages FFmpeg, FFprobe, codecs, fonts and the runner, and executes as UID 10001. There is one Dockerfile and no permanent rendering agent. The existing input/output render command remains available to reusable workflow fixtures during migration.

The task file is a versioned immutable snapshot, not a command script. Example fields below use a real local file's size and SHA-256 when executed.

```json
{
  "version": 1,
  "taskId": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "attemptId": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  "mode": "cpu",
  "request": {
    "operation": "render_mp4",
    "inputs": ["source.mp4"],
    "width": 1280,
    "height": 720,
    "fps": 24,
    "preset": "balanced"
  },
  "inputs": [{
    "key": "source.mp4",
    "sizeBytes": 12345,
    "sha256": "REPLACE_WITH_THE_ACTUAL_LOWERCASE_SHA256"
  }],
  "outputKey": "outputs/attempt.mp4",
  "limits": {
    "inputBytes": 2147483648,
    "outputBytes": 1073741824,
    "scratchBytes": 4294967296,
    "timeoutSeconds": 1800
  }
}
```

Task and attempt IDs must each contain 32 lowercase hexadecimal characters. Only version 1 and CPU execution are accepted. Settings follow the [CPU renderer contract](cpu-rendering.md). Every source, background audio, subtitle and overlay must have exactly one integrity record. Repeated uses of an input count separately toward staged byte budgets. Extra records, output/input overlap, invalid digests, unknown fields and trailing JSON are rejected before execution. Specifications are capped at 1 MiB. Missing/zero limits receive the explicit defaults above; negative or excessive values are rejected.

Before FFmpeg sees an input, the runner checks its byte size and streamed SHA-256 while copying it into an isolated workspace. A same-size mutation fails integrity verification. Only declared inputs can be opened, only the selected output can be published, and the scoped store cannot delete artifacts. Reads are sequential to preserve streamed integrity verification. Input metadata and caller-owned pointers are copied before execution.

The runner validates FFmpeg output before streaming publication, enforces the output limit, and derives the published byte size and SHA-256. Success emits one JSON result on stdout containing taskId, attemptId, mode and output (key, sizeBytes, sha256). Structured lifecycle logs go to stderr. Invalid specifications, corrupt media, integrity failures, unavailable tools, timeouts and cancellation return a nonzero process exit through the common CLI error handler. SIGTERM/SIGINT propagate cancellation to FFmpeg. Successful output publication precedes the result; a failed result write or process interruption can leave an uncertain caller outcome requiring backend reconciliation.

## Resource and deployment boundary

Ordinary staged inputs are capped at 1 GiB each, aggregate inputs at 2 GiB, output at 1 GiB and declared scratch budget at 4 GiB. Timeout defaults to 30 minutes and cannot exceed two hours. Output caps below 1024 bytes are rejected. The scratch admission check reserves staged source bytes, the configured output cap and 8 MiB for normalized subtitles and specification overhead. FFmpeg may briefly overshoot its file-size target by an encoded packet/container metadata before validation rejects publication. This admission budget is not an operating-system disk quota. Kubernetes scratch volume and ephemeral-storage limits are established in R10. Exhausted storage still returns an explicit error.

Temporary files use the runner's scratch directory (TMPDIR for the CLI) and are removed after success, failure, deadline or cancellation. A SIGKILL or machine loss cannot run deferred cleanup; future Kubernetes Jobs use disposable local scratch volumes. The runner has no persistent database connection, administrator credentials or external AI dependency.

R06 reads through the configured storage interface and can validate local tasks today. The same image is suitable for a CPU rendering container, but distributed worker input transfer and task-scoped HTTP authorization remain R13. The local scope checks enforce artifact identities; they do not authenticate a remote worker. Durable task/attempt state, output publication reconciliation and standalone scheduling remain R07/R08. GPU execution remains unsupported until R14.

## Validation

Automated tests exercise strict snapshots, scoped access, per-copy input and scratch budgets, source corruption, output overflow, retained previous output, deadline/cancellation and scratch cleanup with actual FFmpeg/FFprobe. Docker smoke tests execute the task command under the image's non-root user, probe its output and compare the returned digest with the output file.
