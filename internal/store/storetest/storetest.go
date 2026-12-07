// Package storetest opens stores for tests on every database OwnCMS
// supports: memory and SQLite always, Postgres when DOCKERREGISTRY_TEST_POSTGRES
// holds the URL of a server the tests may create databases on, e.g.
// postgres://postgres@localhost:55432/postgres?sslmode=disable (make
// postgres starts one in Docker). Each test gets a database of its own.
package storetest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/ownlabs-dev/ablage/memstore"

	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// PostgresEnv names the variable with the Postgres URL.
const PostgresEnv = "DOCKERREGISTRY_TEST_POSTGRES"

// Backend is one kind of database.
type Backend struct {
	Name string
	Open func(t *testing.T) *store.Store
}

// Backends are the databases to run a test on.
func Backends() []Backend {
	b := []Backend{
		{"memory", func(t *testing.T) *store.Store {
			st, err := store.New(memstore.New())
			if err != nil {
				t.Fatal(err)
			}
			return st
		}},
		{"sqlite", func(t *testing.T) *store.Store {
			st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "dockerregistry.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			return st
		}},
	}
	if dsn := os.Getenv(PostgresEnv); dsn != "" {
		b = append(b, Backend{"postgres", func(t *testing.T) *store.Store { return openPostgres(t, dsn) }})
	}
	return b
}

// Each runs fn once per backend as a subtest.
func Each(t *testing.T, fn func(t *testing.T, st *store.Store)) {
	for _, b := range Backends() {
		t.Run(b.Name, func(t *testing.T) { fn(t, b.Open(t)) })
	}
}

// openPostgres creates a database of its own for t and drops it after.
func openPostgres(t *testing.T, dsn string) *store.Store {
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	b := make([]byte, 6)
	rand.Read(b)
	name := "dockerregistry_test_" + hex.EncodeToString(b)
	ctx := context.Background()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	st, err := store.OpenPostgres(u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		st.Close()
		if _, err := admin.ExecContext(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Logf("drop %s: %v", name, err)
		}
	})
	return st
}
