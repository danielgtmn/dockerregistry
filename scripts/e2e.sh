#!/usr/bin/env bash
# End-to-end test with the real Docker client against the built container:
# docker login, push, pull after deleting the local copy, tag listing,
# a retention run that deletes old tags, garbage collection, and checks
# that the deleted tags are gone and the kept ones still pull.
#
#   scripts/e2e.sh [local|s3|sftp]     (default local)
#
# s3 starts MinIO in a container, sftp an OpenSSH SFTP server. Needs Docker
# and curl; builds the image dockerregistry:e2e first unless E2E_NO_BUILD=1.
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
  docker logout "$reg" >/dev/null 2>&1 || true
  for t in v1 v2 v3 v4 latest; do docker rmi -f "$reg/$repo:$t" "e2e-src:$t" >/dev/null 2>&1 || true; done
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
  storage_env=(-e DOCKERREGISTRY_STORAGE=s3 -e DOCKERREGISTRY_S3_ENDPOINT=http://$name-minio:9000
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
  storage_env=(-e DOCKERREGISTRY_STORAGE=sftp -e DOCKERREGISTRY_SFTP_ADDR=$name-sftp:22 -e DOCKERREGISTRY_SFTP_USER=e2e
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
  layer=$(curl -fsS -u "admin:$token" -H 'Accept: application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json' \
    "http://$reg/v2/large/app/manifests/1" | tr ',' '\n' | grep -o 'sha256:[a-f0-9]*' | tail -1)
  got=$(curl -fsS -u "admin:$token" "http://$reg/v2/large/app/blobs/$layer" | shasum -a 256 | cut -d' ' -f1)
  [ "sha256:$got" = "$layer" ] || fail "the large layer reads back as sha256:$got, not $layer"
  n=$(curl -fsS -u "admin:$token" -H 'Range: bytes=100000000-100999999' "http://$reg/v2/large/app/blobs/$layer" | wc -c | tr -d ' ')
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
v2layer=$(curl -fsS -u "admin:$token" -H 'Accept: application/vnd.oci.image.manifest.v1+json,application/vnd.docker.distribution.manifest.v2+json,application/vnd.oci.image.index.v1+json' \
  "http://$reg/v2/$repo/manifests/v2" | tr ',' '\n' | grep -o 'sha256:[a-f0-9]*' | tail -1)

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
code=$(curl -s -o /dev/null -w '%{http_code}' -u "admin:$token" -I "http://$reg/v2/$repo/blobs/$v2layer")
[ "$code" = 404 ] || fail "the layer only v2 used is still there ($code)"
after=$(parts | tr -d ' ')
echo "stored parts: $after"
[ "$after" -eq $((before - 2)) ] || fail "want 2 parts fewer (v2's config and layer), have $before -> $after"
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
if docker push -q "$reg/$repo:v4" >/dev/null 2>&1; then fail "a pull-only token pushed"; fi

printf '\nPASS (%s)\n' "$storage"
