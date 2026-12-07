# AGENTS.md

Guidance for AI coding agents (and people) working on dockerregistry. User
documentation lives in [`wiki/`](wiki/) and is copied to the GitHub wiki by
the `wiki` workflow. Project knowledge for maintainers (architecture,
decisions, stored formats, the roadmap) is in [`.okf/`](.okf/index.md).

## What this is

A private registry for container images in Go: one binary, one process
(`dockerregistry serve`) that serves the OCI distribution API (`/v2/`) and
`/token` for `docker login`. It follows the pattern of the organisation's
products (OwnMail, OwnCMS): data in ablage repositories on SQLite
(`<data>/dockerregistry.db`) or Postgres (`-database`), sign-in through
sesam, secrets sealed with panzerschrank, files through depot. Image content
lives in a depot store: a directory (`<data>/blobs`), S3 or SFTP. Retention
(the port of docker-cleanup) and garbage collection are built in.

## Layout

```
cmd/dockerregistry/    entry point: serve, admin (users, tokens, retention, gc), version; flags with DOCKERREGISTRY_* env
internal/registry/     the OCI distribution API and /token; permission checks per request (pull, push, admin)
internal/access/       users and passwords (sesam), access tokens dkr_…, bearer tokens signed with a sealed key
internal/blobs/        image content as parts in a depot store; reading a blob across its parts and ranges
internal/retention/    tag selection (ported from docker-cleanup), patterns, cron schedule, garbage collection
internal/store/        data in ablage repositories (repos.go), SQLite or Postgres; storetest/ runs tests on every database
scripts/               e2e.sh (real Docker client), conformance.sh (OCI suite), commit-type.sh
wiki/                  user documentation (copied to the GitHub wiki on every push to main)
.okf/                  project knowledge bundle (Open Knowledge Format)
.claude/skills/        agent skills for this repository (okf, okf-validate, okf-visualize)
```

## Rules that are easy to break

- **Permissions are checked in `internal/registry`**, from the identity
  `internal/access` returns: pull reads, push also writes, admin also
  deletes. An access token has at most its user's role. Anonymous requests
  get a 401 with the bearer challenge, so Docker asks for credentials.
- **Every database.** SQLite and Postgres are both supported. Use ablage
  queries only. Tests of the store, access and the registry run through
  `storetest.Each`; run them on Postgres too (`make postgres test-postgres`)
  before calling a change done.
- **Schema changes** are changes to the row structs in
  `internal/store/repos.go`; ablage only adds tables, fields and indexes.
  Never rename or retype a field. No joins. Inside a transaction use only
  the repositories bound to it.
- **Stored-format names are frozen once released:** the token prefix
  `dkr_`, the bearer token format and its HMAC label, the sealed secret
  name `bearer-signing-key` with purpose `dockerregistry:bearer-signing-key`,
  the part names `parts/<2>/<id>` in the blob storage, the attempt-counter
  keys `dockerregistry:…`, the table names, and the `DOCKERREGISTRY_*`
  variables ([list](.okf/concepts/stored-format-names.md)).
- **Content is never copied in the storage.** depot has no append, copy or
  rename, so an upload's chunks are parts and a blob is the list of its
  parts in the database ([decision](.okf/decisions/blobs-as-parts.md)).
  Anything that deletes parts must first make sure no blob or upload row
  still lists them.
- **Garbage collection keeps fresh data.** Nothing younger than the grace
  period (`-gc-grace`, 1 hour) is removed: a push in progress uploads blobs
  before the manifest that uses them.
- **The protocol is the spec.** Behaviour of `/v2/` follows the OCI
  distribution spec; run `make conformance` after changing
  `internal/registry`.
- **Secrets** (passwords, access tokens, bearer tokens, storage keys) never
  appear in logs or error messages. Access tokens are stored as SHA-256
  hashes only.
- **New dependencies** need a good reason; prefer the standard library and
  the organisation's libraries (ablage, sesam, panzerschrank, depot). Pin
  GitHub Actions to commit SHAs with a version comment.
- **User-facing text** (README, wiki, flag help, command output, error
  messages) says what something does for the person, never which library
  or technique is behind it.

## Commands

```sh
make test                      # go vet + go test (memory and SQLite)
make postgres test-postgres    # also on Postgres in Docker (make postgres-stop afterwards)
go test -race ./...            # what CI runs (with DOCKERREGISTRY_TEST_POSTGRES set)
make build                     # bin/dockerregistry
scripts/e2e.sh local           # real docker login/push/pull/retention against the container; also s3, sftp
make conformance               # the OCI distribution-spec conformance suite against the container
make okf                       # the .okf bundle (Python 3.11+, uv)
scripts/commit-type_test.sh    # the commit check
```

## Documentation

Update the page in [`wiki/`](wiki/) (and the README where it covers the
same) in the same PR as the behaviour it describes. Never edit the GitHub
wiki itself. Links between wiki pages use `[[Title|Page-Name]]`.

## Project knowledge (.okf)

[`.okf/`](.okf/index.md) is a knowledge bundle in the
[Open Knowledge Format](https://github.com/GoogleCloudPlatform/knowledge-catalog/tree/main/okf).
Read `.okf/index.md` first in an unfamiliar area. A PR that changes a rule,
a decision, a stored format or how a part works updates the matching
concept in the same PR (new `generated` date, a dated line in
`.okf/log.md`). Public repository: no names of people or customers, no
local paths, no unfixed security findings. Run `make okf` before committing
changes to the bundle; CI runs it too.

## Git

- `main` is protected: pull requests only, merged with a merge commit.
- Conventional Commits for every commit and PR title (the `commits` check
  enforces it).
- Releases are made by hand by the maintainer. Never push a `v*` tag or
  publish a release yourself.
- Done means tested end to end (`scripts/e2e.sh`); say explicitly what
  could not be tested.
