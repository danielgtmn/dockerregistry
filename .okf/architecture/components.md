---
type: Architecture
title: Components and the path of a push
description: The packages of the one process and what happens on docker login, push, pull and a retention run.
tags: [architecture, registry]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
sources:
  - id: registry
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/registry/registry.go
    title: internal/registry/registry.go
  - id: blobs
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/registry/blobs.go
    title: internal/registry/blobs.go
  - id: gc
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/retention/gc.go
    title: internal/retention/gc.go
---

# docker login

1. `GET /v2/` without credentials answers 401 with `WWW-Authenticate: Bearer realm="<url>/token",service=…`.
2. The client sends the user name and password (or a `dkr_` token) with HTTP Basic to `/token`.
   `internal/access` checks it (sesam's password plugin, or the token's hash) within the attempt limits
   and signs a bearer token valid 15 minutes (HMAC with a key sealed by panzerschrank in the `secrets` table).
3. Later requests carry the bearer token. HTTP Basic on `/v2/` works too (checked credentials are
   remembered for 2 minutes in memory, so the password hash is not computed per request).[^registry]

# Push

1. `POST /v2/<name>/blobs/uploads/` creates an `uploads` row with the SHA-256 state of nothing.
2. Each `PATCH` streams its body into a new part (`parts/<2>/<id>`) in depot while hashing it, then
   saves the part list and hash state (version check: two chunks at once, one gets 416).
3. `PUT ?digest=` checks the digest from the saved state and records the blob (`blobs`: digest, size,
   parts) and that the repository holds it (`repository_blobs`). The same content uploaded again is
   linked and the new parts are deleted.[^blobs]
4. `PUT /v2/<name>/manifests/<tag>` checks that every blob (or listed manifest) is in the repository,
   reads the build time from the image configuration, stores the manifest in the database and points the tag.

# Pull

Manifests come from the database, blobs from depot: the parts in order, ranges only from the parts they cover.

# Retention and garbage collection

Per repository the first matching rule picks the tags to delete (newest by build time first, protected
patterns always stay), and only the tags are deleted. Garbage collection then keeps every manifest that
a tag, an index or a subject reaches (or that is younger than the grace period), deletes the others,
unlinks blobs no remaining manifest uses, and deletes blobs no repository holds with their parts.[^gc]

[^registry]: internal/registry/registry.go
[^blobs]: internal/registry/blobs.go
[^gc]: internal/retention/gc.go
