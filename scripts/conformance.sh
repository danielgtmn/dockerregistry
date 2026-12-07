#!/usr/bin/env bash
# Runs the OCI distribution-spec conformance suite against the built
# container (local storage), pinned to a commit of
# github.com/opencontainers/distribution-spec. Results land in
# conformance-results/ (results.yaml, report.html, junit.xml).
#
#   scripts/conformance.sh          (builds dockerregistry:e2e first unless E2E_NO_BUILD=1)
set -euo pipefail

commit=97274622c11112caa21efb8c52acca3c6b8fa7f1
port=${CONFORMANCE_PORT:-5102}
name=dr-conformance
root=$(cd "$(dirname "$0")/.." && pwd)
work=${TMPDIR:-/tmp}/dr-conformance-$commit

if [ "${E2E_NO_BUILD:-}" != 1 ]; then
  docker build -q -t dockerregistry:e2e "$root" >/dev/null
fi
if [ ! -x "$work/conformance" ]; then
  rm -rf "$work.src"
  git clone -q https://github.com/opencontainers/distribution-spec "$work.src"
  git -C "$work.src" checkout -q "$commit"
  mkdir -p "$work"
  (cd "$work.src/conformance" && GOTOOLCHAIN=auto go build -o "$work/conformance" .)
fi

docker rm -f "$name" >/dev/null 2>&1 || true
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT
docker run -d --name "$name" -p "127.0.0.1:$port:5000" \
  -e DOCKERREGISTRY_ADMIN_USER=admin -e DOCKERREGISTRY_ADMIN_PASSWORD=conformance-password dockerregistry:e2e >/dev/null
for _ in $(seq 1 30); do curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1 && break; sleep 1; done

mkdir -p "$root/conformance-results"
cd "$root/conformance-results"
OCI_REGISTRY=localhost:$port OCI_TLS=disabled OCI_USERNAME=admin OCI_PASSWORD=conformance-password \
  OCI_RESULTS_DIR=. OCI_API_BLOBS_UPLOAD_CANCEL=true OCI_API_BLOBS_DIGEST_HEADER=true OCI_API_MANIFESTS_DIGEST_HEADER=true \
  "$work/conformance" | tee output.txt | sed -n '/^OCI Conformance Result/,$p'
