---
type: Decision
title: Serve the OCI API directly
description: The registry implements the distribution API itself on depot instead of running distribution/registry with a depot storage driver.
tags: [decision, architecture, storage]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
sources:
  - id: depot
    resource: https://github.com/ownlabs-dev/depot/blob/main/depot.go
    title: depot's Store interface
---

# Decision

`/v2/` is served by `internal/registry`; distribution/registry is no longer used.

# Why

* distribution's storage driver interface needs a writer that appends to an existing file across
  requests (resumable uploads), `Move` (every finished upload is moved from `_uploads` into
  `blobs`) and directory walks. depot has none of these: a driver would emulate `Move` by reading
  the whole blob and writing it again, for every layer of every push, on S3 and SFTP alike.
* Users, tokens and permissions have to come from sesam and ablage; distribution's htpasswd or token
  auth would need a separate token server.
* Retention needs tags, manifests and build times as data; in distribution they are files in the storage.
* The API is small and has a conformance suite: it passes (856 checks, 0 failures, 2 optional skips).

# Consequences

* Metadata (repositories, manifests, tags, which repository holds which blob) is in the database, not
  in the storage; the database and the storage are backed up together.
* Behaviour of `/v2/` follows the spec; `make conformance` runs in CI.
