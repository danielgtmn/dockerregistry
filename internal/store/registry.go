package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ownlabs-dev/ablage"
)

// Repository is an image name such as "team/app".
type Repository struct {
	ID        string
	Name      string
	CreatedAt time.Time
}

// Blob is a blob by digest with the stored parts that make it up.
type Blob struct {
	Digest    string
	Size      int64
	Parts     []Part
	CreatedAt time.Time
}

// Manifest is a manifest of a repository.
type Manifest struct {
	ID           string
	RepoID       string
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

// Tag points a tag at a manifest.
type Tag struct {
	Name      string
	Digest    string
	UpdatedAt time.Time
}

// Upload is an upload in progress.
type Upload struct {
	ID        string
	Version   int64
	RepoID    string
	Parts     []Part
	Size      int64
	HashState []byte
	CreatedAt time.Time
	UpdatedAt time.Time
}

// RepoBlob says that a repository holds a blob since CreatedAt.
type RepoBlob struct {
	RepoID    string
	Digest    string
	CreatedAt time.Time
}

var (
	errRepoNotFound     = notFoundf("repository not found")
	errBlobNotFound     = notFoundf("blob not found")
	errManifestNotFound = notFoundf("manifest not found")
	errTagNotFound      = notFoundf("tag not found")
	errUploadNotFound   = notFoundf("upload not found")
)

func repoOf(r repositoryRow) Repository {
	return Repository{ID: r.ID, Name: r.Name, CreatedAt: r.CreatedAt}
}

func blobOf(r blobRow) Blob {
	return Blob{Digest: r.Digest, Size: r.Size, Parts: r.Parts, CreatedAt: r.CreatedAt}
}

func manifestOf(r manifestRow) Manifest {
	return Manifest{ID: r.ID, RepoID: r.RepoID, Digest: r.Digest, MediaType: r.MediaType, ArtifactType: r.ArtifactType,
		Size: r.Size, Content: r.Content, Subject: r.Subject, Blobs: r.Blobs, Children: r.Children,
		Annotations: r.Annotations, ImageCreated: r.ImageCreated, CreatedAt: r.CreatedAt}
}

func uploadOf(r uploadRow) Upload {
	return Upload{ID: r.ID, Version: r.Version, RepoID: r.RepoID, Parts: r.Parts, Size: r.Size, HashState: r.HashState,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// Repository returns the repository with the name.
func (s *Store) Repository(ctx context.Context, name string) (Repository, error) {
	row, err := s.r.repos.First(ctx, ablage.Query{Where: ablage.Eq("name", name)})
	if err != nil {
		return Repository{}, missing(err, errRepoNotFound)
	}
	return repoOf(row), nil
}

// EnsureRepository returns the repository with the name, creating it if
// needed.
func (s *Store) EnsureRepository(ctx context.Context, name string) (Repository, error) {
	for range 3 {
		r, err := s.Repository(ctx, name)
		if !errors.Is(err, ErrNotFound) {
			return r, err
		}
		row := repositoryRow{Name: name, CreatedAt: s.now()}
		err = s.r.repos.Create(ctx, &row)
		if err == nil {
			return repoOf(row), nil
		}
		if !errors.Is(err, ablage.ErrDuplicate) {
			return Repository{}, err
		}
		// Created at the same time by another request: read it.
	}
	return Repository{}, conflictf("repository %s is being created and removed at the same time", name)
}

// Repositories lists repository names in lexical order after last, at most
// n (0: all).
func (s *Store) Repositories(ctx context.Context, last string, n int) ([]Repository, error) {
	q := ablage.Query{OrderBy: []ablage.Order{ablage.Asc("name")}, Limit: n}
	if last != "" {
		q.Where = ablage.Gt("name", last)
	}
	rows, err := s.r.repos.Find(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]Repository, len(rows))
	for i, r := range rows {
		out[i] = repoOf(r)
	}
	return out, nil
}

// DeleteRepositoryIfEmpty removes a repository without manifests, blobs or
// uploads, and reports whether it did.
func (s *Store) DeleteRepositoryIfEmpty(ctx context.Context, id string) (bool, error) {
	deleted := false
	err := s.tx(ctx, func(r repos) error {
		for _, c := range []func() (int64, error){
			func() (int64, error) { return r.manifests.Count(ctx, ablage.Eq("repo_id", id)) },
			func() (int64, error) { return r.repoBlobs.Count(ctx, ablage.Eq("repo_id", id)) },
			func() (int64, error) { return r.uploads.Count(ctx, ablage.Eq("repo_id", id)) },
		} {
			n, err := c()
			if err != nil || n > 0 {
				return err
			}
		}
		n, err := r.repos.DeleteWhere(ctx, ablage.Eq("id", id))
		deleted = n > 0
		return err
	})
	return deleted, err
}

// Blob returns the blob with the digest, wherever it is held.
func (s *Store) Blob(ctx context.Context, digest string) (Blob, error) {
	row, err := s.r.blobs.First(ctx, ablage.Query{Where: ablage.Eq("digest", digest)})
	if err != nil {
		return Blob{}, missing(err, errBlobNotFound)
	}
	return blobOf(row), nil
}

// RepoBlob returns the blob with the digest if the repository holds it.
func (s *Store) RepoBlob(ctx context.Context, repoID, digest string) (Blob, error) {
	n, err := s.r.repoBlobs.Count(ctx, ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("digest", digest)))
	if err != nil {
		return Blob{}, err
	}
	if n == 0 {
		return Blob{}, errBlobNotFound
	}
	return s.Blob(ctx, digest)
}

// RepoHasBlobs returns the digests of the list that the repository holds.
func (s *Store) RepoHasBlobs(ctx context.Context, repoID string, digests []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(digests) == 0 {
		return out, nil
	}
	rows, err := s.r.repoBlobs.Find(ctx, ablage.Query{Where: ablage.And(ablage.Eq("repo_id", repoID), ablage.In("digest", digests...))})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.Digest] = true
	}
	return out, nil
}

// linkBlob records that the repository holds the blob; holding it already
// is fine.
func (s *Store) linkBlob(ctx context.Context, r repos, repoID, digest string) error {
	row := repoBlobRow{RepoID: repoID, Digest: digest, CreatedAt: s.now()}
	if err := r.repoBlobs.Create(ctx, &row); err != nil && !errors.Is(err, ablage.ErrDuplicate) {
		return err
	}
	return nil
}

// MountBlob makes an existing blob available in a repository. ErrNotFound
// if there is no blob with the digest.
func (s *Store) MountBlob(ctx context.Context, repoID, digest string) (Blob, error) {
	var out Blob
	err := s.tx(ctx, func(r repos) error {
		row, err := r.blobs.First(ctx, ablage.Query{Where: ablage.Eq("digest", digest)})
		if err != nil {
			return missing(err, errBlobNotFound)
		}
		out = blobOf(row)
		return s.linkBlob(ctx, r, repoID, digest)
	})
	return out, err
}

// CommitBlob stores a finished upload as a blob of the repository. If a
// blob with the digest exists already, it is linked instead and existed
// is true: the caller then removes the parts it uploaded.
func (s *Store) CommitBlob(ctx context.Context, repoID string, b Blob) (existed bool, err error) {
	err = s.tx(ctx, func(r repos) error {
		n, err := r.blobs.Count(ctx, ablage.Eq("digest", b.Digest))
		if err != nil {
			return err
		}
		existed = n > 0
		if !existed {
			row := blobRow{Digest: b.Digest, Size: b.Size, Parts: b.Parts, CreatedAt: s.now()}
			if err := r.blobs.Create(ctx, &row); err != nil {
				return err
			}
		}
		return s.linkBlob(ctx, r, repoID, b.Digest)
	})
	return existed, err
}

// UnlinkBlob removes a blob from a repository; the blob itself stays until
// garbage collection finds it unused. It reports whether the repository
// held it.
func (s *Store) UnlinkBlob(ctx context.Context, repoID, digest string) (bool, error) {
	n, err := s.r.repoBlobs.DeleteWhere(ctx, ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("digest", digest)))
	return n > 0, err
}

// RepoBlobs lists the blobs a repository holds.
func (s *Store) RepoBlobs(ctx context.Context, repoID string) ([]RepoBlob, error) {
	rows, err := s.r.repoBlobs.Find(ctx, ablage.Query{Where: ablage.Eq("repo_id", repoID)})
	if err != nil {
		return nil, err
	}
	out := make([]RepoBlob, len(rows))
	for i, r := range rows {
		out[i] = RepoBlob{RepoID: r.RepoID, Digest: r.Digest, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// BlobsBefore lists the blobs created before t.
func (s *Store) BlobsBefore(ctx context.Context, t time.Time) ([]Blob, error) {
	rows, err := s.r.blobs.Find(ctx, ablage.Query{Where: ablage.Lt("created_at", t)})
	if err != nil {
		return nil, err
	}
	out := make([]Blob, len(rows))
	for i, r := range rows {
		out[i] = blobOf(r)
	}
	return out, nil
}

// DeleteBlobIfUnused removes the blob record if no repository holds it any
// more, and returns it so the caller can remove its parts. ok is false
// when a repository holds it again (or it is gone already).
func (s *Store) DeleteBlobIfUnused(ctx context.Context, digest string) (b Blob, ok bool, err error) {
	err = s.tx(ctx, func(r repos) error {
		n, err := r.repoBlobs.Count(ctx, ablage.Eq("digest", digest))
		if err != nil || n > 0 {
			return err
		}
		row, err := r.blobs.First(ctx, ablage.Query{Where: ablage.Eq("digest", digest)})
		if errors.Is(err, ablage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := r.blobs.DeleteWhere(ctx, ablage.Eq("id", row.ID)); err != nil {
			return err
		}
		b, ok = blobOf(row), true
		return nil
	})
	return b, ok, err
}

// PutManifest stores a manifest in a repository (replacing the stored one
// with the same digest) and, with a tag, points the tag at it.
func (s *Store) PutManifest(ctx context.Context, m Manifest, tag string) error {
	return s.tx(ctx, func(r repos) error {
		now := s.now()
		row := manifestRow{RepoID: m.RepoID, Digest: m.Digest, MediaType: m.MediaType, ArtifactType: m.ArtifactType,
			Size: m.Size, Content: m.Content, Subject: m.Subject, Blobs: m.Blobs, Children: m.Children,
			Annotations: m.Annotations, ImageCreated: m.ImageCreated, CreatedAt: now}
		old, err := r.manifests.First(ctx, ablage.Query{Where: ablage.And(ablage.Eq("repo_id", m.RepoID), ablage.Eq("digest", m.Digest))})
		switch {
		case err == nil:
			row.ID, row.CreatedAt = old.ID, old.CreatedAt
			if err := r.manifests.Replace(ctx, &row); err != nil {
				return err
			}
		case errors.Is(err, ablage.ErrNotFound):
			if err := r.manifests.Create(ctx, &row); err != nil {
				return err
			}
		default:
			return err
		}
		if tag == "" {
			return nil
		}
		t := tagRow{RepoID: m.RepoID, Name: tag, Digest: m.Digest, UpdatedAt: now}
		return r.tags.UpsertOn(ctx, &t, "repo_id", "name")
	})
}

// Manifest returns the manifest of a repository by digest.
func (s *Store) Manifest(ctx context.Context, repoID, digest string) (Manifest, error) {
	row, err := s.r.manifests.First(ctx, ablage.Query{Where: ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("digest", digest))})
	if err != nil {
		return Manifest{}, missing(err, errManifestNotFound)
	}
	return manifestOf(row), nil
}

// ManifestsByDigest returns the manifests of a repository among digests.
func (s *Store) ManifestsByDigest(ctx context.Context, repoID string, digests []string) ([]Manifest, error) {
	if len(digests) == 0 {
		return nil, nil
	}
	rows, err := s.r.manifests.Find(ctx, ablage.Query{Where: ablage.And(ablage.Eq("repo_id", repoID), ablage.In("digest", digests...))})
	if err != nil {
		return nil, err
	}
	out := make([]Manifest, len(rows))
	for i, r := range rows {
		out[i] = manifestOf(r)
	}
	return out, nil
}

// Manifests lists the manifests of a repository, without their content.
func (s *Store) Manifests(ctx context.Context, repoID string) ([]Manifest, error) {
	rows, err := s.r.manifests.Find(ctx, ablage.Query{Where: ablage.Eq("repo_id", repoID)})
	if err != nil {
		return nil, err
	}
	out := make([]Manifest, len(rows))
	for i, r := range rows {
		out[i] = manifestOf(r)
		out[i].Content = nil
	}
	return out, nil
}

// Referrers lists the manifests of a repository whose subject is digest.
func (s *Store) Referrers(ctx context.Context, repoID, digest string) ([]Manifest, error) {
	rows, err := s.r.manifests.Find(ctx, ablage.Query{Where: ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("subject", digest)),
		OrderBy: []ablage.Order{ablage.Asc("created_at")}})
	if err != nil {
		return nil, err
	}
	out := make([]Manifest, len(rows))
	for i, r := range rows {
		out[i] = manifestOf(r)
		out[i].Content = nil
	}
	return out, nil
}

// DeleteManifest removes a manifest and the tags pointing at it, and
// reports whether there was one.
func (s *Store) DeleteManifest(ctx context.Context, repoID, digest string) (bool, error) {
	deleted := false
	err := s.tx(ctx, func(r repos) error {
		n, err := r.manifests.DeleteWhere(ctx, ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("digest", digest)))
		if err != nil {
			return err
		}
		deleted = n > 0
		_, err = r.tags.DeleteWhere(ctx, ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("digest", digest)))
		return err
	})
	return deleted, err
}

// Tag returns a tag of a repository.
func (s *Store) Tag(ctx context.Context, repoID, name string) (Tag, error) {
	row, err := s.r.tags.First(ctx, ablage.Query{Where: ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("name", name))})
	if err != nil {
		return Tag{}, missing(err, errTagNotFound)
	}
	return Tag{Name: row.Name, Digest: row.Digest, UpdatedAt: row.UpdatedAt}, nil
}

// Tags lists the tags of a repository in lexical order after last, at most
// n (0: all).
func (s *Store) Tags(ctx context.Context, repoID, last string, n int) ([]Tag, error) {
	where := ablage.Eq("repo_id", repoID)
	if last != "" {
		where = ablage.And(where, ablage.Gt("name", last))
	}
	rows, err := s.r.tags.Find(ctx, ablage.Query{Where: where, OrderBy: []ablage.Order{ablage.Asc("name")}, Limit: n})
	if err != nil {
		return nil, err
	}
	out := make([]Tag, len(rows))
	for i, r := range rows {
		out[i] = Tag{Name: r.Name, Digest: r.Digest, UpdatedAt: r.UpdatedAt}
	}
	// The order of bytes, as the distribution spec asks, whatever the
	// database's collation.
	slices.SortFunc(out, func(a, b Tag) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		}
		return 0
	})
	return out, nil
}

// DeleteTag removes a tag and reports whether there was one.
func (s *Store) DeleteTag(ctx context.Context, repoID, name string) (bool, error) {
	n, err := s.r.tags.DeleteWhere(ctx, ablage.And(ablage.Eq("repo_id", repoID), ablage.Eq("name", name)))
	return n > 0, err
}

// CreateUpload starts an upload into a repository.
func (s *Store) CreateUpload(ctx context.Context, repoID string, hashState []byte) (Upload, error) {
	now := s.now()
	row := uploadRow{RepoID: repoID, HashState: hashState, Parts: []Part{}, CreatedAt: now, UpdatedAt: now}
	if err := s.r.uploads.Create(ctx, &row); err != nil {
		return Upload{}, err
	}
	return uploadOf(row), nil
}

// Upload returns an upload of a repository.
func (s *Store) Upload(ctx context.Context, repoID, id string) (Upload, error) {
	row, err := s.r.uploads.First(ctx, ablage.Query{Where: ablage.And(ablage.Eq("id", id), ablage.Eq("repo_id", repoID))})
	if err != nil {
		return Upload{}, missing(err, errUploadNotFound)
	}
	return uploadOf(row), nil
}

// SaveUpload stores the parts, size and hash state of an upload. It fails
// with ErrConflict if the upload changed since it was read (two chunks at
// once) and with ErrNotFound if it is gone.
func (s *Store) SaveUpload(ctx context.Context, u Upload) (Upload, error) {
	row := uploadRow{ID: u.ID, Version: u.Version, RepoID: u.RepoID, Parts: u.Parts, Size: u.Size, HashState: u.HashState,
		CreatedAt: u.CreatedAt, UpdatedAt: s.now()}
	if err := s.r.uploads.Replace(ctx, &row); err != nil {
		if errors.Is(err, ablage.ErrStale) {
			return Upload{}, conflictf("the upload was changed by another request at the same time")
		}
		return Upload{}, missing(err, errUploadNotFound)
	}
	return uploadOf(row), nil
}

// DeleteUpload removes an upload record (not its parts).
func (s *Store) DeleteUpload(ctx context.Context, id string) error {
	_, err := s.r.uploads.DeleteWhere(ctx, ablage.Eq("id", id))
	return err
}

// UploadsBefore lists the uploads last changed before t.
func (s *Store) UploadsBefore(ctx context.Context, t time.Time) ([]Upload, error) {
	rows, err := s.r.uploads.Find(ctx, ablage.Query{Where: ablage.Lt("updated_at", t)})
	if err != nil {
		return nil, err
	}
	out := make([]Upload, len(rows))
	for i, r := range rows {
		out[i] = uploadOf(r)
	}
	return out, nil
}
