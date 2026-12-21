# Kubernetes deployment

The manifests under `deploy/k8s/` use `${PLACEHOLDER}` variables rendered by
`deploy/render-manifests.sh`, which needs only `python3` (no `envsubst` /
`gettext-base` required):

```bash
export NAMESPACE=erpagent
export DOMAIN=app.example.com
export FRONTEND_IMAGE=ghcr.io/org/erpagent-frontend:sha-abc1234
export GATEWAY_IMAGE=ghcr.io/org/erpagent-gateway:sha-abc1234
export AI_IMAGE=ghcr.io/org/erpagent-ai:sha-abc1234
# optional (defaults shown)
export INGRESS_CLASS=traefik
export CLUSTER_ISSUER=letsencrypt-prod
./deploy/render-manifests.sh
```

Rendered files land in `.rendered/` (or the directory passed as the first
argument): `namespace/`, `configmap/`, `serviceaccount/`, `datastore/`,
`networkpolicy/`, `service/`, `job/`, `deployment/`,
`horizontalpodautoscaler/`, `poddisruptionbudget/`, `ingress/`.

## Prerequisites per environment

1. A `erpagent-secrets` Secret must exist in the namespace before rolling out
   anything that references it (gateway, ai-engine, migrate job). Use
   `deploy/k8s/secret/erpagent-secrets.example.yaml` as a template — it is
   intentionally excluded from rendering and must never hold real values in
   git. Create it with `kubectl create secret generic` or External Secrets.
2. The namespace must exist before the pipeline runs. The deployer identity is
   namespace-scoped (`admin` RoleBinding) and cannot create namespaces.
3. The Ingress controller class must be reachable. `traefik` (k3s default) and
   `nginx` are both supported via `INGRESS_CLASS`; cert-manager must have the
   `CLUSTER_ISSUER` (default `letsencrypt-prod`) ready for TLS.
4. The Ingress `DOMAIN` must resolve to the ingress load-balancer IP for
   HTTP-01 certificate issuance. `sslip.io` names such as
   `erpagent.203.0.113.10.sslip.io` work without extra DNS records.

The bundled `datastore/` manifests run Postgres (pgvector) and Redis inside the
cluster for small deployments. For managed databases, skip
`kubectl apply -f .rendered/datastore/` and point `DATABASE_URL` / `REDIS_URL`
at the external services instead.

## Rollout order

The pipeline applies resources in dependency order so schema changes land
before new pods start:

```bash
kubectl apply -f .rendered/configmap/ -f .rendered/serviceaccount/
kubectl apply -f .rendered/datastore/
kubectl rollout status statefulset/erpagent-postgres -n "$NAMESPACE" --timeout=180s
kubectl rollout status statefulset/erpagent-redis -n "$NAMESPACE" --timeout=180s
kubectl delete job erpagent-migrate -n "$NAMESPACE" --ignore-not-found
kubectl apply -f .rendered/job/
kubectl wait --for=condition=complete --timeout=300s -n "$NAMESPACE" job/erpagent-migrate
kubectl apply -f .rendered/networkpolicy/ -f .rendered/service/ -f .rendered/deployment/ \
  -f .rendered/horizontalpodautoscaler/ -f .rendered/poddisruptionbudget/ -f .rendered/ingress/
kubectl rollout status deployment/erpagent-gateway -n "$NAMESPACE" --timeout=300s
kubectl rollout status deployment/erpagent-frontend -n "$NAMESPACE" --timeout=300s
kubectl rollout status deployment/erpagent-ai -n "$NAMESPACE" --timeout=300s
```

The default-deny NetworkPolicy blocks all ingress to the namespace, so the
Traefik namespace label in `networkpolicy/allow-ingress-controller.yaml` must
match the real ingress controller namespace (`kube-system` on k3s,
`ingress-nginx` on nginx). The same policy file allows cert-manager's HTTP-01
solver pods to be reached.

## GitHub Actions deploy setup

`deploy.yml` runs the `staging` job on every push to `main` and the
`production` job on `v*` tags or a manual dispatch with `deploy_prod=true`.
Configure the environment in GitHub (`Settings → Environments`):

| Kind | Name | Example |
| --- | --- | --- |
| Secret | `STAGING_KUBE_CONFIG` | base64 of a kubeconfig for a namespace-scoped deployer |
| Variable | `STAGING_NAMESPACE` | `erpagent` |
| Variable | `STAGING_DOMAIN` | `erpagent.203.0.113.10.sslip.io` |
| Variable | `STAGING_URL` | `https://erpagent.203.0.113.10.sslip.io` |

Create the deployer on a k3s cluster:

```bash
kubectl create serviceaccount github-deployer -n erpagent
kubectl create rolebinding github-deployer-admin -n erpagent \
  --clusterrole=admin --serviceaccount=erpagent:github-deployer
kubectl create token github-deployer -n erpagent --duration=8760h
```

Use the printed token with the cluster CA and API server URL in a kubeconfig,
base64-encode it, and store it as `STAGING_KUBE_CONFIG`.

## Health endpoints

- `GET /api/v1/health` — shallow liveness (process up). Used by startup and
  liveness probes.
- `GET /api/v1/ready` — deep readiness (Postgres + Redis ping). Used by the
  gateway readiness probe and post-deploy smoke tests.

Rollback:

```bash
kubectl rollout undo deployment/erpagent-gateway -n "$NAMESPACE"
kubectl rollout undo deployment/erpagent-frontend -n "$NAMESPACE"
kubectl rollout undo deployment/erpagent-ai -n "$NAMESPACE"
```
