// Package store keeps the registry's data apart from the image content
// itself: the people who sign in, their access tokens, sealed settings,
// repositories, which blobs each repository holds, manifests, tags,
// uploads in progress and the retention rules. It knows nothing about
// permissions or the registry protocol; internal/access and
// internal/registry decide what is allowed and what a request means.
//
// The data lives in typed ablage repositories (github.com/ownlabs-dev/ablage)
// on SQLite (OpenSQLite, dockerregistry.db in the data directory) or
// Postgres (OpenPostgres), or in memory for tests (New with a memstore).
// There are no joins: related rows are loaded in one batch per relation.
// Ids are strings.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ownlabs-dev/ablage"
	"github.com/ownlabs-dev/ablage/sqlstore"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	_ "modernc.org/sqlite"             // registers the "sqlite" driver (pure Go, no cgo)
)

// Store is the registry's database.
type Store struct {
	// db is the database behind st; nil for a store from New.
	db *sql.DB
	st ablage.Store
	r  repos
	// Now is the clock for created_at and similar fields.
	Now func() time.Time
}

// sqliteDSN are the SQLite settings of every connection.
//
//   - foreign_keys(1): ablage relies on the database for references.
//   - busy_timeout, journal_mode(WAL), synchronous(NORMAL): the usual
//     settings for one process writing; the admin commands may write from
//     a second process at the same time and wait for the lock.
//   - _txlock=immediate: every transaction takes the write lock when it
//     begins, so a transaction that reads and then writes never fails
//     upgrading its lock.
const sqliteDSN = "?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"

// OpenSQLite opens (or creates) the SQLite database at file and brings its
// schema up to date.
func OpenSQLite(file string) (*Store, error) {
	// Create the file ourselves so it never exists with wider permissions.
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	if err := os.Chmod(file, 0o600); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", file+sqliteDSN)
	if err != nil {
		return nil, err
	}
	// One connection: every write and every transaction is serialized
	// inside the process. Inside a transaction only its own repositories
	// are used (repos.with(tx)), or the call waits for the one connection
	// forever; the memory store used in tests fails the same way.
	db.SetMaxOpenConns(1)
	return open(db, sqlstore.SQLite, file)
}

// OpenPostgres connects to the Postgres database at dsn
// (postgres://user:password@host:5432/name?sslmode=...) and brings its
// schema up to date.
func OpenPostgres(dsn string) (*Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect to Postgres: %w", err)
	}
	db.SetMaxOpenConns(10)
	return open(db, sqlstore.Postgres, "Postgres")
}

func open(db *sql.DB, d sqlstore.Dialect, name string) (*Store, error) {
	ss, err := sqlstore.New(db, d)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db, st: ss, Now: time.Now}
	if s.r, err = newRepos(ss); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.st.Migrate(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate %s: %w", name, err)
	}
	return s, nil
}

// New returns a store on st, e.g. memstore.New() in tests. It declares the
// tables and migrates st.
func New(st ablage.Store) (*Store, error) {
	s := &Store{st: st, Now: time.Now}
	var err error
	if s.r, err = newRepos(st); err != nil {
		return nil, err
	}
	if err := s.st.Migrate(context.Background()); err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Ablage is the store the data lives in, for sesam (internal/access),
// which keeps its tables next to the registry's.
func (s *Store) Ablage() ablage.Store { return s.st }

// tx runs fn in one transaction with the repositories bound to it.
func (s *Store) tx(ctx context.Context, fn func(r repos) error) error {
	return s.st.Tx(ctx, func(tx ablage.Store) error { return fn(s.r.with(tx)) })
}

// now is the time for created_at and similar fields, in whole seconds.
func (s *Store) now() time.Time { return time.Unix(s.Now().Unix(), 0).UTC() }

// dup turns ablage's ErrDuplicate into the store's own error.
func dup(err error, mine error) error {
	if errors.Is(err, ablage.ErrDuplicate) {
		return mine
	}
	return err
}

// missing turns ablage's ErrNotFound into the store's own error.
func missing(err error, mine error) error {
	if errors.Is(err, ablage.ErrNotFound) {
		return mine
	}
	return err
}
