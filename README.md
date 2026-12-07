# dockerregistry

A private registry for container images, in one Go program, on your own
server.

> **Early stage.** It stores and serves images for docker, podman and every
> other client of the OCI distribution protocol, signs people in with
> passwords or access tokens, and deletes old tags on a schedule. A web
> interface comes later ([roadmap](.okf/roadmap.md)).

## Why

- **Your images, your storage.** Keep them in a directory on the server, in
  S3 or S3-compatible object storage (AWS, Hetzner, Backblaze, MinIO, …) or
  on an SFTP server such as a storage box.
- **Real accounts.** Each person or machine gets its own name and role
  (pull, push or admin), and access tokens for CI that you can take back
  one at a time, instead of one shared password.
- **Old tags go away by themselves.** Per repository, keep the newest *N*
  tags and every tag matching a pattern such as `latest` or `release-*`;
  the space they used is freed in the same run.
- **Speaks the standard.** It passes the OCI distribution-spec conformance
  suite, so `docker login`, `push`, `pull`, multi-platform images,
  signatures and other attached artifacts work as usual.

## Quick start (Docker)

```sh
docker run -d --name registry -p 5000:5000 -v registry-data:/data \
  -e DOCKERREGISTRY_ADMIN_USER=admin \
  -e DOCKERREGISTRY_ADMIN_PASSWORD='choose-a-long-password' \
  ghcr.io/ownlabs-dev/dockerregistry:latest

docker login localhost:5000 -u admin
docker tag alpine:3 localhost:5000/tools/alpine:3
docker push localhost:5000/tools/alpine:3
```

Put a reverse proxy with HTTPS in front for anything but `localhost`
(Docker refuses plain HTTP elsewhere). The administrator is only created
while there is no user yet; afterwards you can drop the two variables.

## People and access tokens

```sh
docker exec registry dockerregistry admin user add -role push ci-bot
docker exec registry dockerregistry admin token create ci-bot "build server"
# prints dkr_… once: use it as the password, e.g. in CI:
echo "$TOKEN" | docker login registry.example.com -u ci-bot --password-stdin
```

Roles: **pull** reads, **push** also writes, **admin** also deletes. A token
can have less access than its user, never more. More:
[Users and tokens](https://github.com/ownlabs-dev/dockerregistry/wiki/Users-and-Tokens).

## Deleting old tags

```sh
# keep the 10 newest tags of every repository below team/, and always latest and release-*
docker exec registry dockerregistry admin retention add -keep 10 -keep-tags 'latest,release-*' 'team/**'
docker exec registry dockerregistry admin retention run -dry-run   # see what would go
```

Rules run every night at 3:00 (`DOCKERREGISTRY_RETENTION_SCHEDULE`), followed
by a cleanup that frees the space of what no tag needs any more. More:
[Retention](https://github.com/ownlabs-dev/dockerregistry/wiki/Retention).

## Storage

```sh
# S3 or S3-compatible
-e DOCKERREGISTRY_STORAGE=s3 -e DOCKERREGISTRY_S3_ENDPOINT=https://fsn1.your-objectstorage.com \
-e DOCKERREGISTRY_S3_REGION=fsn1 -e DOCKERREGISTRY_S3_BUCKET=images \
-e DOCKERREGISTRY_S3_ACCESS_KEY=… -e DOCKERREGISTRY_S3_SECRET_KEY=…

# SFTP (the host key is what ssh-keyscan prints for the server)
-e DOCKERREGISTRY_STORAGE=sftp -e DOCKERREGISTRY_SFTP_ADDR=u12345.your-storagebox.de:23 \
-e DOCKERREGISTRY_SFTP_USER=u12345 -e DOCKERREGISTRY_SFTP_PASSWORD=… \
-e DOCKERREGISTRY_SFTP_HOST_KEY='ssh-ed25519 AAAA…' -e DOCKERREGISTRY_SFTP_ROOT=images
```

Users, tags and rules stay in a database in the data volume, or in Postgres
with `DOCKERREGISTRY_DATABASE=postgres://…`. More:
[Storage](https://github.com/ownlabs-dev/dockerregistry/wiki/Storage), all
settings: [Reference](https://github.com/ownlabs-dev/dockerregistry/wiki/Reference).

## Documentation

- [Wiki](https://github.com/ownlabs-dev/dockerregistry/wiki): using and running the registry
- [CONTRIBUTING.md](CONTRIBUTING.md): building, testing, running it locally
- [AGENTS.md](AGENTS.md): the rules for people and AI coding agents
- [.okf/](.okf/index.md): architecture, decisions and the roadmap
- [SECURITY.md](SECURITY.md): reporting a vulnerability

## License

[AGPL-3.0](LICENSE).
