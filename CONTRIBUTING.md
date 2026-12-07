# Contributing to dockerregistry

Thanks for wanting to help. A few things make it easier for everyone:

- **Open an issue first** for anything bigger than a small fix, so we can
  agree on the approach before you spend time on it. Changes to stored
  formats (table and field names, token formats, names in the storage)
  always need a design discussion on an issue first.
- **Read [AGENTS.md](AGENTS.md).** It has the rules that are easy to break
  (where permissions are checked, what must never be renamed, why content
  is stored as parts, that everything works on SQLite and Postgres), for
  people and AI coding agents alike.
- **Conventional Commits** for every commit and the pull request title
  (`feat: …`, `fix: …`, `docs: …`); the `commits` check enforces it.
- **Docs in the same pull request:** update the page in [`wiki/`](wiki/)
  that describes the behaviour you change, and the matching concept in
  [`.okf/`](.okf/index.md) when a rule, a decision or how a part works
  changes.
- **Text people read** (README, wiki, flag help, command output) says what
  something does for them, not which technology is behind it.
- Security problems go through [SECURITY.md](SECURITY.md), never a public
  issue.

## Build and test

You need Go (the version in [`go.mod`](go.mod)), and Docker, curl and jq for the tests on
Postgres, the end-to-end test and the conformance suite.

```sh
make test                      # go vet + go test on memory and SQLite
make postgres test-postgres    # the same on Postgres too; make postgres-stop afterwards
make build                     # bin/dockerregistry
scripts/e2e.sh local           # the real Docker client against the container (also: s3, sftp)
make conformance               # the OCI distribution-spec conformance suite
make okf                       # the .okf bundle (Python 3.11+, uv)
```

`scripts/e2e.sh` builds the image, starts it (with MinIO for `s3`, built
from source once because MinIO no longer publishes images, or an SFTP
server for `sftp`), and then does what a person does: `docker login` with a
password and with an access token, `docker push` of a real image and four
builds of a test image, `docker pull` after deleting the local copies, a
tag listing, a retention rule with a dry run and a real run, and checks
that the deleted tags are gone, their content was removed from the storage,
and the kept tags still pull. `E2E_LARGE_MB=500` adds an image with a large
layer.

## Run it locally

```sh
make build
DOCKERREGISTRY_ADMIN_USER=admin DOCKERREGISTRY_ADMIN_PASSWORD=local-password \
  bin/dockerregistry serve -data /tmp/registry-data -listen 127.0.0.1:5000
curl -u admin:local-password localhost:5000/v2/_catalog
bin/dockerregistry admin user list -data /tmp/registry-data
```

Docker Desktop runs its daemon in a virtual machine, which does not reach a
registry on the host's `localhost`; use the container (`make image`, then
the commands in `scripts/e2e.sh`) to try it with `docker push`.

## Pull requests

- `main` is protected: pull requests only, merged with a merge commit.
- Fill in the pull request template; say what you tested end to end and
  what you could not test.
- Releases are made by the maintainer.

By contributing you agree that your contribution is licensed under the
[AGPL-3.0](LICENSE), like the rest of the project.
