# dockerregistry

Private Docker/OCI registry based on **[distribution/registry](https://github.com/distribution/distribution)** (Registry 2).

Repo: [github.com/danielgtmn/dockerregistry](https://github.com/danielgtmn/dockerregistry)

A small Go entrypoint (`danielgtmn-dockerregistry`) turns environment variables into:

- **HTTP Basic Auth** (htpasswd)
- **S3 storage** (AWS or S3-compatible: MinIO, R2, …)

Image layers and manifests live in the bucket — **not on the server disk**.

```text
docker push/pull
      │
      ▼
┌─────────────────────────────────────┐
│  Container: danielgtmn-dockerregistry │
│  entrypoint → /bin/registry serve   │
└──────────────────┬──────────────────┘
                   │
                   ▼
              S3 bucket
```

## Image (GHCR)

On every version tag (`v*`) GitHub Actions builds multi-arch images and pushes them to:

`ghcr.io/danielgtmn/dockerregistry`

```bash
# after a release, e.g. v1.0.0
docker pull ghcr.io/danielgtmn/dockerregistry:1.0.0
docker pull ghcr.io/danielgtmn/dockerregistry:latest
```

Publish a version:

```bash
git tag v1.0.0
git push origin v1.0.0
# or: GitHub → Releases → Create release (tag v1.0.0)
```

If the package is private, either make it public (GitHub → Packages → **dockerregistry** → Package settings → Change visibility → Public) or log in:

```bash
echo $GITHUB_TOKEN | docker login ghcr.io -u USERNAME --password-stdin
```

### What must not go into the repo / image

| OK in git | Never commit / never bake into the image |
|-----------|------------------------------------------|
| `.env.example` (placeholders) | Real `.env` with passwords / AWS keys |
| Source, Dockerfile, workflow | `*.pem`, private keys, kubeconfigs |
| Fake test credentials | Production `S3_*` / `REGISTRY_PASSWORD` |

Runtime secrets belong only as **env vars / platform secrets** when you run the container. The image itself ships no credentials — the entrypoint only reads them at start.

`.dockerignore` keeps `.env`, `.git`, `.serena`, keys, etc. out of the Docker build context.

## Quick start (real S3)

```bash
# from GHCR
docker run --rm -p 5000:5000 \
  -e REGISTRY_USER=admin \
  -e REGISTRY_PASSWORD=secret \
  -e S3_BUCKET=my-registry \
  -e S3_REGION=eu-central-1 \
  -e S3_ACCESS_KEY=... \
  -e S3_SECRET_KEY=... \
  ghcr.io/danielgtmn/dockerregistry:latest

# or build locally
docker build -t danielgtmn-dockerregistry .
```

```bash
docker login localhost:5000   # admin / secret
docker tag alpine:latest localhost:5000/alpine:latest
docker push localhost:5000/alpine:latest
docker pull localhost:5000/alpine:latest
```

For HTTPS, put Caddy/Traefik/Cloudflare in front; the registry can stay HTTP internally.

## Local stack (optional Compose + MinIO)

Compose is **optional** — only for local testing with MinIO:

```bash
cp .env.example .env
docker compose up --build
# Registry: http://localhost:5000
# MinIO console: http://localhost:9001
```

## Environment

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `REGISTRY_USER` | yes* | | Basic-auth user |
| `REGISTRY_PASSWORD` | yes* | | Basic-auth password |
| `REGISTRY_USERS` | yes* | | Multi-user: `a:pass,b:pass` |
| `S3_BUCKET` | yes | | Bucket name |
| `S3_REGION` | | `us-east-1` | Also `AWS_REGION` |
| `S3_ACCESS_KEY` | | | Also `AWS_ACCESS_KEY_ID` |
| `S3_SECRET_KEY` | | | Also `AWS_SECRET_ACCESS_KEY` |
| `S3_ENDPOINT` | | | Custom endpoint (MinIO/R2) |
| `S3_SECURE` | | `true` | TLS to S3 |
| `S3_FORCE_PATH_STYLE` | | `true` if endpoint set | Path-style URLs |
| `S3_ROOT_DIRECTORY` | | `/danielgtmn-dockerregistry` | Key prefix in bucket |
| `HTTP_ADDR` | | `:5000` | Listen address |
| `REGISTRY_REALM` | | `danielgtmn-dockerregistry` | Auth realm |
| `LOG_LEVEL` | | `info` | Registry log level |
| `DELETE_ENABLED` | | `true` | Allow manifest delete |

\* Either `REGISTRY_USER`+`REGISTRY_PASSWORD` or `REGISTRY_USERS`.

## What this is / isn’t

| Is | Isn’t |
|----|--------|
| Official distribution + thin env wrapper | A from-scratch registry protocol |
| One (or more) fixed basic-auth users | OAuth/RBAC |
| Stateless app server (data in S3) | Local filesystem image storage |
| Runnable via `docker run` | Dependent on Compose |

## Develop

```bash
go test ./...
go build -o danielgtmn-dockerregistry ./cmd/danielgtmn-dockerregistry
```

Without the official `/bin/registry` binary, the process will fail after writing config (expected outside the container).

## License

Entrypoint code in this repo: use as you like.  
`distribution/registry` remains under its upstream license.
