# Project source assets

R04 adds streamed source upload, metadata, listing, preview/download and safe deletion in standalone and Kubernetes modes. The authenticated contract is documented in [project-asset-api.yaml](project-asset-api.yaml). Uploaded sources are available to scene revisions through their asset IDs.

Send the original filename as a URL-encoded name query parameter and the file as the raw request body. The Content-Type supplied by a client does not establish the media type. KubeReel pins a single-file demuxer from its filename allowlist, probes the staged content and derives its response type. An optional X-Content-SHA256 header supplies the expected digest. The backend always calculates and stores SHA-256.

Supported sources include MP4/MOV/M4V, Matroska/WebM, AVI, MP3/WAV/M4A/AAC/Ogg/FLAC, PNG/JPEG/WebP and UTF-8 SRT/ASS/WebVTT. An extension must match the selected media format. Images require valid signatures and nonzero probed dimensions. Subtitles require readable packets. Video/audio require a finite positive duration. Probe failures reject publication, including decoding errors written by FFprobe when its exit status is zero.

FFprobe runs with an explicit demuxer, file-only protocols, one decoder thread, a 30-second deadline, a 64 MiB per-allocation cap and bounded stdout/stderr. Uploaded filenames never become command arguments or storage paths. MOV external-track loading remains disabled, matching FFmpeg defaults. [FFprobe entry selection](https://www.ffmpeg.org/ffprobe.html), [MOV demuxer security options](https://ffmpeg.org/ffmpeg-formats.html#mov_002fmp4_002f3gp)

## Limits and storage

The default per-source limit follows ARTIFACT_MAX_BYTES at 1 GiB. Subtitles have a separate 2 MiB cap. ASSET_QUOTA_BYTES bounds the global source byte budget and defaults to 5 GiB. The catalog permits up to 10000 source records, with two concurrent uploads. Source metadata is capped at 32 streams and 8192-pixel dimensions. Timed source media is capped at one day. These bounds are independent of rendering output presets.

Pending uploads and deletion records reserve quota until resolved. Archived-project sources also consume quota. The underlying volume holds SQLite, old workflow artifacts, staging and outputs as well, so its available space remains an infrastructure limit. Request bodies have a 10-minute read deadline. File transfers use bounded streaming buffers, with only small signatures and bounded subtitle text inspected in memory.

Source files live under projects/{project-id}/assets/{asset-id}/source.ext. Files are published atomically through the existing storage backend. SQLite contains metadata and file references. The default filesystem is on the control-plane PVC. Existing optional S3 deployments can continue through the storage interface without changing the source API or requiring workers to receive S3 configuration.

## Publication and recovery

The backend stages and validates a source before reserving an UPLOADING metadata row and its byte quota. It publishes the file atomically, then exposes the row as READY. READY sources can be read, previewed and referenced by scenes. Internal storage keys, transfer state and process leases stay out of API responses.

A single-writer file lock protects startup cleanup and recovery for the metadata namespace. Recovery skips active uploads, verifies size and checksum before finishing publication left by a prior process, discards missing/corrupt pending files and completes interrupted deletions. A stale discard cannot remove an already-published file. Failed or cancelled current uploads are discarded after their active transfer ends. A disconnect during the final publication boundary may have an uncertain client outcome, so the authenticated catalog is authoritative for whether publication completed.

Upload staging is removed after each request and retried when ingestion is idle. Startup removes abandoned staging and unpublished filesystem temporary files within the backend-owned projects namespace. Cleanup does not follow directory symlinks. The recovery loop observes process cancellation and stops before the artifact store and database close.

## Ownership, previews and deletion

Project ownership is checked server-side. Browser mutations require the existing session CSRF token, while scripts can use an administrator Bearer token. GET/HEAD download endpoints support Range, a SHA-256 ETag, derived media types and safe inline filenames. A no-store cache policy and sandbox headers protect authenticated media access.

Deleting an asset first fences new references by changing it to DELETING. Any reference from a current or historical scene revision prevents deletion. Interrupted deletion is retried before its quota is released. Archiving a project preserves its sources and owner access to asset URLs and deletion of unreferenced sources. Project archival never silently removes source bytes.

Rendering, output revisions and worker-scoped download/upload credentials are implemented in their later roadmap tasks. R04 provides source ingestion and preservation independently of those execution contracts.
