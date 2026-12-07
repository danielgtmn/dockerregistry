---
type: Concept
title: Stored-format names
description: Names that are part of stored data or clients' configuration and must never change once released.
tags: [compatibility, stored-format]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
sources:
  - id: access
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/access/access.go
    title: internal/access/access.go
  - id: repos
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/store/repos.go
    title: internal/store/repos.go
---

# Frozen once released

| Name | Where | Breaks if changed |
|------|-------|-------------------|
| `dkr_` | prefix of access tokens | every token in use; secret scanners |
| bearer token: base64url JSON (`sub`, `name`, `access`, `exp`), `.`, HMAC-SHA256 over `dockerregistry-bearer\x00` + payload | `/token` | tokens in clients for up to 15 minutes |
| `bearer-signing-key`, purpose `dockerregistry:bearer-signing-key` | `secrets` table, sealed with `secret.key` | the registry cannot start |
| `parts/<2>/<id>` | names in the blob storage | blobs whose rows list them |
| tables `users`, `tokens`, `secrets`, `repositories`, `blobs`, `repository_blobs`, `manifests`, `tags`, `uploads`, `retention_rules` and sesam's `auth_*` | database | the data |
| `dockerregistry:sign-in:client:<address>` | attempt counters | limits start over |
| `DOCKERREGISTRY_*`, `dockerregistry.db`, `dockerregistry.lock`, `blobs/` | settings and the data directory | every installation |
