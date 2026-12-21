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
./deploy/render-manifests.sh
```

Rendered files land in `.rendered/` (or the directory passed as the first
argument): `namespace/`, `configmap/`, `serviceaccount/`, `networkpolicy/`,
`service/`, `job/`, `deployment/`, `horizontalpodautoscaler/`,
`poddisruptionbudget/`, `ingress/`.

## Prerequisites per environment

1. A `erpagent-secrets` Secret must exist in the namespace before rolling out
   anything that references it (gateway, ai-engine, migrate job). Use
   `deploy/k8s/secret/erpagent-secrets.example.yaml` as a template — it is
   intentionally excluded from rendering and must never hold real values in
   git. Create it with `kubectl create secret generic` or External Secrets.
2. The `erpagent-tls` TLS Secret referenced by the Ingress (e.g. via
   cert-manager) must exist.
3. External Postgres and Redis endpoints reachable from the cluster
   (`DATABASE_URL`, `REDIS_URL` in the Secret). No database workload is
   deployed by these manifests.

## Rollout order

The pipeline applies resources in dependency order so schema changes land
before new pods start:

```bash
kubectl apply -f .rendered/namespace/ -f .rendered/configmap/ -f .rendered/serviceaccount/
kubectl delete job erpagent-migrate -n "$NAMESPACE" --ignore-not-found
kubectl apply -f .rendered/job/
kubectl wait --for=condition=complete --timeout=300s -n "$NAMESPACE" job/erpagent-migrate
kubectl apply -f .rendered/networkpolicy/ -f .rendered/service/ -f .rendered/deployment/ \
  -f .rendered/horizontalpodautoscaler/ -f .rendered/poddisruptionbudget/ -f .rendered/ingress/
kubectl rollout status deployment/erpagent-gateway -n "$NAMESPACE" --timeout=300s
kubectl rollout status deployment/erpagent-frontend -n "$NAMESPACE" --timeout=300s
kubectl rollout status deployment/erpagent-ai -n "$NAMESPACE" --timeout=300s
```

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
