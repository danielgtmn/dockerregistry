package blobs_test

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/ownlabs-dev/depot"
	"github.com/ownlabs-dev/depot/local"

	"github.com/ownlabs-dev/dockerregistry/internal/blobs"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

func TestPartsReadAsOneBlob(t *testing.T) {
	d, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := blobs.Store{D: d}
	ctx := context.Background()
	var all []byte
	var parts []store.Part
	for i, chunk := range []string{"hello ", "", "chunked ", "world"} {
		size := int64(len(chunk))
		if i == 2 {
			size = depot.UnknownSize
		}
		p, err := s.WritePart(ctx, bytes.NewReader([]byte(chunk)), size)
		if err != nil {
			t.Fatal(err)
		}
		if p.Size != int64(len(chunk)) {
			t.Fatalf("part %d: size %d", i, p.Size)
		}
		parts = append(parts, p)
		all = append(all, chunk...)
	}
	for _, c := range []struct{ off, n int64 }{{0, -1}, {0, 3}, {4, 6}, {6, 8}, {13, -1}, {18, 100}, {19, -1}, {30, 5}} {
		rc, err := s.Open(ctx, parts, c.off, c.n)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		end := int64(len(all))
		if c.n >= 0 && c.off+c.n < end {
			end = c.off + c.n
		}
		want := []byte{}
		if c.off < int64(len(all)) {
			want = all[c.off:end]
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%+v: got %q, want %q", c, got, want)
		}
	}
	// A part shorter than recorded is an error, not a short blob.
	broken := append([]store.Part{}, parts...)
	broken[0].Size += 5
	rc, _ := s.Open(ctx, broken, 0, -1)
	if _, err := io.ReadAll(rc); err == nil {
		t.Fatal("want an error for a part shorter than recorded")
	}
	if err := s.Delete(ctx, parts); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Stat(ctx, parts[0].Name); err == nil {
		t.Fatal("part still there")
	}
}
