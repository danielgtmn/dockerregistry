package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ownlabs-dev/dockerregistry/internal/store"
	"github.com/ownlabs-dev/dockerregistry/internal/store/storetest"
)

func TestRulesKeepTheirOrder(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		five := 5
		a, err := st.AddRule(ctx, store.Rule{Repositories: "team/**", Keep: &five, KeepTags: []string{"latest"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddRule(ctx, store.Rule{Repositories: "**"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddRule(ctx, store.Rule{}); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("a rule without a pattern: %v", err)
		}
		rules, err := st.Rules(ctx)
		if err != nil || len(rules) != 2 || rules[0].ID != a.ID || *rules[0].Keep != 5 || rules[1].Keep != nil || rules[0].KeepTags[0] != "latest" {
			t.Fatalf("rules %+v, %v", rules, err)
		}
		if err := st.DeleteRule(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteRule(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("delete twice: %v", err)
		}
	})
}

func TestUploadsDetectConcurrentChunks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		repo, err := st.EnsureRepository(ctx, "r")
		if err != nil {
			t.Fatal(err)
		}
		if again, err := st.EnsureRepository(ctx, "r"); err != nil || again.ID != repo.ID {
			t.Fatalf("second ensure: %+v %v", again, err)
		}
		u, err := st.CreateUpload(ctx, repo.ID, []byte("state"))
		if err != nil {
			t.Fatal(err)
		}
		a, b := u, u
		a.Parts = []store.Part{{Name: "parts/aa/a", Size: 3}}
		a.Size = 3
		if _, err := st.SaveUpload(ctx, a); err != nil {
			t.Fatal(err)
		}
		b.Parts = []store.Part{{Name: "parts/bb/b", Size: 4}}
		if _, err := st.SaveUpload(ctx, b); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("second chunk on an old state: %v", err)
		}
		got, err := st.Upload(ctx, repo.ID, u.ID)
		if err != nil || got.Size != 3 || len(got.Parts) != 1 || string(got.HashState) != "state" {
			t.Fatalf("upload %+v %v", got, err)
		}
		if _, err := st.Upload(ctx, "other-repo", u.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("upload through another repository: %v", err)
		}
	})
}

func TestBlobsAreSharedAndRemovedWhenUnused(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		r1, _ := st.EnsureRepository(ctx, "one")
		r2, _ := st.EnsureRepository(ctx, "two")
		b := store.Blob{Digest: "sha256:aa", Size: 3, Parts: []store.Part{{Name: "parts/aa/x", Size: 3}}}
		if existed, err := st.CommitBlob(ctx, r1.ID, b); err != nil || existed {
			t.Fatalf("first: %v %v", existed, err)
		}
		if existed, err := st.CommitBlob(ctx, r2.ID, b); err != nil || !existed {
			t.Fatalf("second: %v %v", existed, err)
		}
		if _, ok, err := st.DeleteBlobIfUnused(ctx, b.Digest); ok || err != nil {
			t.Fatalf("deleted while held: %v %v", ok, err)
		}
		st.UnlinkBlob(ctx, r1.ID, b.Digest)
		st.UnlinkBlob(ctx, r2.ID, b.Digest)
		gone, ok, err := st.DeleteBlobIfUnused(ctx, b.Digest)
		if !ok || err != nil || gone.Parts[0].Name != "parts/aa/x" {
			t.Fatalf("delete unused: %+v %v %v", gone, ok, err)
		}
		if ok, _ := st.DeleteRepositoryIfEmpty(ctx, r1.ID); !ok {
			t.Fatal("empty repository not removed")
		}
	})
}
