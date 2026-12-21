#!/usr/bin/env bash
# Render the Kubernetes manifests with environment substitution.
# Uses python3 only (no gettext/envsubst dependency).
# Usage: ./deploy/render-manifests.sh [output-dir]
set -euo pipefail

: "${NAMESPACE:?set NAMESPACE}"
: "${DOMAIN:?set DOMAIN}"
: "${FRONTEND_IMAGE:?set FRONTEND_IMAGE}"
: "${GATEWAY_IMAGE:?set GATEWAY_IMAGE}"
: "${AI_IMAGE:?set AI_IMAGE}"

# Ingress defaults target k3s (Traefik + cert-manager). Override for other clusters.
INGRESS_CLASS="${INGRESS_CLASS:-traefik}"
CLUSTER_ISSUER="${CLUSTER_ISSUER:-letsencrypt-prod}"

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
out="${1:-$repo_root/.rendered}"
out="$(mkdir -p "$out" && cd "$out" && pwd)"

export NAMESPACE DOMAIN FRONTEND_IMAGE GATEWAY_IMAGE AI_IMAGE INGRESS_CLASS CLUSTER_ISSUER

python3 - "$repo_root" "$out" <<'PY'
import os
import pathlib
import re
import sys

repo_root = pathlib.Path(sys.argv[1])
out = pathlib.Path(sys.argv[2])

dirs = [
    "namespace",
    "configmap",
    "serviceaccount",
    "networkpolicy",
    "datastore",
    "service",
    "job",
    "deployment",
    "horizontalpodautoscaler",
    "poddisruptionbudget",
    "ingress",
]
names = [
    "NAMESPACE",
    "DOMAIN",
    "FRONTEND_IMAGE",
    "GATEWAY_IMAGE",
    "AI_IMAGE",
    "INGRESS_CLASS",
    "CLUSTER_ISSUER",
]
pattern = re.compile(r"\$\{(" + "|".join(names) + r")\}")

rendered = []
for dirname in dirs:
    src = repo_root / "deploy" / "k8s" / dirname
    if not src.is_dir():
        continue
    dest = out / dirname
    dest.mkdir(parents=True, exist_ok=True)
    for file in sorted(src.glob("*.yaml")):
        text = file.read_text()
        text = pattern.sub(lambda m: os.environ[m.group(1)], text)
        target = dest / file.name
        target.write_text(text)
        rendered.append(target)

print(f"Rendered {len(rendered)} manifests into {out}:")
for f in rendered:
    print(f)
PY
