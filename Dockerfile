# Build the env→config entrypoint, then run on top of the official registry.
FROM golang:1.22-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Only application sources (see .dockerignore for secrets / junk exclusion)
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/danielgtmn-dockerregistry \
    ./cmd/danielgtmn-dockerregistry

FROM registry:2.8.3

LABEL org.opencontainers.image.title="danielgtmn-dockerregistry" \
      org.opencontainers.image.description="distribution/registry with env-based basic auth and S3 storage" \
      org.opencontainers.image.source="https://github.com/danielgtmn/dockerregistry"

COPY --from=builder /out/danielgtmn-dockerregistry /usr/local/bin/danielgtmn-dockerregistry

# Config + htpasswd are generated at runtime (tmpfs-friendly paths).
RUN mkdir -p /auth /etc/docker/registry

ENV HTTP_ADDR=:5000 \
    REGISTRY_CONFIG_PATH=/etc/docker/registry/config.yml \
    REGISTRY_HTPASSWD_PATH=/auth/htpasswd \
    REGISTRY_BIN=/bin/registry

EXPOSE 5000

ENTRYPOINT ["danielgtmn-dockerregistry"]
