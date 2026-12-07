.PHONY: build test test-postgres postgres postgres-stop image e2e conformance okf

# VERSION is what "dockerregistry version" shows.
VERSION ?= dev
build:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/dockerregistry ./cmd/dockerregistry

# Memory and SQLite.
test:
	go vet ./... && go test ./...

# Also Postgres: start one with "make postgres" first.
PG_DSN := postgres://postgres@localhost:55432/postgres?sslmode=disable
test-postgres:
	DOCKERREGISTRY_TEST_POSTGRES='$(PG_DSN)' go test -race ./...

postgres:
	docker run -d --rm --name dockerregistry-pg -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1:55432:5432 postgres:18-alpine
	@until docker exec dockerregistry-pg pg_isready -U postgres >/dev/null 2>&1; do sleep 1; done

postgres-stop:
	docker stop dockerregistry-pg

image:
	docker build -t dockerregistry:e2e --build-arg VERSION=$(VERSION) .

# The real Docker client against the container; STORAGE=local, s3 or sftp.
STORAGE ?= local
e2e:
	scripts/e2e.sh $(STORAGE)

# The OCI distribution-spec conformance suite against the container.
conformance:
	scripts/conformance.sh

okf:
	uv run .claude/skills/okf-validate/scripts/okf_validate.py .okf --strict
