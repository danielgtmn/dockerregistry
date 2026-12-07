<!-- Title: Conventional Commits, e.g. "feat(retention): keep tags matching a pattern". Every commit on main must follow it too. -->

Closes #

## What changes

## How it was tested

- [ ] `gofmt`, `go vet ./...` and `go test -race ./...` (`make postgres test-postgres` for the store, access and registry)
- [ ] Tried with the real Docker client: `scripts/e2e.sh local` (and `s3`, `sftp` when storage changed)
- [ ] The OCI conformance suite when the registry protocol changed (`make conformance`)
- [ ] Docs in `wiki/`, README and `.okf` updated where they describe this (`okf_validate.py .okf --strict`)

## Not tested / open questions
