# Storage

Image content (layers and image configurations) is kept in one of three
places. Users, tags, rules and which images exist are kept in a database.

## A directory (default)

`/data/blobs` in the data volume. Nothing to set.

## S3 or S3-compatible object storage

```sh
DOCKERREGISTRY_STORAGE=s3
DOCKERREGISTRY_S3_ENDPOINT=https://fsn1.your-objectstorage.com   # empty: Amazon S3
DOCKERREGISTRY_S3_REGION=fsn1
DOCKERREGISTRY_S3_BUCKET=images
DOCKERREGISTRY_S3_PREFIX=registry          # optional folder in the bucket
DOCKERREGISTRY_S3_ACCESS_KEY=…
DOCKERREGISTRY_S3_SECRET_KEY=…
DOCKERREGISTRY_S3_PATH_STYLE=true          # MinIO needs it
```

The bucket must exist. Downloads go through the registry; the bucket never
has to be reachable for clients.

## An SFTP server (such as a storage box)

```sh
DOCKERREGISTRY_STORAGE=sftp
DOCKERREGISTRY_SFTP_ADDR=u12345.your-storagebox.de:23
DOCKERREGISTRY_SFTP_USER=u12345
DOCKERREGISTRY_SFTP_PASSWORD=…             # or DOCKERREGISTRY_SFTP_KEY_FILE=/run/secrets/key
DOCKERREGISTRY_SFTP_HOST_KEY='ssh-ed25519 AAAA…'
DOCKERREGISTRY_SFTP_ROOT=images            # must exist
```

Get the host key with `ssh-keyscan -p 23 u12345.your-storagebox.de`. It is
required: it proves the registry talks to your server.

## The database

SQLite in the data volume by default. For Postgres:

```sh
DOCKERREGISTRY_DATABASE=postgres://user:password@db:5432/registry?sslmode=require
```

The storage and the database belong together: the database says which
stored pieces make up which image. Back up both, and the secret key.
