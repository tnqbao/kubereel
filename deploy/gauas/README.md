# gauas cluster deployment

Target kubeconfig context: `default`, with nodes `master`, `whale`, and `peguin`.
Helm release and namespace: `kubereel`. Public hostname: `kubereel.gauas.com`.

The deployment uses the existing Traefik ingress controller and `local-path`
storage. Its separately managed 10 GiB PVC survives Helm uninstall. Local-path
storage binds the control plane to the selected node; it does not provide storage
replication or failover. Back up SQLite and artifacts consistently before upgrades.

Build and publish the application from revision `6c8b483`:

```sh
docker build --build-arg KUBEREEL_VERSION=dev-6c8b483 \
  --build-arg KUBEREEL_REVISION=6c8b48326ccfab2b07fac534dc97a6504aea6a41 \
  -t iamqbao/kubereel:sha-6c8b483 .
docker push iamqbao/kubereel:sha-6c8b483
```

Published image digest:
`sha256:19d4c93411ecfc2e3ad4e2c088cbf52f68bf32d2dbb7497ed3b755499f708888`.

Initial prerequisites are namespace `kubereel`, `pvc.yaml`, and an externally
managed Secret named `kubereel-setup` with a cryptographically random `setupToken`
key. Never commit this token. Initial provisioning creates these resources before
installing the release. Retrieve the token privately to create your administrator
account at `/setup`:

```sh
kubectl --context default -n kubereel get secret kubereel-setup \
  -o jsonpath='{.data.setupToken}' | base64 -d
```

Install or upgrade from the repository root:

```sh
helm upgrade --install kubereel ./charts/kubereel \
  --kube-context default --namespace kubereel \
  -f deploy/gauas/values.yaml --wait --timeout 5m
kubectl --context default -n kubereel get pods,pvc,ingress
```

Cloudflare provides public HTTPS. Its origin must route the hostname to this
cluster's Traefik HTTP entry point, preserving the original Host header. The
chart does not manage Cloudflare DNS or tunnel configuration.

Installation verification on 2026-12-01: Helm revision 1 deployed; one application
Pod ready on `whale`, running the published digest; PVC bound at 10 GiB. Direct
Traefik requests to `http://100.115.15.108` with `Host: kubereel.gauas.com`
returned 200 for `/` and `/readyz`. `/api/v1/auth/status` confirmed that setup
requires a token, and unauthenticated `/api/v1/projects` returned 401. Public
`https://kubereel.gauas.com` returned Cloudflare HTTP 502; the public origin route
still requires verification before the domain can be considered available.

This deploys the current R20a workspace in Kubernetes mode. Project, source asset,
and scene management are available. Scene rendering in Kubernetes remains
unavailable until R12/R13 implement admission and worker artifact transport; this
deployment is not evidence of completed distributed rendering or R23 acceptance.
