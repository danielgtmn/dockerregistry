---
type: Roadmap
title: Roadmap
description: What is built, what is missing before the move to the organisation, and what comes after.
tags: [roadmap, planning]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
status: draft
stale_after: 2027-02-01
---

# Built

* The OCI distribution API (spec 1.1, conformance suite passes), `/token` for `docker login`.
* Users with roles pull, push and admin, access tokens, attempt limits.
* Storage in a directory, S3 or SFTP; metadata on SQLite or Postgres.
* Retention rules per repository (port of docker-cleanup), schedule, garbage collection.
* Admin commands, container image, CI with the real Docker client on every storage and the conformance suite.

# Before the move to the organisation

* A product name in the organisation's style, and logos in `docs/images/`.
* Transfer of the repository; until then the module path and links already point at `ownlabs-dev/dockerregistry`.
* Branch rules on `main` (required checks `go`, `e2e`, `conformance`, `okf`, `commits`) and the wiki created once.
* A first release; the image moves to `ghcr.io/ownlabs-dev/dockerregistry`.

# After

* Permissions per repository (who may push where), and a self-service way for people to make their own tokens.
* A web interface (browse repositories, tags and sizes; manage users, tokens and rules).
* Copying and appending in depot, to compact uploads of many chunks ([Blobs as parts](/decisions/blobs-as-parts.md)).
* An access-token plugin in sesam, so tokens move out of the registry ([Sign-in with sesam](/decisions/sesam-sign-in.md)).
* Backups and updates as in OwnMail.
