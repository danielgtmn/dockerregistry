package registry

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/ownlabs-dev/depot"

	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// Digests: sha256 and sha512 in lower-case hex.
var digestRe = regexp.MustCompile(`^(sha256:[a-f0-9]{64}|sha512:[a-f0-9]{128})$`)

func validDigest(d string) bool { return digestRe.MatchString(d) }

func newHash(algo string) hash.Hash {
	if algo == "sha512" {
		return sha512.New()
	}
	return sha256.New()
}

func digestOf(algo string, b []byte) string {
	h := newHash(algo)
	h.Write(b)
	return algo + ":" + hex.EncodeToString(h.Sum(nil))
}

func blobLocation(name, digest string) string { return "/v2/" + name + "/blobs/" + digest }

func uploadLocation(name, id string) string { return "/v2/" + name + "/blobs/uploads/" + id }

func (h *Handler) serveBlob(w http.ResponseWriter, r *http.Request, rt route) {
	if !validDigest(rt.ref) {
		h.writeError(w, r, errf(http.StatusBadRequest, codeDigestInvalid, "invalid digest %q", rt.ref))
		return
	}
	ctx := r.Context()
	repo, err := h.Store.Repository(ctx, rt.name)
	if err != nil {
		h.writeError(w, r, errf(http.StatusNotFound, codeBlobUnknown, "blob %s not found in %s", rt.ref, rt.name))
		return
	}
	if r.Method == http.MethodDelete {
		ok, err := h.Store.UnlinkBlob(ctx, repo.ID, rt.ref)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		if !ok {
			h.writeError(w, r, errf(http.StatusNotFound, codeBlobUnknown, "blob %s not found in %s", rt.ref, rt.name))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.writeError(w, r, errf(http.StatusMethodNotAllowed, codeUnsupported, "blobs are read with GET and HEAD"))
		return
	}
	b, err := h.Store.RepoBlob(ctx, repo.ID, rt.ref)
	if errors.Is(err, store.ErrNotFound) {
		h.writeError(w, r, errf(http.StatusNotFound, codeBlobUnknown, "blob %s not found in %s", rt.ref, rt.name))
		return
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	hd := w.Header()
	hd.Set("Docker-Content-Digest", b.Digest)
	hd.Set("Content-Type", "application/octet-stream")
	hd.Set("Accept-Ranges", "bytes")
	hd.Set("ETag", `"`+b.Digest+`"`)
	hd.Set("Cache-Control", "max-age=31536000")
	offset, length, status := int64(0), b.Size, http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" && r.Method == http.MethodGet {
		start, end, ok := parseRange(rg, b.Size)
		if !ok {
			hd.Set("Content-Range", fmt.Sprintf("bytes */%d", b.Size))
			h.writeError(w, r, errf(http.StatusRequestedRangeNotSatisfiable, codeRangeInvalid, "the range %q is not in the blob of %d bytes", rg, b.Size))
			return
		}
		offset, length, status = start, end-start+1, http.StatusPartialContent
		hd.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, b.Size))
	}
	hd.Set("Content-Length", strconv.FormatInt(length, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(status)
		return
	}
	rc, err := h.Blobs.Open(ctx, b.Parts, offset, length)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	defer rc.Close()
	w.WriteHeader(status)
	if _, err := io.Copy(w, rc); err != nil && ctx.Err() == nil {
		// The status is sent already; the client sees a short body.
		h.logCopyError(r, err)
	}
}

// parseRange reads a single range "bytes=a-b", "bytes=a-" or "bytes=-n".
func parseRange(v string, size int64) (start, end int64, ok bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(v), "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	a, b, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	var err error
	switch {
	case a == "":
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		start, end = max(size-n, 0), size-1
	default:
		if start, err = strconv.ParseInt(a, 10, 64); err != nil || start < 0 {
			return 0, 0, false
		}
		end = size - 1
		if b != "" {
			if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
				return 0, 0, false
			}
			end = min(end, size-1)
		}
	}
	if start >= size {
		return 0, 0, false
	}
	return start, end, true
}

// serveStartUpload: POST /v2/<name>/blobs/uploads/, which starts an
// upload, takes a whole blob at once (?digest=) or mounts one from another
// repository (?mount=&from=).
func (h *Handler) serveStartUpload(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodPost {
		h.writeError(w, r, errf(http.StatusMethodNotAllowed, codeUnsupported, "uploads are started with POST"))
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	repo, err := h.Store.EnsureRepository(ctx, rt.name)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if mount := q.Get("mount"); mount != "" && validDigest(mount) {
		if from := q.Get("from"); from != "" && nameRe.MatchString(from) {
			if src, err := h.Store.Repository(ctx, from); err == nil {
				if _, err := h.Store.RepoBlob(ctx, src.ID, mount); err == nil {
					if _, err := h.Store.MountBlob(ctx, repo.ID, mount); err != nil {
						h.writeError(w, r, err)
						return
					}
					w.Header().Set("Location", blobLocation(rt.name, mount))
					w.Header().Set("Docker-Content-Digest", mount)
					w.WriteHeader(http.StatusCreated)
					return
				}
			}
		}
		// Not there to mount: start a normal upload, as the spec says.
	}
	if digest := q.Get("digest"); digest != "" {
		if !validDigest(digest) {
			h.writeError(w, r, errf(http.StatusBadRequest, codeDigestInvalid, "invalid digest %q", digest))
			return
		}
		h.putWhole(w, r, rt, repo.ID, digest)
		return
	}
	state, _ := sha256.New().(encoding.BinaryMarshaler).MarshalBinary()
	u, err := h.Store.CreateUpload(ctx, repo.ID, state)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.uploadHeaders(w, rt.name, u)
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) uploadHeaders(w http.ResponseWriter, name string, u store.Upload) {
	w.Header().Set("Location", uploadLocation(name, u.ID))
	w.Header().Set("Docker-Upload-UUID", u.ID)
	end := u.Size - 1
	if end < 0 {
		end = 0
	}
	w.Header().Set("Range", fmt.Sprintf("0-%d", end))
	w.Header().Set("Content-Length", "0")
}

// putWhole stores the body of r as the blob digest in one go.
func (h *Handler) putWhole(w http.ResponseWriter, r *http.Request, rt route, repoID, digest string) {
	ctx := r.Context()
	algo, _, _ := strings.Cut(digest, ":")
	hs := newHash(algo)
	size := r.ContentLength
	if size < 0 {
		size = depot.UnknownSize
	}
	var parts []store.Part
	if r.ContentLength != 0 {
		p, err := h.Blobs.WritePart(ctx, io.TeeReader(r.Body, hs), size)
		if err != nil {
			h.writeError(w, r, uploadErr(err))
			return
		}
		parts = []store.Part{p}
	}
	got := algo + ":" + hex.EncodeToString(hs.Sum(nil))
	if got != digest {
		h.dropParts(r, parts)
		h.writeError(w, r, errf(http.StatusBadRequest, codeDigestInvalid, "the content has the digest %s, not %s", got, digest))
		return
	}
	h.commit(w, r, rt, repoID, digest, parts)
}

func (h *Handler) commit(w http.ResponseWriter, r *http.Request, rt route, repoID, digest string, parts []store.Part) {
	var size int64
	for _, p := range parts {
		size += p.Size
	}
	existed, err := h.Store.CommitBlob(r.Context(), repoID, store.Blob{Digest: digest, Size: size, Parts: parts})
	if err != nil {
		h.dropParts(r, parts)
		h.writeError(w, r, err)
		return
	}
	if existed {
		// The same content is stored already.
		h.dropParts(r, parts)
	}
	w.Header().Set("Location", blobLocation(rt.name, digest))
	w.Header().Set("Docker-Content-Digest", digest)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}

// uploadErr turns an error of writing a part into an answer: a body that
// does not match its Content-Length is the client's mistake.
func uploadErr(err error) error {
	if errors.Is(err, depot.ErrSize) {
		return errf(http.StatusBadRequest, codeSizeInvalid, "the body does not have the length given in Content-Length")
	}
	return err
}

func (h *Handler) dropParts(r *http.Request, parts []store.Part) {
	if len(parts) == 0 {
		return
	}
	if err := h.Blobs.Delete(r.Context(), parts); err != nil {
		h.logCopyError(r, fmt.Errorf("remove unused parts (garbage collection removes them later): %w", err))
	}
}

func (h *Handler) logCopyError(r *http.Request, err error) {
	logger().Warn("registry transfer failed", "method", r.Method, "path", r.URL.Path, "err", err)
}

// serveUpload: GET (status), PATCH (a chunk), PUT (the last chunk and the
// digest) and DELETE (cancel) of /v2/<name>/blobs/uploads/<id>.
func (h *Handler) serveUpload(w http.ResponseWriter, r *http.Request, rt route) {
	ctx := r.Context()
	repo, err := h.Store.Repository(ctx, rt.name)
	if err != nil {
		h.writeError(w, r, errf(http.StatusNotFound, codeBlobUploadUnknown, "upload %s not found", rt.ref))
		return
	}
	u, err := h.Store.Upload(ctx, repo.ID, rt.ref)
	if errors.Is(err, store.ErrNotFound) {
		h.writeError(w, r, errf(http.StatusNotFound, codeBlobUploadUnknown, "upload %s not found", rt.ref))
		return
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.uploadHeaders(w, rt.name, u)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		if err := h.Store.DeleteUpload(ctx, u.ID); err != nil {
			h.writeError(w, r, err)
			return
		}
		h.dropParts(r, u.Parts)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPatch:
		u, err := h.appendChunk(r, u, true)
		if err != nil {
			h.rangeError(w, r, rt, u, err)
			return
		}
		h.uploadHeaders(w, rt.name, u)
		w.WriteHeader(http.StatusAccepted)
	case http.MethodPut:
		digest := r.URL.Query().Get("digest")
		if !validDigest(digest) {
			h.writeError(w, r, errf(http.StatusBadRequest, codeDigestInvalid, "finish an upload with ?digest= and the digest of the whole blob"))
			return
		}
		if r.ContentLength != 0 {
			if u, err = h.appendChunk(r, u, false); err != nil {
				h.rangeError(w, r, rt, u, err)
				return
			}
		}
		got, err := h.uploadDigest(r, u, digest)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		if got != digest {
			h.writeError(w, r, errf(http.StatusBadRequest, codeDigestInvalid, "the content has the digest %s, not %s", got, digest))
			return
		}
		if err := h.Store.DeleteUpload(ctx, u.ID); err != nil {
			h.writeError(w, r, err)
			return
		}
		h.commit(w, r, rt, repo.ID, digest, u.Parts)
	default:
		h.writeError(w, r, errf(http.StatusMethodNotAllowed, codeUnsupported, "method %s is not supported for uploads", r.Method))
	}
}

// errRange: a chunk does not start where the upload ends.
var errRange = errors.New("range")

func (h *Handler) rangeError(w http.ResponseWriter, r *http.Request, rt route, u store.Upload, err error) {
	if errors.Is(err, errRange) || errors.Is(err, store.ErrConflict) {
		h.uploadHeaders(w, rt.name, u)
		w.Header().Del("Content-Length")
		h.writeError(w, r, errf(http.StatusRequestedRangeNotSatisfiable, codeBlobUploadInvalid,
			"the chunk must start at byte %d, where the upload ends", u.Size))
		return
	}
	h.writeError(w, r, err)
}

// appendChunk stores the body of r as the next part of u and saves u. With
// a Content-Range, the chunk must start where the upload ends.
func (h *Handler) appendChunk(r *http.Request, u store.Upload, patch bool) (store.Upload, error) {
	ctx := r.Context()
	if cr := r.Header.Get("Content-Range"); cr != "" {
		cr = strings.TrimPrefix(cr, "bytes ")
		cr, _, _ = strings.Cut(cr, "/")
		a, b, ok := strings.Cut(cr, "-")
		start, err1 := strconv.ParseInt(a, 10, 64)
		end, err2 := strconv.ParseInt(b, 10, 64)
		if !ok || err1 != nil || err2 != nil || end < start {
			return u, errf(http.StatusBadRequest, codeBlobUploadInvalid, "invalid Content-Range %q", r.Header.Get("Content-Range"))
		}
		if start != u.Size {
			return u, errRange
		}
		if r.ContentLength >= 0 && r.ContentLength != end-start+1 {
			return u, errf(http.StatusBadRequest, codeSizeInvalid, "Content-Range and Content-Length do not agree")
		}
	}
	if r.ContentLength == 0 {
		return u, nil
	}
	hs := sha256.New()
	if err := hs.(encoding.BinaryUnmarshaler).UnmarshalBinary(u.HashState); err != nil {
		return u, fmt.Errorf("upload %s: hash state: %w", u.ID, err)
	}
	size := r.ContentLength
	if size < 0 {
		size = depot.UnknownSize
	}
	p, err := h.Blobs.WritePart(ctx, io.TeeReader(r.Body, hs), size)
	if err != nil {
		return u, uploadErr(err)
	}
	if p.Size == 0 {
		h.dropParts(r, []store.Part{p})
		return u, nil
	}
	state, err := hs.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		h.dropParts(r, []store.Part{p})
		return u, err
	}
	next := u
	next.Parts = append(append([]store.Part{}, u.Parts...), p)
	next.Size += p.Size
	next.HashState = state
	saved, err := h.Store.SaveUpload(ctx, next)
	if err != nil {
		h.dropParts(r, []store.Part{p})
		if cur, gerr := h.Store.Upload(ctx, u.RepoID, u.ID); gerr == nil {
			u = cur
		}
		return u, err
	}
	return saved, nil
}

// uploadDigest returns the digest of everything uploaded, in the
// algorithm of want: from the saved hash state for sha256, by reading the
// parts again for sha512.
func (h *Handler) uploadDigest(r *http.Request, u store.Upload, want string) (string, error) {
	algo, _, _ := strings.Cut(want, ":")
	if algo == "sha256" {
		hs := sha256.New()
		if err := hs.(encoding.BinaryUnmarshaler).UnmarshalBinary(u.HashState); err != nil {
			return "", err
		}
		return "sha256:" + hex.EncodeToString(hs.Sum(nil)), nil
	}
	rc, err := h.Blobs.Open(r.Context(), u.Parts, 0, -1)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	hs := newHash(algo)
	if _, err := io.Copy(hs, rc); err != nil {
		return "", err
	}
	return algo + ":" + hex.EncodeToString(hs.Sum(nil)), nil
}
