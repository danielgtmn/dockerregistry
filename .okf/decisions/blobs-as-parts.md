---
type: Decision
title: Blobs as parts
description: Every upload chunk is its own object in depot and a blob is the list of its parts in the database, because depot can neither append nor copy nor rename.
tags: [decision, storage, depot]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
sources:
  - id: blobs
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/blobs/blobs.go
    title: internal/blobs/blobs.go
---

# Decision

A `PATCH` (or the body of a single-request upload) streams into a new depot object
`parts/<2 characters>/<random id>`. The `uploads` row lists its parts and the SHA-256 state; the
finished blob row lists the same parts. Reading a blob opens the parts in order; a range opens only the
parts it covers with `GetRange`.

# Why

depot's `Store` has `Put`, `PutNew`, `Get`, `GetRange`, `Stat`, `List`, `Delete`: no append, no
server-side copy, no rename. Resumable chunked uploads and content addressing (the digest is known only
at the end) would otherwise mean reading every finished upload back and writing it again under its
digest. With parts, finishing an upload of any size is one database write, on every backend.

# Consequences

* Docker sends a layer as one streamed `PATCH`, so almost every blob has one part. Clients that send
  many small chunks make many small objects; nothing compacts them yet.
* Parts are only reachable through the database: losing the database loses the mapping.
* Proposed depot change: an optional `Copier` (S3 CopyObject/UploadPartCopy, rename on local and SFTP)
  and an optional `Composer` (S3 multipart upload with UploadPartCopy) found by type assertion, like
  `Presigner`; with them uploads could be compacted into one object per blob in the background.
