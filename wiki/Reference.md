# Reference

## Settings

Every setting is a flag of `dockerregistry serve` and an environment
variable; a flag on the command line wins. The admin commands take the
settings that say where the data is (`-data`, `-database`, `-storage` and
the `-s3-*` and `-sftp-*` ones), so inside the container they find the
same data.

| Flag | Variable | Default | What it does |
|------|----------|---------|--------------|
| `-admin-password` | `DOCKERREGISTRY_ADMIN_PASSWORD` |  | password of -admin-user (better set in the environment) |
| `-admin-user` | `DOCKERREGISTRY_ADMIN_USER` |  | creates this administrator at the start when there is no user yet (with -admin-password) |
| `-data` | `DOCKERREGISTRY_DATA` | `/data` | data directory: the secret key, the SQLite database and, with -storage local, the image content |
| `-database` | `DOCKERREGISTRY_DATABASE` |  | Postgres to keep users, tags and rules in, as postgres://user:password@host:5432/name?sslmode=require; empty keeps them in SQLite in the data directory |
| `-gc-grace` | `DOCKERREGISTRY_GC_GRACE` | `1h0m0s` | data younger than this is never removed, so pushes in progress are safe |
| `-listen` | `DOCKERREGISTRY_LISTEN` | `:5000` | address of the registry (plain HTTP, meant to sit behind a reverse proxy with HTTPS) |
| `-public-pull` | `DOCKERREGISTRY_PUBLIC_PULL` |  | let anyone pull images without signing in |
| `-retention-dry-run` | `DOCKERREGISTRY_RETENTION_DRY_RUN` |  | only log which tags would be deleted |
| `-retention-keep` | `DOCKERREGISTRY_RETENTION_KEEP` | `-1` | for repositories no stored rule covers: how many of the newest tags to keep; -1 keeps all |
| `-retention-keep-tags` | `DOCKERREGISTRY_RETENTION_KEEP_TAGS` |  | for those repositories: tags that always stay, as patterns separated by commas, such as latest,release-* |
| `-retention-repositories` | `DOCKERREGISTRY_RETENTION_REPOSITORIES` | `**` | the repositories -retention-keep applies to, as a pattern |
| `-retention-schedule` | `DOCKERREGISTRY_RETENTION_SCHEDULE` | `0 3 * * *` | when old tags are deleted and unused data removed, as a cron expression ("0 3 * * *": 3:00 every day); "off" never |
| `-retention-tz` | `DOCKERREGISTRY_RETENTION_TZ` |  | time zone of the schedule, such as Europe/Berlin; empty is the system's (UTC in the container) |
| `-s3-access-key` | `DOCKERREGISTRY_S3_ACCESS_KEY` |  | access key id |
| `-s3-bucket` | `DOCKERREGISTRY_S3_BUCKET` |  | bucket for the image content |
| `-s3-endpoint` | `DOCKERREGISTRY_S3_ENDPOINT` |  | address of S3-compatible storage, such as https://fsn1.your-objectstorage.com; empty is Amazon S3 |
| `-s3-path-style` | `DOCKERREGISTRY_S3_PATH_STYLE` |  | put the bucket into the path of addresses instead of the host name (needed by MinIO) |
| `-s3-prefix` | `DOCKERREGISTRY_S3_PREFIX` |  | folder inside the bucket, so several registries can share one |
| `-s3-region` | `DOCKERREGISTRY_S3_REGION` | `us-east-1` | region of the bucket |
| `-s3-secret-key` | `DOCKERREGISTRY_S3_SECRET_KEY` |  | secret access key (better set in the environment than on the command line) |
| `-sftp-addr` | `DOCKERREGISTRY_SFTP_ADDR` |  | SFTP server as host or host:port, such as u12345.your-storagebox.de:23 |
| `-sftp-host-key` | `DOCKERREGISTRY_SFTP_HOST_KEY` |  | the server's public host key, as ssh-keyscan prints it (required: it proves the server is the right one) |
| `-sftp-key-file` | `DOCKERREGISTRY_SFTP_KEY_FILE` |  | file with the private SSH key for SFTP |
| `-sftp-password` | `DOCKERREGISTRY_SFTP_PASSWORD` |  | SFTP password (better set in the environment), or use -sftp-key-file |
| `-sftp-root` | `DOCKERREGISTRY_SFTP_ROOT` |  | directory on the SFTP server for the image content; it must exist |
| `-sftp-user` | `DOCKERREGISTRY_SFTP_USER` |  | SFTP user name |
| `-storage` | `DOCKERREGISTRY_STORAGE` | `local` | where image content is kept: local (the data directory), s3 (S3 or S3-compatible object storage) or sftp (an SFTP server, such as a storage box) |
| `-trusted-proxies` | `DOCKERREGISTRY_TRUSTED_PROXIES` |  | addresses or CIDRs of reverse proxies whose X-Forwarded-For and X-Forwarded-Proto are believed, separated by commas |
| `-url` | `DOCKERREGISTRY_URL` |  | the address the registry is reached at, such as https://registry.example.com; empty takes it from each request |

## Commands

```
dockerregistry serve                        run the registry
dockerregistry version                      print the version
dockerregistry admin user add [-role push] [-password-stdin] <name>
dockerregistry admin user list | role <name> <role> | password [-password-stdin] <name> | remove <name>
dockerregistry admin token create [-access pull|push|admin] [-expires 90d] <user> <token name>
dockerregistry admin token list <user> | remove <user> <token id>
dockerregistry admin retention list | remove <rule id>
dockerregistry admin retention add [-keep N | -keep-all] [-keep-tags latest,release-*] <repositories>
dockerregistry admin retention run [-dry-run] [-gc-grace 1h]
dockerregistry admin gc [-dry-run] [-gc-grace 1h]
```

## Addresses

| Address | What it is |
|---------|------------|
| `/v2/` | the registry protocol (OCI distribution spec 1.1), including the referrers list and `/v2/_catalog` |
| `/token` | where Docker exchanges the credentials of `docker login` for a token valid 15 minutes |
| `/healthz` | answers `ok` while the process runs (the container's health check) |

## The data directory

| Path | What it holds |
|------|---------------|
| `secret.key` | the key that protects stored secrets; back it up, never share it |
| `dockerregistry.db` | the SQLite database (unless `-database` names Postgres) |
| `blobs/` | image content with `-storage local` |
| `dockerregistry.lock` | held while `serve` runs, so two never share the directory |
