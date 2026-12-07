// Package blobs keeps the content of layers and image configurations in a
// depot store (github.com/ownlabs-dev/depot): a local directory, S3 or
// S3-compatible object storage, or an SFTP server.
//
// depot stores whole named blobs and can neither append to one nor copy or
// rename it. So every chunk of an upload is stored as a part of its own
// under a random name (parts/<2 characters>/<id>), and a finished blob is
// the list of its parts in order, recorded in the database
// (internal/store). Reading a blob reads its parts one after another, and a
// range only the parts it covers. Nothing is ever copied on the server
// side, so finishing an upload of any size is one database write.
package blobs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ownlabs-dev/depot"

	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// Prefix is where parts are stored. Stored format: never change it.
const Prefix = "parts/"

// Store reads and writes parts.
type Store struct {
	D depot.Store
}

// newName returns a fresh random part name.
func newName() string {
	id := strings.ToLower(rand.Text())
	return Prefix + id[:2] + "/" + id
}

// WritePart stores what r delivers as a new part. size is the exact
// length or depot.UnknownSize. A part is only recorded if it was stored
// completely; on error nothing is left behind.
func (s Store) WritePart(ctx context.Context, r io.Reader, size int64) (store.Part, error) {
	name := newName()
	cr := &countingReader{r: r}
	if err := s.D.Put(ctx, name, cr, size, &depot.PutOptions{ContentType: "application/octet-stream"}); err != nil {
		return store.Part{}, err
	}
	return store.Part{Name: name, Size: cr.n}, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// Delete removes parts. Missing parts are not an error.
func (s Store) Delete(ctx context.Context, parts []store.Part) error {
	names := make([]string, 0, len(parts))
	for _, p := range parts {
		names = append(names, p.Name)
	}
	if len(names) == 0 {
		return nil
	}
	return depot.DeleteMany(ctx, s.D, names)
}

// Open reads length bytes of the blob made of parts, from offset; a
// negative length reads to the end. Parts are opened one at a time, when
// the reader reaches them.
func (s Store) Open(ctx context.Context, parts []store.Part, offset, length int64) (io.ReadCloser, error) {
	if offset < 0 {
		return nil, errors.New("blobs: negative offset")
	}
	var total int64
	for _, p := range parts {
		total += p.Size
	}
	if length < 0 || offset+length > total {
		length = max(total-offset, 0)
	}
	return &multiReader{ctx: ctx, s: s, parts: parts, offset: offset, left: length}, nil
}

type multiReader struct {
	ctx    context.Context
	s      Store
	parts  []store.Part
	offset int64 // into the rest of parts
	left   int64
	cur    io.ReadCloser
}

func (m *multiReader) Read(p []byte) (int, error) {
	for {
		if m.left <= 0 {
			return 0, io.EOF
		}
		if m.cur == nil {
			if len(m.parts) == 0 {
				return 0, io.ErrUnexpectedEOF
			}
			part := m.parts[0]
			if m.offset >= part.Size {
				m.offset -= part.Size
				m.parts = m.parts[1:]
				continue
			}
			n := min(part.Size-m.offset, m.left)
			var (
				rc  io.ReadCloser
				err error
			)
			if m.offset == 0 && n == part.Size {
				rc, err = m.s.D.Get(m.ctx, part.Name)
			} else {
				rc, err = m.s.D.GetRange(m.ctx, part.Name, m.offset, n)
			}
			if err != nil {
				return 0, fmt.Errorf("blobs: read part: %w", err)
			}
			m.cur = &limitedCloser{Reader: io.LimitReader(rc, n), c: rc, want: n}
			m.offset = 0
			m.parts = m.parts[1:]
		}
		if int64(len(p)) > m.left {
			p = p[:m.left]
		}
		n, err := m.cur.Read(p)
		m.left -= int64(n)
		if err == io.EOF {
			m.cur.Close()
			m.cur = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

func (m *multiReader) Close() error {
	if m.cur != nil {
		return m.cur.Close()
	}
	return nil
}

// limitedCloser reads a part and fails if it ends early (a part shorter
// than recorded means the storage lost data).
type limitedCloser struct {
	io.Reader
	c    io.Closer
	want int64
	got  int64
}

func (l *limitedCloser) Read(p []byte) (int, error) {
	n, err := l.Reader.Read(p)
	l.got += int64(n)
	if err == io.EOF && l.got < l.want {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func (l *limitedCloser) Close() error { return l.c.Close() }

// RemoveTemp removes temporary files of interrupted writes older than age,
// where the storage leaves such files (a local directory, SFTP).
func (s Store) RemoveTemp(ctx context.Context, age time.Duration) (int, error) {
	if tc, ok := s.D.(depot.TempCleaner); ok {
		return tc.RemoveTemp(ctx, age)
	}
	return 0, nil
}
