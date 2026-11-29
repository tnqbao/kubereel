# External generation retirement — R02

KubeReel now targets rendering uploaded media. Gemini and fal adapters, outbound submission/status polling, provider credential management, provider request telemetry, paid execution approvals, AI Studio and the provider connection UI have been removed. The chart no longer installs VideoProvider and the backend no longer reads it or creates provider Secrets. Management requests to /api/v1/providers return 404.

Existing user accounts, database migrations, uploaded media and generated output files are preserved. Artifact history and protected downloads remain available through their transitional workflow catalog. Renderer, filesystem/S3 storage, generic DAG/Job reconciliation and local synthetic fixtures remain reusable groundwork until the corresponding R-series replacements land. Local fixture execution cannot contact an external generation service.

Old workflow definitions referring to external providers are rejected when submitted or retried. Queued external steps fail with a retirement explanation. A running attempt with a recorded external Job configuration is held for review rather than adopted or resubmitted by the new executor. Old Job payloads cannot select an external worker adapter in the new image.

Before upgrading, let existing external Jobs finish or cancel them using the prior version. Back up the PVC, SQLite database and relevant Kubernetes resources. Retain the previous image and backup/pre-distributed-rendering-2026-11-30 for an operator-controlled rollback. Old provider CRDs, resources and credential Secrets are intentionally left for operator review because deleting shared Secrets or cluster-wide CRDs can affect other applications or namespaces. Revoke unneeded upstream keys, identify their remaining consumers and remove obsolete resources after the backup/rollback window. Keep credential backups outside Git.

The R-series task executor will replace the remaining CRD-owned workflow state and PVC/S3 worker bindings. Project/scene CRUD, task-scoped HTTP transfers and GPU rendering remain pending their respective roadmap tasks.
