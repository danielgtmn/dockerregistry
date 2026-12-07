# syntax=docker/dockerfile:1
#
# The registry as one container.
#
#   docker build -t dockerregistry .
#   docker run -v registry-data:/data -p 5000:5000 \
#     -e DOCKERREGISTRY_ADMIN_USER=admin -e DOCKERREGISTRY_ADMIN_PASSWORD=change-me-please dockerregistry
#
# The build stage runs on the build machine and cross-compiles, so a
# multi-arch build only emulates the few commands of the last stage.

# Raise GO_IMAGE together with the go line in go.mod.
ARG GO_IMAGE=golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab
ARG RUNTIME_IMAGE=alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/dockerregistry ./cmd/dockerregistry

FROM ${RUNTIME_IMAGE}
ARG VERSION=dev
ARG REVISION=
LABEL org.opencontainers.image.title="dockerregistry" \
      org.opencontainers.image.description="Private registry for container images: sign-in with access tokens, storage on disk, S3 or SFTP, old tags deleted on a schedule" \
      org.opencontainers.image.source="https://github.com/danielgtmn/dockerregistry" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"

# ca-certificates: HTTPS to S3; the time zones are built into the binary.
COPY --from=build /out/dockerregistry /usr/local/bin/dockerregistry
RUN set -e; \
    apk add --no-cache ca-certificates; \
    addgroup -S -g 10001 registry; \
    adduser -S -D -H -u 10001 -G registry -h /data -s /sbin/nologin registry; \
    mkdir -p /data; chown registry:registry /data; chmod 0700 /data

ENV DOCKERREGISTRY_DATA=/data
VOLUME /data
# Plain HTTP, for a reverse proxy with HTTPS in front.
EXPOSE 5000
USER 10001:10001
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --start-interval=2s --retries=3 \
    CMD wget -q -O /dev/null "http://127.0.0.1:$(l=${DOCKERREGISTRY_LISTEN:-:5000}; echo ${l##*:})/healthz" || exit 1
ENTRYPOINT ["/usr/local/bin/dockerregistry"]
CMD ["serve"]
