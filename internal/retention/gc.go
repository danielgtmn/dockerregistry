package retention

import (
	"context"
	"fmt"
	"time"

	"github.com/ownlabs-dev/dockerregistry/internal/blobs"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// CollectGarbage removes what nobody needs any more:
//
//  1. uploads not continued for UploadAge, with their parts;
//  2. per repository, manifests that no tag reaches: a manifest stays if a
//     tag points at it, an index that stays lists it, or its subject stays
//     (signatures and other referrers live as long as what they refer
//     to); manifests younger than Grace stay too (pushed by digest a
//     moment ago, before their index or tag);
//  3. per repository, blobs that no remaining manifest uses and that came
//     in longer than Grace ago;
//  4. blobs no repository holds any more, created longer than Grace ago,
//     with their stored parts;
//  5. repositories left empty, and temporary files of interrupted writes.
//
// With DryRun it only counts.
func CollectGarbage(ctx context.Context, st *store.Store, bs blobs.Store, o Options) (Report, error) {
	o.defaults()
	var rep Report
	now := o.Now()
	log := o.Logger

	uploads, err := st.UploadsBefore(ctx, now.Add(-o.UploadAge))
	if err != nil {
		return rep, err
	}
	for _, u := range uploads {
		rep.UploadsRemoved++
		if o.DryRun {
			continue
		}
		if err := st.DeleteUpload(ctx, u.ID); err != nil {
			return rep, err
		}
		if err := bs.Delete(ctx, u.Parts); err != nil {
			return rep, fmt.Errorf("remove parts of an unfinished upload: %w", err)
		}
	}

	repos, err := st.Repositories(ctx, "", 0)
	if err != nil {
		return rep, err
	}
	cutoff := now.Add(-o.Grace)
	for _, repo := range repos {
		manifests, err := st.Manifests(ctx, repo.ID)
		if err != nil {
			return rep, err
		}
		tags, err := st.Tags(ctx, repo.ID, "", 0)
		if err != nil {
			return rep, err
		}
		keep := reachable(manifests, tags, cutoff)
		used := map[string]bool{}
		for _, m := range manifests {
			if !keep[m.Digest] {
				rep.ManifestsGone++
				log.Info("removing manifest without tags", "repository", repo.Name, "digest", m.Digest, "dry_run", o.DryRun)
				if !o.DryRun {
					if _, err := st.DeleteManifest(ctx, repo.ID, m.Digest); err != nil {
						return rep, err
					}
				}
				continue
			}
			for _, b := range m.Blobs {
				used[b] = true
			}
		}
		links, err := st.RepoBlobs(ctx, repo.ID)
		if err != nil {
			return rep, err
		}
		for _, l := range links {
			if used[l.Digest] || !l.CreatedAt.Before(cutoff) {
				continue
			}
			rep.BlobsUnlinked++
			if !o.DryRun {
				if _, err := st.UnlinkBlob(ctx, repo.ID, l.Digest); err != nil {
					return rep, err
				}
			}
		}
	}

	if o.DryRun {
		// What would go if the unlinking above had happened.
		return rep, nil
	}
	old, err := st.BlobsBefore(ctx, cutoff)
	if err != nil {
		return rep, err
	}
	for _, b := range old {
		gone, ok, err := st.DeleteBlobIfUnused(ctx, b.Digest)
		if err != nil {
			return rep, err
		}
		if !ok {
			continue
		}
		if err := bs.Delete(ctx, gone.Parts); err != nil {
			return rep, fmt.Errorf("remove the content of blob %s: %w", gone.Digest, err)
		}
		rep.BlobsDeleted++
		rep.BytesFreed += gone.Size
		log.Info("removed unused blob", "digest", gone.Digest, "size", gone.Size)
	}
	for _, repo := range repos {
		ok, err := st.DeleteRepositoryIfEmpty(ctx, repo.ID)
		if err != nil {
			return rep, err
		}
		if ok {
			rep.RepositoriesGone++
			log.Info("removed empty repository", "repository", repo.Name)
		}
	}
	if n, err := bs.RemoveTemp(ctx, o.UploadAge); err != nil {
		log.Warn("could not remove temporary files of interrupted writes", "err", err)
	} else if n > 0 {
		log.Info("removed temporary files of interrupted writes", "count", n)
	}
	return rep, nil
}

// reachable returns the digests of the manifests that stay: tagged ones,
// those younger than cutoff, and everything they list or that refers to
// them, transitively.
func reachable(manifests []store.Manifest, tags []store.Tag, cutoff time.Time) map[string]bool {
	byDigest := map[string]store.Manifest{}
	referrers := map[string][]string{}
	for _, m := range manifests {
		byDigest[m.Digest] = m
		if m.Subject != "" {
			referrers[m.Subject] = append(referrers[m.Subject], m.Digest)
		}
	}
	keep := map[string]bool{}
	var queue []string
	add := func(d string) {
		if _, ok := byDigest[d]; ok && !keep[d] {
			keep[d] = true
			queue = append(queue, d)
		}
	}
	for _, t := range tags {
		add(t.Digest)
	}
	for _, m := range manifests {
		if !m.CreatedAt.Before(cutoff) {
			add(m.Digest)
		}
	}
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		for _, c := range byDigest[d].Children {
			add(c)
		}
		for _, r := range referrers[d] {
			add(r)
		}
	}
	return keep
}
