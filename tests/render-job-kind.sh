#!/bin/sh
set -eu
image=${1:-kubereel:local}
workdir=$(mktemp -d /tmp/kubereel-render-kind.XXXXXX)
cluster="kr-render-$(basename "$workdir" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9' | tail -c 7)"
cleanup() {
    kind delete cluster --name "$cluster"
    rm -rf "$workdir"
}
trap cleanup EXIT INT TERM
kind create cluster --name "$cluster" --kubeconfig "$workdir/kubeconfig" --image kindest/node:v1.32.2@sha256:f226345927d7e348497136874b6d207e0b32cc52154ad8323129352923a3142f --wait 120s
kind load docker-image "$image" --name "$cluster"
KUBECONFIG="$workdir/kubeconfig" KUBEREEL_RENDER_INTEGRATION=1 KUBEREEL_RENDER_IMAGE="$image" go test ./internal/kubernetes -run '^TestRenderingJobOnKubernetes$' -count=1 -v
