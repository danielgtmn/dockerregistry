#!/usr/bin/env bash
# End-to-end test with the real Docker client against the built container:
# docker login, push, pull after deleting the local copy, tag listing,
# a retention run that deletes old tags, garbage collection, and checks
# that the deleted tags are gone and the kept ones still pull.
#
#   scripts/e2e.sh [local|s3|sftp]     (default local)
#
# s3 starts MinIO in a container, sftp an OpenSSH SFTP server. Needs Docker,
# curl and jq; builds the image dockerregistry:e2e first unless E2E_NO_BUILD=1.
# Everything it starts is removed at the end (E2E_KEEP=1 keeps it).
# E2E_LARGE_MB=500 also pushes and pulls an image with a layer that large.
set -euo pipefail

storage=${1:-local}
port=${E2E_PORT:-5101}
reg=localhost:$port
net=dr-e2e-$storage
name=dr-e2e-$storage
image=dockerregistry:e2e
pw=e2e-admin-password
repo=e2e/app

step() { printf '\n== %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

cleanup() {
  [ "${E2E_KEEP:-}" = 1 ] && return
  docker rm -f "$name" "$name-minio" "$name-sftp" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -f /tmp/dr-e2e-v2 /tmp/dr-e2e-kept
  docker logout "$reg" >/dev/null 2>&1 || true
  for t in v1 v2 v3 v4 v5 latest; do docker rmi -f "$reg/$repo:$t" "e2e-src:$t" >/dev/null 2>&1 || true; done
  docker rmi -f "$reg/library/alpine:3" "$reg/large/app:1" >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

if [ "${E2E_NO_BUILD:-}" != 1 ]; then
  step "build the image"
  docker build -q -t "$image" --build-arg VERSION=e2e "$(dirname "$0")/.." >/dev/null
fi
docker network create "$net" >/dev/null

storage_env=()
case $storage in
local) ;;
s3)
  # MinIO no longer publishes images: build one from source (once), at the
  # commit depot's test services use.
  if ! docker image inspect dr-e2e-minio:local >/dev/null 2>&1; then
    step "build a MinIO image (once)"
    printf '%s\n' 'FROM golang:1.26-alpine AS build' \
      'RUN CGO_ENABLED=0 GOFLAGS=-mod=mod go install github.com/minio/minio@v0.0.0-20260212201848-7aac2a2c5b7c' \
      'FROM alpine:3.24' 'COPY --from=build /go/bin/minio /usr/local/bin/minio' 'ENTRYPOINT ["minio"]' |
      docker build -q -t dr-e2e-minio:local - >/dev/null
  fi
  step "start MinIO"
  docker run -d --name "$name-minio" --network "$net" -p 127.0.0.1:19101:9000 \
    -e MINIO_ROOT_USER=e2e-access -e MINIO_ROOT_PASSWORD=e2e-secret-key dr-e2e-minio:local server /data >/dev/null
  for _ in $(seq 1 60); do
    curl -fsS http://127.0.0.1:19101/minio/health/ready >/dev/null 2>&1 && break
    sleep 1
  done
  curl -fsS --aws-sigv4 "aws:amz:us-east-1:s3" --user e2e-access:e2e-secret-key -X PUT http://127.0.0.1:19101/images
  storage_env=(-e DOCKERREGISTRY_STORAGE=s3 -e "DOCKERREGISTRY_S3_ENDPOINT=http://$name-minio:9000"
    -e DOCKERREGISTRY_S3_BUCKET=images -e DOCKERREGISTRY_S3_PREFIX=registry -e DOCKERREGISTRY_S3_PATH_STYLE=true
    -e DOCKERREGISTRY_S3_ACCESS_KEY=e2e-access -e DOCKERREGISTRY_S3_SECRET_KEY=e2e-secret-key)
  ;;
sftp)
  step "start the SFTP server"
  docker run -d --name "$name-sftp" --network "$net" atmoz/sftp:alpine e2e:e2e-sftp-password:1001:1001:images >/dev/null
  hostkey=
  for _ in $(seq 1 60); do
    hostkey=$(docker exec "$name-sftp" cat /etc/ssh/ssh_host_ed25519_key.pub 2>/dev/null) && [ -n "$hostkey" ] && break
    sleep 1
  done
  [ -n "$hostkey" ] || fail "no host key from the SFTP server"
  sleep 2
  storage_env=(-e DOCKERREGISTRY_STORAGE=sftp -e "DOCKERREGISTRY_SFTP_ADDR=$name-sftp:22" -e DOCKERREGISTRY_SFTP_USER=e2e
    -e DOCKERREGISTRY_SFTP_PASSWORD=e2e-sftp-password -e "DOCKERREGISTRY_SFTP_HOST_KEY=$hostkey" -e DOCKERREGISTRY_SFTP_ROOT=images)
  ;;
*) fail "storage $storage: give local, s3 or sftp" ;;
esac

step "start the registry ($storage)"
docker run -d --name "$name" --network "$net" -p "127.0.0.1:$port:5000" \
  -e DOCKERREGISTRY_ADMIN_USER=admin -e DOCKERREGISTRY_ADMIN_PASSWORD=$pw ${storage_env[@]+"${storage_env[@]}"} "$image" >/dev/null
for _ in $(seq 1 60); do
  curl -fsS "http://$reg/healthz" >/dev/null 2>&1 && break
  sleep 1
done
curl -fsS "http://$reg/healthz" >/dev/null || { docker logs "$name"; fail "the registry did not start"; }
adm() { docker exec "$name" dockerregistry admin "$@"; }

sha256() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1; }

# What a tag stores depends on Docker's image store: the classic one pushes
# an image manifest, the containerd one an index with the image for one
# platform and an attestation manifest next to it. These helpers follow
# either, as a client does.
accept='application/vnd.oci.image.index.v1+json,application/vnd.docker.distribution.manifest.list.v2+json,application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json'
manifest() { curl -fsS -u "admin:$token" -H "Accept: $accept" "http://$reg/v2/$1/manifests/$2"; }

# image_manifest REPO REF: the image manifest for the (one) real platform.
image_manifest() {
  local m d
  m=$(manifest "$1" "$2")
  if [ "$(jq -r '.manifests != null' <<<"$m")" = true ]; then
    d=$(jq -r '[.manifests[] | select(.platform.os != "unknown")][0].digest' <<<"$m")
    m=$(manifest "$1" "$d")
  fi
  printf '%s\n' "$m"
}

# blobs REPO REF: "digest size" of every blob the tag needs, through an
# index and its attestation manifests too.
blobs() {
  local m d
  m=$(manifest "$1" "$2")
  if [ "$(jq -r '.manifests != null' <<<"$m")" = true ]; then
    for d in $(jq -r '.manifests[].digest' <<<"$m"); do blobs "$1" "$d"; done
  else
    jq -r '(.config, .layers[]) | "\(.digest) \(.size)"' <<<"$m"
  fi
}

# parts counts the stored pieces of image content where the storage keeps
# them, to see that content really lands there and is removed again.
parts() {
  case $storage in
  local) docker exec "$name" find /data/blobs/parts -type f | wc -l ;;
  s3) curl -fsS --aws-sigv4 "aws:amz:us-east-1:s3" --user e2e-access:e2e-secret-key \
        "http://127.0.0.1:19101/images?list-type=2&prefix=registry/parts/" | grep -o '<Key>' | wc -l ;;
  sftp) docker exec "$name-sftp" find /home/e2e/images/parts -type f | wc -l ;;
  esac
}

step "docker login with the password, then with an access token"
echo "$pw" | docker login "$reg" -u admin --password-stdin
token=$(adm token create -access admin admin e2e | grep '^dkr_')
docker logout "$reg" >/dev/null
echo "$token" | docker login "$reg" -u admin --password-stdin
if echo wrong-password | docker login "$reg" -u admin --password-stdin >/dev/null 2>&1; then fail "a wrong password was accepted"; fi
echo "$token" | docker login "$reg" -u admin --password-stdin >/dev/null

step "push a real image (alpine) and four builds of a test image"
docker pull -q alpine:3 >/dev/null
docker tag alpine:3 "$reg/library/alpine:3"
docker push -q "$reg/library/alpine:3"
for t in v1 v2 v3 v4; do
  printf 'FROM alpine:3\nRUN echo %s > /version && head -c 300000 /dev/urandom > /noise\n' "$t" |
    docker build -q -t "e2e-src:$t" - >/dev/null
  docker tag "e2e-src:$t" "$reg/$repo:$t"
  docker push -q "$reg/$repo:$t"
  sleep 1.1 # distinct build times
done
docker tag "e2e-src:v1" "$reg/$repo:latest" # latest is the oldest build
docker push -q "$reg/$repo:latest"

large=${E2E_LARGE_MB:-0}
if [ "$large" -gt 0 ]; then
  step "push and pull an image with a layer of $large MB"
  printf 'FROM alpine:3\nRUN dd if=/dev/urandom of=/big bs=1048576 count=%s 2>/dev/null && sha256sum /big > /big.sum\n' "$large" |
    docker build -q -t "$reg/large/app:1" - >/dev/null
  sum=$(docker run --rm "$reg/large/app:1" cat /big.sum)
  time docker push -q "$reg/large/app:1"
  # Docker keeps the layer in its build cache, so download it directly too
  # and compare its digest.
  read -r layer size < <(image_manifest large/app 1 | jq -r '.layers[-1] | "\(.digest) \(.size)"')
  got=$(curl -fsS -u "admin:$token" "http://$reg/v2/large/app/blobs/$layer" | sha256)
  [ "sha256:$got" = "$layer" ] || fail "the large layer reads back as sha256:$got, not $layer"
  mid=$((size / 2))
  n=$(curl -fsS -u "admin:$token" -H "Range: bytes=$mid-$((mid + 999999))" "http://$reg/v2/large/app/blobs/$layer" | wc -c | tr -d ' ')
  [ "$n" = 1000000 ] || fail "a range of the large layer has $n bytes"
  docker rmi -f "$reg/large/app:1" >/dev/null
  docker builder prune -af >/dev/null 2>&1 || true
  time docker pull -q "$reg/large/app:1"
  [ "$(docker run --rm "$reg/large/app:1" sha256sum /big)" = "$sum" ] || fail "the large layer changed"
  docker rmi -f "$reg/large/app:1" >/dev/null
  adm retention add -keep-all 'large/**' >/dev/null
fi

step "pull after deleting the local copies"
docker rmi -f "$reg/$repo:v2" "$reg/library/alpine:3" e2e-src:v2 >/dev/null
docker pull -q "$reg/$repo:v2"
[ "$(docker run --rm "$reg/$repo:v2" cat /version)" = v2 ] || fail "v2 does not have its content"
docker pull -q "$reg/library/alpine:3"

step "list the tags"
bearer=$(curl -fsS -u "admin:$token" "http://$reg/token?service=$reg&scope=repository:$repo:pull" | sed -E 's/.*"token":"([^"]+)".*/\1/')
tags=$(curl -fsS -H "Authorization: Bearer $bearer" "http://$reg/v2/$repo/tags/list")
echo "$tags"
[ "$tags" = '{"name":"e2e/app","tags":["latest","v1","v2","v3","v4"]}' ] || fail "unexpected tags"
curl -fsS -u "admin:$token" "http://$reg/v2/_catalog"
# The blobs only v2 needs (its layer, its configuration and, with the
# containerd image store, its attestation) must go; those of the kept tags
# must stay. v1 is the same image as latest.
blobs "$repo" v2 | sort -u >/tmp/dr-e2e-v2
for t in latest v3 v4; do blobs "$repo" "$t"; done | sort -u >/tmp/dr-e2e-kept
gone=$(comm -23 /tmp/dr-e2e-v2 /tmp/dr-e2e-kept)
gone_parts=$(awk '$2 > 0' <<<"$gone" | wc -l | tr -d ' ') # an empty blob has no stored part
[ -n "$gone" ] || fail "v2 has no blobs of its own"

before=$(parts | tr -d ' ')
echo "stored parts: $before"
[ "$before" -gt 0 ] || fail "nothing stored in $storage"

step "retention: keep the 2 newest tags of e2e/**, always keep latest"
adm retention add -keep 2 -keep-tags latest 'e2e/**'
adm retention list
sleep 2 # older than the grace period below
adm retention run -dry-run -gc-grace 1s
adm retention run -gc-grace 1s

step "check: v1 and v2 are gone, latest, v3 and v4 still pull"
tags=$(curl -fsS -u "admin:$token" "http://$reg/v2/$repo/tags/list")
echo "$tags"
[ "$tags" = '{"name":"e2e/app","tags":["latest","v3","v4"]}' ] || fail "unexpected tags after retention"
while read -r d _; do
  code=$(curl -s -o /dev/null -w '%{http_code}' -u "admin:$token" -I "http://$reg/v2/$repo/blobs/$d")
  [ "$code" = 404 ] || fail "$d, which only v2 used, is still there ($code)"
done <<<"$gone"
while read -r d _; do
  code=$(curl -s -o /dev/null -w '%{http_code}' -u "admin:$token" -I "http://$reg/v2/$repo/blobs/$d")
  [ "$code" = 200 ] || fail "$d, which a kept tag uses, is gone ($code)"
done </tmp/dr-e2e-kept
after=$(parts | tr -d ' ')
echo "stored parts: $after (v2 alone used $gone_parts)"
[ "$after" -eq $((before - gone_parts)) ] || fail "want $gone_parts parts fewer, have $before -> $after"
for t in v1 v2 v3 v4 latest; do docker rmi -f "$reg/$repo:$t" "e2e-src:$t" >/dev/null 2>&1 || true; done
if docker pull -q "$reg/$repo:v2" >/dev/null 2>&1; then fail "v2 still pulls"; fi
if docker pull -q "$reg/$repo:v1" >/dev/null 2>&1; then fail "v1 still pulls"; fi
for t in v3 v4 latest; do docker pull -q "$reg/$repo:$t"; done
[ "$(docker run --rm "$reg/$repo:latest" cat /version)" = v1 ] || fail "latest lost its content"
[ "$(docker run --rm "$reg/$repo:v4" cat /version)" = v4 ] || fail "v4 lost its content"
docker rmi -f "$reg/library/alpine:3" >/dev/null && docker pull -q "$reg/library/alpine:3"

step "a pull-only token cannot push"
ro=$(adm token create -access pull admin read-only | grep '^dkr_')
echo "$ro" | docker login "$reg" -u admin --password-stdin >/dev/null
# Content the registry does not have yet, under a new tag: pushing v4 again
# proves nothing, as Docker with the containerd image store sees the tag is
# there already and writes nothing.
printf 'FROM alpine:3\nRUN echo read-only > /version\n' | docker build -q -t "$reg/$repo:v5" - >/dev/null
if docker push -q "$reg/$repo:v5" >/dev/null 2>&1; then fail "a pull-only token pushed"; fi
code=$(curl -s -o /dev/null -w '%{http_code}' -u "admin:$token" -I "http://$reg/v2/$repo/manifests/v5")
[ "$code" = 404 ] || fail "v5 exists after a push with a pull-only token ($code)"
docker rmi -f "$reg/$repo:v5" >/dev/null

printf '\nPASS (%s)\n' "$storage"
