---
type: Decision
title: Sign-in with sesam
description: Users and passwords live in sesam; access tokens and bearer tokens are the registry's own until sesam has a token plugin.
tags: [decision, sign-in]
generated: { by: claude-code/claude-opus-5-5, at: 2026-12-07T12:00:00Z }
sources:
  - id: access
    resource: https://github.com/ownlabs-dev/dockerregistry/blob/main/internal/access/access.go
    title: internal/access/access.go
---

# Decision

A `users` row (name, role) points at its sesam user, created with sesam's password plugin
(`Identifier: Username`, sign-up disabled). Passwords are checked with `VerifyPassword`; sesam's HTTP
handler and sessions are not used. Access tokens (`dkr_`, stored as SHA-256) and the bearer tokens of
`/token` (HMAC-signed, 15 minutes, key sealed by panzerschrank) are the registry's.

# Why

The registry protocol has no cookies and no sign-in page: every request carries HTTP Basic or a bearer
token. sesam has no access-token plugin yet (its roadmap lists `plugins/apitoken`), and no call that
checks a password without starting a session other than `VerifyPassword`, whose attempt counter is
named for changing a password.

# Consequences

* Proposed sesam changes: `plugins/apitoken` (create, list, revoke, verify hashed tokens with a scope),
  and a `CheckCredentials` in the password plugin for protocols like HTTP Basic, with its own counter.
* Credentials checked once are remembered in memory for 2 minutes (a hash of them), so a client that
  sends HTTP Basic with every request does not cost a password hash each time.
