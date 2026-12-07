package store

import (
	"errors"
	"time"

	"github.com/ownlabs-dev/ablage"
	"github.com/ownlabs-dev/sesam/v2"
)

// The rows as stored. A change to a row struct is a change of the schema:
// ablage only adds tables, fields and indexes, so fields are never renamed
// or retyped. Times are whole seconds.

// userRow is a person (or a machine account) that signs in to the
// registry. Username is unique, lower case. The password hash, attempt
// counters and the rest of signing in live in sesam's auth_* tables in the
// same database; AuthUserID points at the sesam user.
type userRow struct {
	ID         string
	Username   string `db:",unique"`
	AuthUserID string `db:",ref=auth_users,unique"`
	// Role is "pull", "push" or "admin" (see the Role constants).
	Role      string
	CreatedAt time.Time
}

// tokenRow is an access token of a user, used instead of the password
// (docker login, CI). Hash is the hex SHA-256 of the token, so the database
// never holds a usable one. Access narrows the user's role; ExpiresAt nil
// means it never expires.
type tokenRow struct {
	ID         string
	UserID     string `db:",ref=users,cascade,index"`
	Name       string
	Hash       string `db:",unique"`
	Access     string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	ExpiresAt  *time.Time
}

// secretRow is a value the registry keeps for itself, sealed with the
// secret key of the data directory (panzerschrank, purpose
// "dockerregistry:<name>").
type secretRow struct {
	ID        string
	Name      string `db:",unique"`
	Sealed    string
	CreatedAt time.Time
}

// repositoryRow is a repository (an image name such as "team/app").
type repositoryRow struct {
	ID        string
	Name      string `db:",unique"`
	CreatedAt time.Time
}

// Part is one stored piece of a blob in the blob storage (depot). A blob
// is the concatenation of its parts in order; most have exactly one.
type Part struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// blobRow is a blob (layer or image configuration) by its digest, kept
// once however many repositories hold it.
type blobRow struct {
	ID        string
	Digest    string `db:",unique"`
	Size      int64
	Parts     []Part
	CreatedAt time.Time
}

// repoBlobRow says that a repository holds a blob: it was uploaded to or
// mounted into it. Only then can it be read through the repository.
type repoBlobRow struct {
	ID        string
	RepoID    string `db:",ref=repositories,cascade"`
	Digest    string `db:",index"`
	CreatedAt time.Time
}

// manifestRow is a manifest of a repository, with its content. Blobs are
// the digests of the blobs it refers to (configuration and layers),
// Children the manifests an index lists. Subject is the digest of the
// manifest it refers to (referrers), ImageCreated when the image was built
// according to its configuration (nil when unknown).
type manifestRow struct {
	ID           string
	RepoID       string `db:",ref=repositories,cascade"`
	Digest       string
	MediaType    string
	ArtifactType string
	Size         int64
	Content      []byte
	Subject      string
	Blobs        []string
	Children     []string
	Annotations  map[string]string
	ImageCreated *time.Time
	CreatedAt    time.Time
}

// tagRow points a tag of a repository at a manifest.
type tagRow struct {
	ID        string
	RepoID    string `db:",ref=repositories,cascade"`
	Name      string
	Digest    string
	UpdatedAt time.Time
}

// uploadRow is an upload in progress. Parts are what arrived so far,
// HashState the SHA-256 state over them (so a chunk does not need the
// earlier ones again). Version guards against two chunks at once.
type uploadRow struct {
	ID        string
	Version   int64  `db:",version"`
	RepoID    string `db:",ref=repositories,cascade,index"`
	Parts     []Part
	Size      int64
	HashState []byte
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ruleRow is a retention rule. Rules are tried in the order of Position;
// the first whose Repositories pattern matches a repository decides. Keep
// is how many of the newest tags stay; nil keeps all of them (a rule that
// leaves matching repositories alone). Tags matching KeepTags always stay.
type ruleRow struct {
	ID           string
	Position     int64
	Repositories string
	Keep         *int
	KeepTags     []string
	CreatedAt    time.Time
}

type repos struct {
	users     *ablage.Repository[userRow]
	tokens    *ablage.Repository[tokenRow]
	secrets   *ablage.Repository[secretRow]
	repos     *ablage.Repository[repositoryRow]
	blobs     *ablage.Repository[blobRow]
	repoBlobs *ablage.Repository[repoBlobRow]
	manifests *ablage.Repository[manifestRow]
	tags      *ablage.Repository[tagRow]
	uploads   *ablage.Repository[uploadRow]
	rules     *ablage.Repository[ruleRow]
}

func newRepos(st ablage.Store) (repos, error) {
	var r repos
	var errs []error
	add := func(err error) { errs = append(errs, err) }
	var err error
	// sesam's tables (auth_*) live in the same store: users reference
	// auth_users, and one Migrate covers both.
	add(declareSignIn(st))
	r.users, err = ablage.NewRepository[userRow](st, "users")
	add(err)
	r.tokens, err = ablage.NewRepository[tokenRow](st, "tokens")
	add(err)
	r.secrets, err = ablage.NewRepository[secretRow](st, "secrets")
	add(err)
	r.repos, err = ablage.NewRepository[repositoryRow](st, "repositories")
	add(err)
	r.blobs, err = ablage.NewRepository[blobRow](st, "blobs", ablage.WithIndex("created_at"))
	add(err)
	r.repoBlobs, err = ablage.NewRepository[repoBlobRow](st, "repository_blobs", ablage.WithUniqueIndex("repo_id", "digest"))
	add(err)
	r.manifests, err = ablage.NewRepository[manifestRow](st, "manifests", ablage.WithUniqueIndex("repo_id", "digest"),
		ablage.WithIndex("repo_id", "subject"))
	add(err)
	r.tags, err = ablage.NewRepository[tagRow](st, "tags", ablage.WithUniqueIndex("repo_id", "name"), ablage.WithIndex("repo_id", "digest"))
	add(err)
	r.uploads, err = ablage.NewRepository[uploadRow](st, "uploads", ablage.WithIndex("updated_at"))
	add(err)
	r.rules, err = ablage.NewRepository[ruleRow](st, "retention_rules")
	add(err)
	return r, errors.Join(errs...)
}

// with binds every repository to the transaction tx.
func (r repos) with(tx ablage.Store) repos {
	return repos{
		users:     r.users.With(tx),
		tokens:    r.tokens.With(tx),
		secrets:   r.secrets.With(tx),
		repos:     r.repos.With(tx),
		blobs:     r.blobs.With(tx),
		repoBlobs: r.repoBlobs.With(tx),
		manifests: r.manifests.With(tx),
		tags:      r.tags.With(tx),
		uploads:   r.uploads.With(tx),
		rules:     r.rules.With(tx),
	}
}

// declareSignIn declares sesam's tables on st, so they are created and
// migrated with the registry's own and users can reference auth_users.
// internal/access sets up sesam with its full configuration on the same
// store; declaring the same tables again there changes nothing.
func declareSignIn(st ablage.Store) error {
	_, err := sesam.New(sesam.Config{Store: st, BaseURL: "http://localhost"})
	return err
}
