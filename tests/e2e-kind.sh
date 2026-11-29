#!/bin/sh
# Run the mock workflow on an isolated, temporary kind cluster.
set -eu

for tool in kind docker helm kubectl python3; do
  command -v "$tool" >/dev/null || { printf 'missing tool: %s\n' "$tool" >&2; exit 1; }
done

prebuilt_image=${1:-}
workdir=$(mktemp -d /tmp/kubereel-e2e.XXXXXX)
suffix=$(basename "$workdir" | cut -d. -f2 | tr '[:upper:]' '[:lower:]')
cluster="kr-e2e-$suffix"
image="kubereel-e2e:$suffix"
kubeconfig="$workdir/kubeconfig"
forward_pid=""
cluster_owned=0
image_owned=0

cleanup() {
  if [ -n "$forward_pid" ]; then
    kill "$forward_pid" 2>/dev/null || :
    wait "$forward_pid" 2>/dev/null || :
  fi
  if [ "$cluster_owned" -eq 1 ]; then
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig" >/dev/null || printf 'failed to delete test cluster %s\n' "$cluster" >&2
  fi
  if [ "$image_owned" -eq 1 ]; then
    docker image rm "$image" >/dev/null || printf 'failed to remove test image %s\n' "$image" >&2
  fi
  python3 -c 'import shutil,sys; shutil.rmtree(sys.argv[1])' "$workdir"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

if kind get clusters | grep -Fxq "$cluster"; then
  printf 'test cluster already exists: %s\n' "$cluster" >&2
  exit 1
fi
if docker image inspect "$image" >/dev/null 2>&1; then
  printf 'test image already exists: %s\n' "$image" >&2
  exit 1
fi

if [ -n "$prebuilt_image" ]; then
  docker tag "$prebuilt_image" "$image"
else
  docker build -t "$image" .
fi
image_owned=1
./tests/docker-smoke.sh "$image"
cluster_owned=1
kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" \
  --image kindest/node:v1.32.2@sha256:f226345927d7e348497136874b6d207e0b32cc52154ad8323129352923a3142f --wait 120s
kind load docker-image "$image" --name "$cluster"
helm install kubereel ./charts/kubereel --kubeconfig "$kubeconfig" --namespace kubereel-test --create-namespace \
  --set image.repository=kubereel-e2e --set "image.tag=$suffix" --set image.pullPolicy=Never --wait --timeout 120s
kubectl --kubeconfig "$kubeconfig" wait --for=condition=Established crd/videoworkflows.kubereel.io --timeout=60s
cat >"$workdir/videoworkflow.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoWorkflow
metadata:
  name: sample
  namespace: kubereel-test
spec:
  inputs:
    - name: topic
      type: string
      required: true
  steps:
    - name: script
      type: llm
      providerRef: mock
      retry: {maxAttempts: 2}
      timeoutSeconds: 60
      resources:
        requests: {cpu: 100m, memory: 128Mi}
    - name: result
      type: output
      dependsOn: [script]
  outputs:
    - name: video
      from: result
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/videoworkflow.yaml"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videoworkflow sample -o json >"$workdir/videoworkflow.json"
python3 - "$workdir/videoworkflow.json" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as source:
    spec = json.load(source)["spec"]
assert spec["inputs"][0]["required"] is True
assert spec["steps"][0]["providerRef"] == "mock"
assert spec["steps"][0]["retry"]["maxAttempts"] == 2
assert spec["steps"][0]["timeoutSeconds"] == 60
assert spec["steps"][0]["resources"]["requests"]["cpu"] == "100m"
assert spec["steps"][1]["dependsOn"] == ["script"]
assert spec["outputs"][0]["from"] == "result"
PY
if printf '%s\n' 'apiVersion: kubereel.io/v1alpha1' 'kind: VideoWorkflow' 'metadata: {name: invalid, namespace: kubereel-test}' 'spec: {steps: []}' | kubectl --kubeconfig "$kubeconfig" apply --dry-run=server -f - >"$workdir/invalid.log" 2>&1; then
  printf 'invalid VideoWorkflow was accepted\n' >&2
  exit 1
fi
if ! grep -q 'spec.steps' "$workdir/invalid.log"; then
  cat "$workdir/invalid.log" >&2
  exit 1
fi
kubectl --kubeconfig "$kubeconfig" wait --for=condition=Established crd/videoruns.kubereel.io --timeout=60s
cat >"$workdir/videorun.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata:
  name: sample-run
  namespace: kubereel-test
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - name: script
        type: input
  inputs:
    topic: {stringValue: forest}
    clips: {integerValue: 2}
    enabled: {booleanValue: false}
    scale: {numberValue: 1.5}
  execution: {maxConcurrentSteps: 2, timeoutSeconds: 60}
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/videorun.yaml"
if kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun sample-run --type=merge -p '{"spec":{"workflowSnapshot":{"steps":[{"name":"changed","type":"output"}]}}}' >"$workdir/immutable.log" 2>&1; then
  printf 'VideoRun snapshot update was accepted\n' >&2
  exit 1
fi
if ! grep -q 'workflow snapshot is immutable' "$workdir/immutable.log"; then
  cat "$workdir/immutable.log" >&2
  exit 1
fi
if kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun sample-run --type=merge -p '{"spec":{"inputs":{"topic":{"integerValue":1}}}}' >"$workdir/invalid-input.log" 2>&1; then
  printf 'VideoRun input with multiple values was accepted\n' >&2
  exit 1
fi
if ! grep -q 'exactly one input value is required' "$workdir/invalid-input.log"; then
  cat "$workdir/invalid-input.log" >&2
  exit 1
fi
if kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun sample-run --type=merge -p '{"spec":{"inputs":{"topic":{"stringValue":"changed"}}}}' >"$workdir/immutable-input.log" 2>&1; then
  printf 'VideoRun input update was accepted\n' >&2
  exit 1
fi
if ! grep -q 'run inputs are immutable' "$workdir/immutable-input.log"; then
  cat "$workdir/immutable-input.log" >&2
  exit 1
fi
kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun sample-run --subresource=status --type=merge -p '{"status":{"phase":"Running","steps":[{"name":"script","phase":"Running","attempts":1,"providerRequestID":"request-1"}],"artifacts":["artifact-1"],"startedAt":"2026-01-01T00:00:00Z"}}'
kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun sample-run -o json >"$workdir/videorun.json"
python3 - "$workdir/videorun.json" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as source:
    run = json.load(source)
assert run["spec"]["cancelRequested"] is False
assert run["spec"]["inputs"]["enabled"]["booleanValue"] is False
assert run["spec"]["workflowSnapshot"]["steps"][0]["name"] == "script"
assert run["status"]["phase"] == "Running"
assert run["status"]["steps"][0]["providerRequestID"] == "request-1"
assert run["status"]["artifacts"] == ["artifact-1"]
PY
kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun sample-run --type=merge -p '{"spec":{"cancelRequested":true}}'
if kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun sample-run --subresource=status --type=merge \
  -p '{"status":{"steps":[{"name":"script","phase":"Running","jobConfig":{"image":"kubereel:test","instance":"kubereel","sharedStorage":false,"storageType":"s3","pullPolicy":"Never","ttlSeconds":60}}]}}' \
  >"$workdir/s3-invalid.log" 2>&1; then
  printf 'S3 jobConfig without bucket/region was accepted\n' >&2
  exit 1
fi
if ! grep -q 'S3 jobs require s3Bucket and s3Region' "$workdir/s3-invalid.log"; then
  cat "$workdir/s3-invalid.log" >&2
  exit 1
fi
kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun sample-run --subresource=status --type=merge \
  -p '{"status":{"steps":[{"name":"script","phase":"Running","jobConfig":{"image":"kubereel:test","instance":"kubereel","sharedStorage":false,"storageType":"s3","s3Bucket":"kubereel-cloud","s3Region":"us-west-2","workerServiceAccount":"kubereel-worker","pullPolicy":"Never","ttlSeconds":60}}]}}' >/dev/null
cat >"$workdir/reconcile-runs.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata:
  name: dag-valid
  namespace: kubereel-test
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - {name: first, type: input}
      - {name: second, type: output, dependsOn: [first]}
      - {name: independent, type: image}
---
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata:
  name: dag-invalid
  namespace: kubereel-test
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - {name: first, type: input, dependsOn: [missing]}
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/reconcile-runs.yaml"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Pending videorun/dag-valid --timeout=60s
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Failed videorun/dag-invalid --timeout=60s
kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun dag-valid -o json >"$workdir/dag-valid.json"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun dag-invalid -o json >"$workdir/dag-invalid.json"
python3 - "$workdir/dag-valid.json" "$workdir/dag-invalid.json" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as source:
    valid = json.load(source)
with open(sys.argv[2], encoding="utf-8") as source:
    invalid = json.load(source)
steps = {step["name"]: step for step in valid["status"]["steps"]}
assert steps["first"]["ready"] is True
assert steps["second"]["ready"] is False
assert steps["independent"]["ready"] is True
assert "unknown dependency" in invalid["status"]["error"]
PY
kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun dag-valid --subresource=status --type=merge -p '{"status":{"steps":[{"name":"first","phase":"Succeeded"},{"name":"second","phase":"Pending"},{"name":"independent","phase":"Pending"}]}}'
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.steps[1].ready}'=true videorun/dag-valid --timeout=60s
cat >"$workdir/mock-image-run.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata:
  name: mock-image-run
  namespace: kubereel-test
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - name: image
        type: image
        providerRef: mock
        timeoutSeconds: 60
        resources:
          requests: {cpu: 100m, memory: 128Mi}
          limits: {cpu: "1", memory: 512Mi}
  inputs:
    prompt: {stringValue: "VideoRun mock image"}
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/mock-image-run.yaml"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Succeeded videorun/mock-image-run --timeout=120s
artifact=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun mock-image-run -o jsonpath='{.status.artifacts[0]}')
kubectl --kubeconfig "$kubeconfig" -n kubereel-test exec deployment/kubereel-kubereel -- cat "/data/$artifact" >"$workdir/image.svg"
if ! grep -q 'VideoRun mock image' "$workdir/image.svg"; then
  printf 'VideoRun image artifact did not contain the prompt\n' >&2
  exit 1
fi
if printf '%s\n' 'apiVersion: kubereel.io/v1alpha1' 'kind: VideoWorkflow' 'metadata: {name: bad-ffmpeg, namespace: kubereel-test}' 'spec: {steps: [{name: render, type: ffmpeg}]}' | kubectl --kubeconfig "$kubeconfig" apply --dry-run=server -f - >"$workdir/ffmpeg-invalid.log" 2>&1; then
  printf 'ffmpeg step without configuration was accepted\n' >&2
  exit 1
fi
if printf '%s\n' 'apiVersion: kubereel.io/v1alpha1' 'kind: VideoWorkflow' 'metadata: {name: bad-ffmpeg-provider, namespace: kubereel-test}' 'spec: {steps: [{name: render, type: ffmpeg, providerRef: mock, ffmpeg: {operation: normalize, inputs: [inputs/source.mp4]}}]}' | kubectl --kubeconfig "$kubeconfig" apply --dry-run=server -f - >>"$workdir/ffmpeg-invalid.log" 2>&1; then
  printf 'ffmpeg step with providerRef was accepted\n' >&2
  exit 1
fi
kubectl --kubeconfig "$kubeconfig" -n kubereel-test exec deployment/kubereel-kubereel -- sh -eu -c '
  mkdir -p /data/inputs
  ffmpeg -nostdin -y -v error -f lavfi -i color=c=teal:s=640x480:r=10:d=1.2 -an -c:v mpeg4 /data/inputs/source.mp4
'
cat >"$workdir/ffmpeg-run.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata:
  name: ffmpeg-chain-run
  namespace: kubereel-test
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - name: trim
        type: ffmpeg
        timeoutSeconds: 60
        ffmpeg:
          operation: trim
          inputs: [inputs/source.mp4]
          startSeconds: 0.1
          durationSeconds: 0.6
      - name: resize
        type: ffmpeg
        dependsOn: [trim]
        timeoutSeconds: 60
        ffmpeg:
          operation: resize
          width: 320
          height: 180
    outputs:
      - name: final
        from: resize
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/ffmpeg-run.yaml"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Succeeded videorun/ffmpeg-chain-run --timeout=120s
resize_job=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun ffmpeg-chain-run -o jsonpath='{.status.steps[1].jobName}')
resize_id=$(printf '%s' "$resize_job" | sed 's/^kubereel-//;s/-render$//')
ffmpeg_artifact="workflows/$resize_id/output.mp4"
if ! kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun ffmpeg-chain-run -o jsonpath='{.status.artifacts[*]}' | grep -Fq "$ffmpeg_artifact"; then
  printf 'missing rendered artifact in VideoRun status: %s\n' "$ffmpeg_artifact" >&2
  exit 1
fi
ffmpeg_probe=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test exec deployment/kubereel-kubereel -- ffprobe -v error -select_streams v:0 -show_entries stream=codec_name,width,height -of csv=p=0 "/data/$ffmpeg_artifact")
if [ "$ffmpeg_probe" != "h264,320,180" ]; then
  printf 'unexpected FFmpeg output stream: %s\n' "$ffmpeg_probe" >&2
  exit 1
fi
cat >"$workdir/mock-e2e-run.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata:
  name: mock-e2e-video-run
  namespace: kubereel-test
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - name: script
        type: llm
        providerRef: mock
        timeoutSeconds: 60
      - name: image-1
        type: image
        providerRef: mock
        dependsOn: [script]
        timeoutSeconds: 60
      - name: image-2
        type: image
        providerRef: mock
        dependsOn: [script]
        timeoutSeconds: 60
      - name: video-1
        type: video
        providerRef: mock
        dependsOn: [image-1]
        timeoutSeconds: 60
      - name: video-2
        type: video
        providerRef: mock
        dependsOn: [image-2]
        timeoutSeconds: 60
      - name: render
        type: ffmpeg
        dependsOn: [video-1, video-2]
        timeoutSeconds: 60
        ffmpeg:
          operation: render_mp4
          aspectRatio: "9:16"
          fps: 24
    outputs:
      - name: final-video
        from: render
  inputs:
    topic: {stringValue: "Unknown creatures in the forest"}
    style: {stringValue: "Found footage horror"}
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/mock-e2e-run.yaml"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Succeeded videorun/mock-e2e-video-run --timeout=180s
e2e_render_job=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun mock-e2e-video-run -o jsonpath='{.status.steps[5].jobName}')
e2e_render_id=$(printf '%s' "$e2e_render_job" | sed 's/^kubereel-//;s/-render$//')
e2e_mp4_probe=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test exec deployment/kubereel-kubereel -- ffprobe -v error -select_streams v:0 -show_entries stream=codec_name,width,height -of csv=p=0 "/data/workflows/$e2e_render_id/output.mp4")
if [ "$e2e_mp4_probe" != "h264,720,1280" ]; then
  printf 'unexpected Mock E2E MP4 stream: %s\n' "$e2e_mp4_probe" >&2
  exit 1
fi
cat >"$workdir/cancel-run.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata:
  name: cancel-run
  namespace: kubereel-test
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - name: image
        type: image
        providerRef: mock
        resources:
          requests: {cpu: "1000000", memory: 128Mi}
          limits: {cpu: "1000000", memory: 512Mi}
  inputs:
    prompt: {stringValue: "Cancel this Job"}
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/cancel-run.yaml"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Running videorun/cancel-run --timeout=60s
cancel_job=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun cancel-run -o jsonpath='{.status.steps[0].jobName}')
kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch videorun cancel-run --type=merge -p '{"spec":{"cancelRequested":true}}'
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Cancelled videorun/cancel-run --timeout=120s
if [ -n "$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get job "$cancel_job" --ignore-not-found -o name)" ]; then
  printf 'cancelled Job still exists\n' >&2
  exit 1
fi
cat >"$workdir/recovery-runs.yaml" <<'YAML'
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata: {name: recover-existing, namespace: kubereel-test}
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - name: image
        type: image
        providerRef: mock
        resources:
          requests: {cpu: "1000000", memory: 128Mi}
          limits: {cpu: "1000000", memory: 512Mi}
  inputs:
    prompt: {stringValue: "Recover existing Job"}
---
apiVersion: kubereel.io/v1alpha1
kind: VideoRun
metadata: {name: recover-missing, namespace: kubereel-test}
spec:
  workflowRef: sample
  workflowSnapshot:
    steps:
      - name: image
        type: image
        providerRef: mock
        resources:
          requests: {cpu: "1000000", memory: 128Mi}
          limits: {cpu: "1000000", memory: 512Mi}
  inputs:
    prompt: {stringValue: "Recover missing Job"}
YAML
kubectl --kubeconfig "$kubeconfig" apply -f "$workdir/recovery-runs.yaml"
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Running videorun/recover-existing videorun/recover-missing --timeout=60s
existing_uid=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun recover-existing -o jsonpath='{.metadata.uid}')
missing_uid=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videorun recover-missing -o jsonpath='{.metadata.uid}')
python3 - "$kubeconfig" "$existing_uid" "$missing_uid" "$workdir/recovery-jobs" <<'PY'
import selectors, subprocess, sys

names = []
for uid in sys.argv[2:4]:
    command = ["kubectl", "--kubeconfig", sys.argv[1], "-n", "kubereel-test", "get", "jobs", "-l", "kubereel.io/videorun=" + uid, "--watch", "-o", "name"]
    process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
    try:
        selector = selectors.DefaultSelector()
        selector.register(process.stdout, selectors.EVENT_READ)
        if not selector.select(timeout=60):
            raise RuntimeError("timed out waiting for recovery Job")
        name = process.stdout.readline().strip()
        if not name:
            raise RuntimeError("Job watch ended without a Job")
        names.append(name)
    finally:
        process.terminate()
        process.wait(timeout=5)
with open(sys.argv[4], "w", encoding="utf-8") as output:
    output.write("\n".join(names))
PY
existing_job=$(sed -n '1p' "$workdir/recovery-jobs")
missing_job=$(sed -n '2p' "$workdir/recovery-jobs")
kubectl --kubeconfig "$kubeconfig" -n kubereel-test scale deployment/kubereel-kubereel --replicas=0
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=delete pod -l kubereel.io/control-plane=kubereel --timeout=90s
kubectl --kubeconfig "$kubeconfig" -n kubereel-test patch "$existing_job" --subresource=status --type=merge -p '{"status":{"active":0,"failed":1,"conditions":[{"type":"FailureTarget","status":"True","reason":"SimulatedFailure"},{"type":"Failed","status":"True","reason":"SimulatedFailure"}]}}'
kubectl --kubeconfig "$kubeconfig" -n kubereel-test delete "$missing_job" --cascade=foreground --wait=true --timeout=90s
kubectl --kubeconfig "$kubeconfig" -n kubereel-test set env deployment/kubereel-kubereel JOB_TTL_SECONDS=7200
kubectl --kubeconfig "$kubeconfig" -n kubereel-test scale deployment/kubereel-kubereel --replicas=1
kubectl --kubeconfig "$kubeconfig" -n kubereel-test rollout status deployment/kubereel-kubereel --timeout=120s
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=Failed videorun/recover-existing --timeout=60s
kubectl --kubeconfig "$kubeconfig" -n kubereel-test wait --for=jsonpath='{.status.phase}'=RequiresReview videorun/recover-missing --timeout=60s
if [ -n "$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get jobs -l "kubereel.io/videorun=$missing_uid" -o name)" ]; then
  printf 'missing Job was unexpectedly resubmitted\n' >&2
  exit 1
fi
kubectl --kubeconfig "$kubeconfig" -n kubereel-test port-forward --address 127.0.0.1 service/kubereel-kubereel :8080 >"$workdir/forward.log" 2>&1 &
forward_pid=$!
port=""
for attempt in $(seq 1 30); do
  port=$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) -> 8080$/\1/p' "$workdir/forward.log" | head -1)
  if [ -n "$port" ]; then break; fi
  if ! kill -0 "$forward_pid" 2>/dev/null; then cat "$workdir/forward.log" >&2; exit 1; fi
  sleep 1
done
if [ -z "$port" ]; then printf 'port-forward did not become ready\n' >&2; exit 1; fi

python3 - "$port" "$workdir/workflow-id" "$workdir/auth-token" "$workdir/final-video-id" <<'PY'
import http.cookiejar, json, re, sys, time, urllib.error, urllib.parse, urllib.request

base = f'http://127.0.0.1:{sys.argv[1]}'

# 1. Management API must reject unauthenticated access prior to setup.
try:
    urllib.request.urlopen(base + '/api/providers', timeout=5)
except urllib.error.HTTPError as error:
    if error.code != 401:
        raise
else:
    raise RuntimeError('unauthenticated /api/providers succeeded before setup')

# 2. Complete one-time initial administrator setup via REST API; verify duplicate setup returns 409.
setup_req = urllib.request.Request(
    base + '/api/v1/auth/setup',
    data=b'{"username":"admin","password":"kubereel-e2e-password-123"}',
    headers={'Content-Type': 'application/json'},
    method='POST',
)
with urllib.request.urlopen(setup_req, timeout=5) as response:
    setup_payload = json.load(response)
api_token = setup_payload['token']
auth_headers = {'Authorization': f'Bearer {api_token}'}

dup_setup = urllib.request.Request(
    base + '/api/v1/auth/setup',
    data=b'{"username":"admin2","password":"kubereel-e2e-password-123"}',
    headers={'Content-Type': 'application/json'},
    method='POST',
)
try:
    urllib.request.urlopen(dup_setup, timeout=5)
except urllib.error.HTTPError as error:
    if error.code != 409:
        raise
else:
    raise RuntimeError('duplicate setup succeeded')

# Project/scene metadata uses SQLite and the same authenticated HTTP entry point.
workspace_create = urllib.request.Request(
    base + '/api/v1/projects', data=b'{"spec":{"name":"Rendering workspace"}}',
    headers={**auth_headers, 'Content-Type': 'application/json'}, method='POST',
)
with urllib.request.urlopen(workspace_create, timeout=10) as response:
    workspace = json.load(response)
    assert response.status == 201 and workspace['version'] == 1
workspace_path = '/api/v1/projects/' + workspace['id']
scene_create = urllib.request.Request(
    base + workspace_path + '/scenes', data=b'{"version":1,"spec":{"name":"Draft scene"}}',
    headers={**auth_headers, 'Content-Type': 'application/json'}, method='POST',
)
with urllib.request.urlopen(scene_create, timeout=10) as response:
    scene = json.load(response)
    assert response.status == 201 and scene['revision'] == 1
    assert scene['spec']['settings'] == workspace['spec']['settings']
workspace_get = urllib.request.Request(base + workspace_path, headers=auth_headers)
with urllib.request.urlopen(workspace_get, timeout=10) as response:
    assert json.load(response)['version'] == 2
print('Persistent project and scene API verified through the control plane')

# Stream a real PNG source through the same backend Artifact API used by the workspace.
import hashlib, struct, zlib

def png_chunk(kind, payload):
    return struct.pack('!I', len(payload)) + kind + payload + struct.pack('!I', zlib.crc32(kind + payload) & 0xffffffff)
png_source = b'\x89PNG\r\n\x1a\n' + png_chunk(b'IHDR', struct.pack('!IIBBBBB', 16, 16, 8, 2, 0, 0, 0))
png_source += png_chunk(b'IDAT', zlib.compress((b'\x00' + bytes(16 * 3)) * 16)) + png_chunk(b'IEND', b'')
source_hash = hashlib.sha256(png_source).hexdigest()
source_upload = urllib.request.Request(
    base + workspace_path + '/assets?name=source.png', data=png_source,
    headers={**auth_headers, 'Content-Type': 'application/octet-stream', 'X-Content-SHA256': source_hash}, method='POST',
)
with urllib.request.urlopen(source_upload, timeout=15) as response:
    source_asset = json.load(response)
    assert response.status == 201 and source_asset['sha256'] == source_hash
    assert source_asset['media']['streams'][0]['width'] == 16
source_path = workspace_path + '/assets/' + source_asset['id']
with urllib.request.urlopen(urllib.request.Request(base + source_path + '/download', headers={**auth_headers, 'Range': 'bytes=0-3'}), timeout=5) as response:
    assert response.status == 206 and response.read() == png_source[:4]
with open(sys.argv[2] + '.source-asset', 'w', encoding='utf-8') as output:
    json.dump({'path': source_path, 'sha256': source_hash}, output)
print('Streaming project asset upload, media probe and Range preview verified')

# Exercise workflow definition CRUD through real CRD validation and RBAC.
def workflow_request(method, path='', payload=None, expected=200, headers=auth_headers):
    request = urllib.request.Request(
        base + '/api/v1/workflows' + path,
        data=None if payload is None else json.dumps(payload).encode(),
        method=method, headers={**headers, 'Content-Type': 'application/json'},
    )
    try:
        with urllib.request.urlopen(request, timeout=10) as response:
            assert response.status == expected
            body = response.read()
        return json.loads(body) if body else None
    except urllib.error.HTTPError as error:
        if error.code != expected:
            raise RuntimeError(f'workflow API {method} {path}: {error.code} {error.read()}') from error

workflow_request('GET', expected=401, headers={})
good_step = {'name': 'image', 'type': 'image', 'providerRef': 'mock', 'retry': {'maxAttempts': 2}}
workflow_request('POST', payload={
    'id': 'invalid-definition', 'spec': {'steps': [{**good_step, 'unexpectedField': True}]},
}, expected=400)
workflow_request('POST', payload={
    'id': 'invalid-definition', 'spec': {'steps': [{**good_step, 'dependsOn': ['missing']}]},
}, expected=400)
created = workflow_request('POST', payload={
    'id': 'managed-definition', 'spec': {'steps': [good_step], 'outputs': [{'name': 'image', 'from': 'image'}]},
}, expected=201)
version = created['resourceVersion']
assert version and created['spec']['steps'] == [good_step]
workflow_request('POST', payload={'id': 'managed-definition', 'spec': {'steps': [good_step]}}, expected=409)
page = workflow_request('GET', '?limit=1')
assert len(page['items']) == 1 and page['continue']
next_page = workflow_request('GET', '?limit=1&' + urllib.parse.urlencode({'continue': page['continue']}))
assert len(next_page['items']) == 1 and next_page['items'][0]['id'] != page['items'][0]['id']
workflow_request('PATCH', '/managed-definition', {'spec': {'outputs': [{'name': 'bad', 'from': 'missing'}]}}, expected=400)
updated = workflow_request('PATCH', '/managed-definition', {'resourceVersion': version, 'spec': {'description': 'updated'}})
assert updated['spec']['steps'] == [good_step] and updated['spec']['description'] == 'updated'
workflow_request('PATCH', '/managed-definition', {'resourceVersion': version, 'spec': {'description': 'stale'}}, expected=409)
assert workflow_request('GET', '/managed-definition')['spec']['description'] == 'updated'
# Submit the persisted definition, inspect results and logs, then retry a failed run.
def run_request(method, path, payload=None, expected=200):
    request = urllib.request.Request(
        base + '/api/v1' + path,
        data=None if payload is None else json.dumps(payload).encode(),
        method=method, headers={**auth_headers, 'Content-Type': 'application/json'},
    )
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            assert response.status == expected
            return json.load(response)
    except urllib.error.HTTPError as error:
        if error.code != expected:
            raise RuntimeError(f'execution API {method} {path}: {error.code} {error.read()}') from error

def wait_run(path, phase):
    deadline = time.monotonic() + 75
    while time.monotonic() < deadline:
        run = run_request('GET', path)
        if run['phase'] == phase:
            return run
        if run['phase'] in ['Succeeded', 'Failed', 'RequiresReview', 'Cancelled']:
            raise RuntimeError(f'unexpected execution state: {run}')
        time.sleep(1)
    raise RuntimeError(f'run did not reach {phase}: {path}')

launch = '/workflows/managed-definition/runs'
run = run_request('POST', launch, {'inputs': {'prompt': {'stringValue': 'Mock via run API'}}}, 202)
run_path = '/runs/' + run['id']
assert run['workflowId'] == 'managed-definition'
assert run_request('GET', '/runs?limit=1')['items']
completed = wait_run(run_path, 'Succeeded')
assert completed['steps'][0]['name'] == 'image'
assert len(run_request('GET', run_path + '/artifacts')['items']) == 1
artifact_page = run_request('GET', '/artifacts?' + urllib.parse.urlencode({'runId': run['id'], 'limit': 1}))
artifact = artifact_page['items'][0]
assert artifact['runId'] == run['id'] and artifact['name'] == 'scene.svg' and artifact['sizeBytes'] > 0
artifact_path = '/artifacts/' + artifact['id']
assert run_request('GET', artifact_path) == artifact
download_url = base + '/api/v1' + artifact_path + '/download'
try:
    urllib.request.urlopen(download_url, timeout=10)
except urllib.error.HTTPError as error:
    assert error.code == 401
else:
    raise RuntimeError('unauthenticated artifact download succeeded')
ranged = urllib.request.Request(download_url, headers={**auth_headers, 'Range': 'bytes=0-3'})
with urllib.request.urlopen(ranged, timeout=10) as response:
    assert response.status == 206 and response.read() == b'<svg'
    assert response.headers['Content-Disposition'].startswith('attachment')
deleted = urllib.request.Request(base + '/api/v1' + artifact_path, method='DELETE', headers=auth_headers)
with urllib.request.urlopen(deleted, timeout=10) as response:
    assert response.status == 204
run_request('GET', artifact_path, expected=404)
assert run_request('GET', '/artifacts?' + urllib.parse.urlencode({'runId': run['id']}))['items'] == []

assert run_request('GET', run_path + '/logs?step=image&tailLines=10')['step'] == 'image'
run_request('POST', run_path + '/cancel', expected=409)
run_request('POST', run_path + '/retry', {}, 409)
failed = run_request('POST', launch, {}, 202)
failed_path = '/runs/' + failed['id']
wait_run(failed_path, 'Failed')
retry = run_request('POST', failed_path + '/retry', {}, 202)
assert retry['id'] != failed['id']
assert run_request('POST', failed_path + '/retry', {}, 202)['id'] == retry['id']

# An input node keeps this run pending until the cancellation request is reconciled.
workflow_request('POST', payload={'id': 'cancellable-definition', 'spec': {
    'steps': [{'name': 'input', 'type': 'input'}],
}}, expected=201)
cancellable = run_request('POST', '/workflows/cancellable-definition/runs', {}, 202)
cancel_path = '/runs/' + cancellable['id']
run_request('POST', cancel_path + '/cancel', expected=202)
wait_run(cancel_path, 'Cancelled')
workflow_request('DELETE', '/cancellable-definition', expected=204)

workflow_request('DELETE', '/managed-definition', expected=204)
workflow_request('GET', '/managed-definition', expected=404)
assert run_request('GET', run_path)['phase'] == 'Succeeded'

workflow_request('POST', payload={'id': 'scheduled-definition', 'spec': {
    'inputs': [{'name': 'prompt', 'type': 'string', 'required': True}],
    'steps': [good_step],
}}, expected=201)
schedule_path = '/scheduled-definition/schedule'
workflow_request('GET', schedule_path, expected=401, headers={})
workflow_request('PUT', schedule_path, {'cron': 'invalid'}, expected=400)
workflow_request('PUT', schedule_path, {'cron': '* * * * *'}, expected=400)
config = {'cron': '* * * * *', 'inputs': {'prompt': {'stringValue': 'Scheduled Mock'}}}
paused = workflow_request('PUT', schedule_path, {**config, 'paused': True})
assert paused['paused'] is True and not paused.get('lastRunId')
assert workflow_request('GET', schedule_path)['cron'] == config['cron']
enabled = workflow_request('PUT', schedule_path, config)
assert not enabled.get('paused')
assert workflow_request('PUT', schedule_path, config)['updatedAt'] == enabled['updatedAt']
deadline = time.monotonic() + 85
while time.monotonic() < deadline:
    scheduled = workflow_request('GET', schedule_path)
    if scheduled.get('lastRunId'):
        break
    time.sleep(2)
else:
    raise RuntimeError('scheduled workflow did not produce a VideoRun')
scheduled_path = '/runs/' + scheduled['lastRunId']
assert scheduled['lastRunId'].startswith('scheduled-')
workflow_request('DELETE', schedule_path, expected=204)
workflow_request('GET', schedule_path, expected=404)
assert wait_run(scheduled_path, 'Succeeded')['workflowId'] == 'scheduled-definition'

with urllib.request.urlopen(base + '/version', timeout=10) as response:
    assert json.load(response)['version']
try:
    urllib.request.urlopen(base + '/metrics', timeout=10)
except urllib.error.HTTPError as error:
    assert error.code == 401
else:
    raise RuntimeError('metrics endpoint accepted an unauthenticated request')
request = urllib.request.Request(base + '/metrics', headers=auth_headers)
with urllib.request.urlopen(request, timeout=10) as response:
    metrics = response.read().decode()
assert re.search(r'^kubereel_executions_completed_total [1-9]', metrics, re.M)
assert re.search(r'^kubereel_artifacts_generated_total [1-9]', metrics, re.M)
assert 'kubereel_execution_duration_seconds_count{outcome="Succeeded"}' in metrics
assert 'kubereel_step_duration_seconds_count{outcome="Succeeded"}' in metrics
assert 'kubereel_active_jobs ' in metrics
assert scheduled['lastRunId'] not in metrics

workflow_request('DELETE', '/scheduled-definition', expected=204)


# 3. Verify authenticated API workflow execution and protected MP4 artifact download.
providers_req = urllib.request.Request(base + '/api/providers', headers=auth_headers)
with urllib.request.urlopen(providers_req, timeout=5) as response:
    providers = json.load(response)
if not any(p['id'] == 'mock' and p['available'] for p in providers):
    raise RuntimeError('Mock provider is unavailable')
if len(providers) != 1:
    raise RuntimeError('unexpected provider in registry')

blocked = urllib.request.Request(
    base + '/api/workflows',
    data=b'{"prompt":"test","provider":"unknown"}',
    headers={**auth_headers, 'Content-Type': 'application/json'},
    method='POST',
)
try:
    urllib.request.urlopen(blocked, timeout=5)
except urllib.error.HTTPError as error:
    if error.code != 400:
        raise
else:
    raise RuntimeError('unavailable provider was accepted')

request = urllib.request.Request(
    base + '/api/workflows',
    data=b'{"prompt":"KubeReel mock workflow","provider":"mock"}',
    headers={**auth_headers, 'Content-Type': 'application/json'},
    method='POST',
)
with urllib.request.urlopen(request, timeout=5) as response:
    workflow = json.load(response)
workflow_id = workflow['id']
with open(sys.argv[2], 'w', encoding='utf-8') as output:
    output.write(workflow_id)
deadline = time.monotonic() + 120
while time.monotonic() < deadline:
    status_req = urllib.request.Request(base + '/api/workflows/' + workflow_id, headers=auth_headers)
    with urllib.request.urlopen(status_req, timeout=5) as response:
        workflow = json.load(response)
    if workflow['status'] == 'failed':
        raise RuntimeError(workflow.get('error', 'workflow failed'))
    if workflow['status'] == 'succeeded':
        try:
            urllib.request.urlopen(base + '/api/workflows/' + workflow_id + '/artifact', timeout=5)
        except urllib.error.HTTPError as error:
            if error.code != 401:
                raise
        else:
            raise RuntimeError('unauthenticated artifact download succeeded')

        dl_req = urllib.request.Request(base + '/api/workflows/' + workflow_id + '/artifact', headers=auth_headers)
        with urllib.request.urlopen(dl_req, timeout=5) as response:
            content_type = response.headers.get('Content-Type', '')
            artifact = response.read()
        if content_type != 'video/mp4' or len(artifact) < 24 or artifact[4:8] != b'ftyp':
            raise RuntimeError(f'unexpected MP4 artifact: type={content_type}, len={len(artifact)}')
        print('Mock workflow and protected MP4 artifact verified')
        break
    time.sleep(2)
else:
    raise RuntimeError('workflow timed out')

# 4. Sign into the Web UI with session cookie + CSRF token and run a UI workflow.
jar = http.cookiejar.CookieJar()
browser = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

login_data = urllib.parse.urlencode({
    'username': 'admin',
    'password': 'kubereel-e2e-password-123',
    'next': '/workflows',
}).encode('utf-8')
login_req = urllib.request.Request(
    base + '/login',
    data=login_data,
    headers={'Content-Type': 'application/x-www-form-urlencoded'},
    method='POST',
)
with browser.open(login_req, timeout=5) as response:
    form_html = response.read().decode('utf-8')
    if 'Run mock workflow' not in form_html:
        raise RuntimeError('mock workflow form missing after login')

csrf_match = re.search(r'name="csrf_token"\s+value="([^"]+)"', form_html)
if not csrf_match:
    raise RuntimeError('missing csrf_token in workflow form')
csrf_token = csrf_match.group(1)

with urllib.request.urlopen(base + '/', timeout=5) as response:
    if urllib.parse.urlparse(response.url).path != '/login':
        raise RuntimeError('unauthenticated dashboard must redirect to login')

with browser.open(base + '/', timeout=5) as response:
    dashboard = response.read().decode('utf-8')
    if urllib.parse.urlparse(response.url).path != '/dashboard':
        raise RuntimeError('authenticated root must redirect to the dashboard')
    if response.headers.get('Cache-Control') != 'no-store' or not response.headers.get('Content-Security-Policy'):
        raise RuntimeError('dashboard document must use no-store and enforce a content security policy')
assets = re.findall(r'(?:src|href)="(/dashboard-static/assets/[^"]+)"', dashboard)
asset_types = {'.js': 'text/javascript', '.css': 'text/css'}
if {asset.rsplit('.', 1)[-1] for asset in assets} != {'js', 'css'}:
    raise RuntimeError('dashboard document did not reference the embedded JavaScript and CSS assets')
for asset in assets:
    with browser.open(base + asset, timeout=5) as response:
        if response.headers.get_content_type() != asset_types['.' + asset.rsplit('.', 1)[-1]]:
            raise RuntimeError('dashboard asset has an incorrect content type')
        if 'immutable' not in response.headers.get('Cache-Control', '') or not response.read():
            raise RuntimeError('dashboard asset is empty or missing its immutable cache policy')

with browser.open(base + '/login', timeout=5) as response:
    if urllib.parse.urlparse(response.url).path != '/dashboard':
        raise RuntimeError('signed-in login should return to the dashboard')

with browser.open(base + '/api/v1/auth/me', timeout=5) as response:
    user = json.load(response)
    if user['username'] != 'admin' or user['csrfToken'] != csrf_token:
        raise RuntimeError('dashboard API did not authenticate the browser cookie')
operation = urllib.request.Request(
    base + '/api/v1/auth/tokens',
    data=b'{"name":"dashboard-e2e"}',
    headers={'Content-Type': 'application/json', 'X-CSRF-Token': user['csrfToken']},
    method='POST',
)
with browser.open(operation, timeout=5) as response:
    issued = json.load(response)
    if response.status != 201 or not issued.get('token'):
        raise RuntimeError('dashboard cookie and CSRF token failed to authorize the API request')
with browser.open(base + '/api/v1/auth/tokens', timeout=5) as response:
    token = next(item for item in json.load(response) if item['name'] == 'dashboard-e2e')
revoke = urllib.request.Request(
    base + '/api/v1/auth/tokens/' + token['id'],
    headers={'X-CSRF-Token': user['csrfToken']},
    method='DELETE',
)
with browser.open(revoke, timeout=5) as response:
    if response.status != 204:
        raise RuntimeError('dashboard could not revoke the API token')

visual_wf_create = urllib.request.Request(
    base + '/api/v1/workflows',
    data=json.dumps({
        'id': 'visual-editor-e2e',
        'spec': {
            'description': 'Visual editor DAG test',
            'inputs': [{'name': 'prompt', 'type': 'string', 'required': True}],
            'steps': [
                {'name': 'script', 'type': 'llm', 'providerRef': 'mock'},
                {'name': 'scene', 'type': 'video', 'providerRef': 'mock', 'dependsOn': ['script']},
                {
                    'name': 'render',
                    'type': 'ffmpeg',
                    'dependsOn': ['scene'],
                    'ffmpeg': {'operation': 'render_mp4', 'aspectRatio': '16:9'},
                },
            ],
            'outputs': [{'name': 'video', 'from': 'render'}],
        },
    }).encode('utf-8'),
    headers={'Content-Type': 'application/json', 'X-CSRF-Token': user['csrfToken']},
    method='POST',
)
with browser.open(visual_wf_create, timeout=5) as response:
    created_wf = json.load(response)
    if response.status != 201 or len(created_wf['spec']['steps']) != 3:
        raise RuntimeError('visual editor workflow creation failed')

visual_wf_patch = urllib.request.Request(
    base + '/api/v1/workflows/visual-editor-e2e',
    data=json.dumps({
        'resourceVersion': created_wf['resourceVersion'],
        'spec': {
            'description': None,
            'inputs': [{'name': 'prompt', 'type': 'string', 'required': True}],
            'steps': [
                {'name': 'intro-clip', 'type': 'video', 'providerRef': 'mock'},
                {
                    'name': 'render',
                    'type': 'ffmpeg',
                    'dependsOn': ['intro-clip'],
                    'ffmpeg': {'operation': 'render_mp4', 'aspectRatio': '9:16'},
                },
            ],
            'outputs': [{'name': 'video', 'from': 'render'}],
        },
    }).encode('utf-8'),
    headers={'Content-Type': 'application/json', 'X-CSRF-Token': user['csrfToken']},
    method='PATCH',
)
with browser.open(visual_wf_patch, timeout=5) as response:
    patched_wf = json.load(response)
    if response.status != 200 or 'description' in patched_wf['spec'] or len(patched_wf['spec']['steps']) != 2:
        raise RuntimeError('visual editor workflow patch failed')

visual_wf_delete = urllib.request.Request(
    base + '/api/v1/workflows/visual-editor-e2e',
    headers={'X-CSRF-Token': user['csrfToken']},
    method='DELETE',
)
with browser.open(visual_wf_delete, timeout=5) as response:
    if response.status != 204:
        raise RuntimeError('visual editor workflow delete failed')

with browser.open(base + '/api/v1/artifacts?runId=mock-e2e-video-run', timeout=5) as response:
    media_page = json.load(response)
media_items = media_page.get('items', [])
media_names = {entry['name'] for entry in media_items}
if not {'script.json', 'scene.svg', 'clip.mp4', 'output.mp4'}.issubset(media_names):
    raise RuntimeError(f'Media Library missing expected run outputs: {media_names}')

final_video = next(entry for entry in media_items if entry['name'] == 'output.mp4')
with browser.open(base + '/api/v1/artifacts/' + urllib.parse.quote(final_video['id'], safe=''), timeout=5) as response:
    meta = json.load(response)
    if meta['contentType'] != 'video/mp4' or meta['sizeBytes'] < 24:
        raise RuntimeError(f'unexpected final video metadata: {meta}')

range_preview = urllib.request.Request(
    base + '/api/v1/artifacts/' + urllib.parse.quote(final_video['id'], safe='') + '/download',
    headers={'Range': 'bytes=4-7'},
)
with browser.open(range_preview, timeout=5) as response:
    if response.status != 206 or response.read() != b'ftyp':
        raise RuntimeError('Media Library video Range preview failed')

clip_item = next(entry for entry in media_items if entry['name'] == 'clip.mp4')
delete_clip = urllib.request.Request(
    base + '/api/v1/artifacts/' + urllib.parse.quote(clip_item['id'], safe=''),
    headers={'X-CSRF-Token': user['csrfToken']},
    method='DELETE',
)
with browser.open(delete_clip, timeout=5) as response:
    if response.status != 204:
        raise RuntimeError('Media Library artifact delete failed')
with open(sys.argv[3], 'w', encoding='utf-8') as token_out:
    token_out.write(api_token)
with open(sys.argv[4], 'w', encoding='utf-8') as vid_out:
    vid_out.write(final_video['id'])
print('Embedded dashboard, visual workflow DAG API, Media Library, and CSRF-protected actions verified')

form_body = urllib.parse.urlencode({
    'prompt': 'UI mock workflow',
    'csrf_token': csrf_token,
}).encode('utf-8')
form = urllib.request.Request(
    base + '/workflows',
    data=form_body,
    headers={'Content-Type': 'application/x-www-form-urlencoded'},
    method='POST',
)
with browser.open(form, timeout=5) as response:
    ui_id = response.geturl().rsplit('/', 1)[-1]
    if b'Workflow status' not in response.read():
        raise RuntimeError('mock workflow status page missing')
deadline = time.monotonic() + 120
while time.monotonic() < deadline:
    ui_status_req = urllib.request.Request(base + '/api/workflows/' + ui_id, headers=auth_headers)
    with urllib.request.urlopen(ui_status_req, timeout=5) as response:
        workflow = json.load(response)
    if workflow['status'] == 'failed':
        raise RuntimeError(workflow.get('error', 'UI workflow failed'))
    if workflow['status'] == 'succeeded':
        with browser.open(base + '/workflows/' + ui_id, timeout=5) as response:
            body = response.read()
            if b'Download mock MP4' not in body or b'<video' not in body:
                raise RuntimeError('completed UI workflow has no MP4 player or download link')
        print('Authenticated Mock workflow UI verified')
        break
    time.sleep(2)
else:
    raise RuntimeError('UI workflow timed out')
PY

workflow_id=$(cat "$workdir/workflow-id")
jobs_cleaned=0
for attempt in $(seq 1 30); do
  remaining=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get jobs -l "kubereel.io/workflow=$workflow_id" -o name)
  if [ -z "$remaining" ]; then
    printf 'Workflow Jobs cleaned up\n'
    jobs_cleaned=1
    break
  fi
  sleep 1
done
if [ "$jobs_cleaned" -ne 1 ]; then
  printf 'Workflow Jobs were not cleaned up\n' >&2
  exit 1
fi

# Verify single-container permanent workload topology before upgrade.
cp_containers=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get pods -l kubereel.io/control-plane=kubereel -o jsonpath='{.items[*].spec.containers[*].name}')
if [ "$cp_containers" != "kubereel" ]; then
  printf 'expected single permanent kubereel container, got: %s\n' "$cp_containers" >&2
  exit 1
fi

# Verify consistent PVC data backup before upgrade.
kubectl --kubeconfig "$kubeconfig" -n kubereel-test exec deployment/kubereel-kubereel -- tar -C /data -czf - kubereel.db >"$workdir/data-backup.tar.gz"
if ! tar -tzf "$workdir/data-backup.tar.gz" | grep -Fxq 'kubereel.db'; then
  printf 'backup archive did not include kubereel.db\n' >&2
  exit 1
fi

# Stop pre-upgrade port-forward before Recreate rollout replaces the Pod.
kill "$forward_pid" 2>/dev/null || :
wait "$forward_pid" 2>/dev/null || :
forward_pid=""

# Apply CRDs server-side and validate Helm upgrade with NetworkPolicy enabled.
kubectl --kubeconfig "$kubeconfig" apply --server-side -f ./charts/kubereel/crds/ >/dev/null
helm upgrade kubereel ./charts/kubereel --kubeconfig "$kubeconfig" --namespace kubereel-test \
  --set image.repository=kubereel-e2e \
  --set "image.tag=$suffix" \
  --set image.pullPolicy=Never \
  --set execution.jobTTLSeconds=7200 \
  --set execution.maxConcurrentJobs=6 \
  --set networkPolicy.enabled=true \
  --wait --timeout 120s

upgraded_max=$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get deployment kubereel-kubereel -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="MAX_CONCURRENT_JOBS")].value}')
if [ "$upgraded_max" != "6" ]; then
  printf 'expected upgraded MAX_CONCURRENT_JOBS=6, got: %s\n' "$upgraded_max" >&2
  exit 1
fi
kubectl --kubeconfig "$kubeconfig" -n kubereel-test get networkpolicy kubereel-kubereel kubereel-kubereel-jobs >/dev/null

kubectl --kubeconfig "$kubeconfig" -n kubereel-test port-forward --address 127.0.0.1 service/kubereel-kubereel :8080 >"$workdir/forward-upgraded.log" 2>&1 &
forward_pid=$!
port=""
for attempt in $(seq 1 30); do
  port=$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) -> 8080$/\1/p' "$workdir/forward-upgraded.log" | head -1)
  if [ -n "$port" ]; then break; fi
  if ! kill -0 "$forward_pid" 2>/dev/null; then cat "$workdir/forward-upgraded.log" >&2; exit 1; fi
  sleep 1
done
if [ -z "$port" ]; then printf 'post-upgrade port-forward did not become ready\n' >&2; exit 1; fi

python3 - "$port" "$workdir/auth-token" "$workdir/final-video-id" "$workdir/workflow-id.source-asset" <<'PY'
import json, sys, urllib.parse, urllib.request

base = f'http://127.0.0.1:{sys.argv[1]}'
with open(sys.argv[2], encoding='utf-8') as f:
    token = f.read().strip()
with open(sys.argv[3], encoding='utf-8') as f:
    video_id = f.read().strip()

headers = {'Authorization': f'Bearer {token}'}
me_req = urllib.request.Request(base + '/api/v1/auth/me', headers=headers)
with urllib.request.urlopen(me_req, timeout=5) as response:
    me = json.load(response)
    if me.get('username') != 'admin':
        raise RuntimeError(f'post-upgrade auth state lost: {me}')

dl_req = urllib.request.Request(
    base + '/api/v1/artifacts/' + urllib.parse.quote(video_id, safe='') + '/download',
    headers=headers,
)
with urllib.request.urlopen(dl_req, timeout=5) as response:
    data = response.read()
    if len(data) < 24 or data[4:8] != b'ftyp':
        raise RuntimeError('post-upgrade PVC artifact corrupted or missing')
with open(sys.argv[4], encoding='utf-8') as source:
    source_asset = json.load(source)
source_request = urllib.request.Request(base + source_asset['path'] + '/download', headers=headers)
with urllib.request.urlopen(source_request, timeout=5) as response:
    import hashlib
    if hashlib.sha256(response.read()).hexdigest() != source_asset['sha256']:
        raise RuntimeError('project source asset changed after upgrade')
print('Helm upgrade preserved project source media and SQLite asset metadata')
print('Helm upgrade preserved SQLite auth state and PVC video artifacts')
PY

kill "$forward_pid" 2>/dev/null || :
wait "$forward_pid" 2>/dev/null || :
forward_pid=""

# Validate Helm uninstall removes release workloads/PVC while preserving CRDs and reusable definitions.
kubectl --kubeconfig "$kubeconfig" -n kubereel-test delete videoruns --all --timeout=60s >/dev/null
kubectl --kubeconfig "$kubeconfig" -n kubereel-test delete jobs -l app.kubernetes.io/name=kubereel --timeout=60s >/dev/null
helm uninstall kubereel --kubeconfig "$kubeconfig" --namespace kubereel-test --wait --timeout=120s
for kind_name in deployment/kubereel-kubereel service/kubereel-kubereel serviceaccount/kubereel-kubereel role/kubereel-kubereel rolebinding/kubereel-kubereel pvc/kubereel-kubereel networkpolicy/kubereel-kubereel networkpolicy/kubereel-kubereel-jobs; do
  if [ -n "$(kubectl --kubeconfig "$kubeconfig" -n kubereel-test get "$kind_name" --ignore-not-found -o name)" ]; then
    printf 'Helm uninstall left managed resource behind: %s\n' "$kind_name" >&2
    exit 1
  fi
done
kubectl --kubeconfig "$kubeconfig" get crd videoworkflows.kubereel.io videoruns.kubereel.io >/dev/null
kubectl --kubeconfig "$kubeconfig" -n kubereel-test get videoworkflow sample >/dev/null
kubectl --kubeconfig "$kubeconfig" -n kubereel-test delete videoworkflows --all --timeout=60s >/dev/null
kubectl --kubeconfig "$kubeconfig" delete -f ./charts/kubereel/crds/ --timeout=60s >/dev/null
printf 'Helm install, CRD migration, upgrade, backup, and uninstall verified\n'
exit 0
