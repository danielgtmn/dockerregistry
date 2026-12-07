package retention

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/ownlabs-dev/dockerregistry/internal/blobs"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// Options of a run.
type Options struct {
	// DryRun only reports what would be deleted.
	DryRun bool
	// Fallback applies to repositories no stored rule matches (set from
	// the -retention-* flags); nil leaves them alone.
	Fallback *store.Rule
	// Grace protects blobs, uploads and manifests without tags younger
	// than this from garbage collection, so a push in progress is never
	// cut short. Zero is the default of 1 hour.
	Grace time.Duration
	// UploadAge is how long an unfinished upload is kept after its last
	// chunk. Default 24 hours.
	UploadAge time.Duration
	// Logger; nil is slog.Default().
	Logger *slog.Logger
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (o *Options) defaults() {
	if o.Grace <= 0 {
		o.Grace = time.Hour
	}
	if o.UploadAge <= 0 {
		o.UploadAge = 24 * time.Hour
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
}

// Report says what a run did (or, in a dry run, would do).
type Report struct {
	Repositories     int
	TagsDeleted      int
	ManifestsGone    int
	BlobsUnlinked    int
	BlobsDeleted     int
	BytesFreed       int64
	UploadsRemoved   int
	RepositoriesGone int
}

func (r Report) String() string {
	return fmt.Sprintf("%d repositories checked, %d tags, %d manifests and %d blobs (%d bytes) removed, %d unfinished uploads removed",
		r.Repositories, r.TagsDeleted, r.ManifestsGone, r.BlobsDeleted, r.BytesFreed, r.UploadsRemoved)
}

// ruleFor returns the first rule matching the repository, else fallback.
func ruleFor(rules []store.Rule, fallback *store.Rule, repo string) *store.Rule {
	for i := range rules {
		if MatchesAnyPattern(repo, []string{rules[i].Repositories}) {
			return &rules[i]
		}
	}
	if fallback != nil && MatchesAnyPattern(repo, []string{fallback.Repositories}) {
		return fallback
	}
	return nil
}

// Run applies the retention rules to every repository and then collects
// garbage.
func Run(ctx context.Context, st *store.Store, bs blobs.Store, o Options) (Report, error) {
	o.defaults()
	var rep Report
	rules, err := st.Rules(ctx)
	if err != nil {
		return rep, err
	}
	repos, err := st.Repositories(ctx, "", 0)
	if err != nil {
		return rep, err
	}
	for _, repo := range repos {
		rep.Repositories++
		rule := ruleFor(rules, o.Fallback, repo.Name)
		if rule == nil || rule.Keep == nil {
			o.Logger.Debug("no retention rule; keeping every tag", "repository", repo.Name)
			continue
		}
		n, err := pruneRepository(ctx, st, repo, *rule, o)
		rep.TagsDeleted += n
		if err != nil {
			return rep, fmt.Errorf("%s: %w", repo.Name, err)
		}
	}
	gc, err := CollectGarbage(ctx, st, bs, o)
	gc.Repositories, gc.TagsDeleted = rep.Repositories, rep.TagsDeleted
	return gc, err
}

func pruneRepository(ctx context.Context, st *store.Store, repo store.Repository, rule store.Rule, o Options) (int, error) {
	tags, err := st.Tags(ctx, repo.ID, "", 0)
	if err != nil || len(tags) == 0 {
		return 0, err
	}
	var digests []string
	for _, t := range tags {
		digests = append(digests, t.Digest)
	}
	manifests, err := st.ManifestsByDigest(ctx, repo.ID, digests)
	if err != nil {
		return 0, err
	}
	created := map[string]*time.Time{}
	found := map[string]bool{}
	for _, m := range manifests {
		created[m.Digest], found[m.Digest] = m.ImageCreated, true
	}
	decisions := make([]TagDecision, 0, len(tags))
	for _, t := range tags {
		d := TagDecision{Tag: t.Name, Digest: t.Digest, CreatedAt: created[t.Digest],
			Protected: MatchesAnyPattern(t.Name, rule.KeepTags)}
		if !found[t.Digest] {
			o.Logger.Warn("tag points at a missing manifest; keeping it", "repository", repo.Name, "tag", t.Name)
			d.Protected = true
		}
		decisions = append(decisions, d)
	}
	prune := SelectTagsToPrune(decisions, *rule.Keep)
	eligible := 0
	for _, d := range decisions {
		if !d.Protected {
			eligible++
		}
	}
	o.Logger.Info("retention", "repository", repo.Name, "tags", len(tags), "eligible", eligible,
		"keep", min(*rule.Keep, eligible), "delete", len(prune), "dry_run", o.DryRun)
	deleted := 0
	for _, d := range prune {
		if o.DryRun {
			o.Logger.Info("would delete tag", "repository", repo.Name, "tag", d.Tag, "digest", d.Digest)
			deleted++
			continue
		}
		// Only the tag goes: another tag may point at the same manifest
		// (docker-cleanup deleted the manifest, and with it every such
		// tag). A manifest left without tags goes in garbage collection.
		ok, err := st.DeleteTag(ctx, repo.ID, d.Tag)
		if err != nil {
			return deleted, err
		}
		if ok {
			deleted++
			o.Logger.Info("deleted tag", "repository", repo.Name, "tag", d.Tag, "digest", d.Digest)
		}
	}
	return deleted, nil
}
