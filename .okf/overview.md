---
type: Project Overview
title: dockerregistry at a glance
description: What it is, how it runs, what it is built from, and where to start reading this bundle.
resource: https://github.com/ownlabs-dev/dockerregistry
tags: [overview, architecture]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
stale_after: 2027-03-01
sources:
  - id: agents
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/AGENTS.md
    title: AGENTS.md (layout, rules, workflow)
  - id: serve-go
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/cmd/dockerregistry/serve.go
    title: cmd/dockerregistry/serve.go
---

# Overview

dockerregistry is a private registry for container images, written in Go as
the module `github.com/ownlabs-dev/dockerregistry` and licensed AGPL-3.0
like the organisation's other products. It serves the OCI distribution API
itself (it is not a wrapper around distribution/registry any more) and
passes the OCI conformance suite.[^agents]

It is built like OwnMail and OwnCMS: one binary, one process, data in
ablage repositories on SQLite or Postgres, sign-in through sesam, secrets
sealed with panzerschrank, files through depot.[^serve-go]

# One process

| Part | Package | Role |
|------|---------|------|
| registry | `internal/registry` | `/v2/` and `/token`; identifies the caller and checks pull, push or admin |
| access | `internal/access` | users and passwords in sesam, access tokens `dkr_`, bearer tokens |
| blobs | `internal/blobs` | image content as parts in a depot store (directory, S3, SFTP) |
| retention | `internal/retention` | tag selection ported from docker-cleanup, schedule, garbage collection |
| store | `internal/store` | metadata in ablage on SQLite or Postgres |

# Where to read next

* [Components and the path of a push](/architecture/components.md)
* [Serve the OCI API directly](/decisions/oci-api-directly.md) and [Blobs as parts](/decisions/blobs-as-parts.md)
* [Stored-format names](/concepts/stored-format-names.md)
* [Roadmap](/roadmap.md)

[^agents]: AGENTS.md (layout, rules, workflow)
[^serve-go]: cmd/dockerregistry/serve.go
