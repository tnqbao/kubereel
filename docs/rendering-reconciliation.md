# SQLite rendering reconciliation

R11 observes Kubernetes Job/Pod state for the durable rendering tasks introduced in R07. It starts inside the existing control-plane process, uses the namespace-scoped client-go interfaces and stops through context cancellation. It neither creates Jobs nor marks tasks complete from infrastructure success; admission remains R12 and authenticated transport remains R13.

The reconciler relists managed Jobs in bounded API pages and unfinished SQLite tasks in keyset pages. This avoids one API request for every unsubmitted queued scene. It adopts a deterministic Job only when task/attempt labels and persisted UID match. Once assigned, Job UID, Pod UID and node cannot change implicitly. Missing previously observed Jobs, replacement identities and failed Pods become structured failures; node-loss/eviction observations are classified as transient. Scheduling/retry policy remains separate.

Creating a Job records infrastructure identity while the task remains QUEUED. A Pod node assignment is required for SCHEDULED; Running/Succeeded Pod observations can establish RUNNING. An unscheduled Pod leaves the task queued. A Job succeeding without backend publication records output_unpublished rather than COMPLETED. Successful completion remains exclusively the validated publication transaction. State compare-and-swap prevents stale infrastructure observations from reversing a concurrently completed/cancelled task.

Job and Pod watches accelerate refresh; periodic reconciliation and startup relists cover missed events. Closed, expired and error watches are recreated after bounded backoff. Each watch is stopped on cycle exit, and all child loops join during control-plane shutdown. The Role adds namespaced Pod watch alongside its existing list permission. No node or cluster-admin permissions are introduced.

Tests exercise SQLite persistence with fake Kubernetes clients, identity changes, missing Jobs, restart observation without recreation, closed-watch restart and cancellation. The opt-in rendering Job test also runs the reconciler against a real Kind Job: it persists Job/Pod identity and rejects application completion because the isolated fixture does not upload a backend artifact. Control-plane Kind E2E validates the lifecycle and Role integration with existing infrastructure.

Production scene dispatch and worker callbacks remain gated until R12–R13. Full retry/cancellation/failure recovery policy is R18; this observer does not claim checkpoint migration, GPU inference or synthetic utilization metrics.
