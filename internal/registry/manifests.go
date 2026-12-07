package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

func logger() *slog.Logger { return slog.Default() }

// Media types.
const (
	mtOCIManifest    = "application/vnd.oci.image.manifest.v1+json"
	mtOCIIndex       = "application/vnd.oci.image.index.v1+json"
	mtDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	mtDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	mtOCIConfig      = "application/vnd.oci.image.config.v1+json"
	mtDockerConfig   = "application/vnd.docker.container.image.v1+json"
)

func isIndex(mt string) bool { return mt == mtOCIIndex || mt == mtDockerList }

type descriptor struct {
	MediaType    string            `json:"mediaType,omitempty"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	URLs         []string          `json:"urls,omitempty"`
	ArtifactType string            `json:"artifactType,omitempty"`
	Annotations  map[string]string `json:"annotations,omitempty"`
	Platform     *struct {
		Architecture string `json:"architecture"`
		OS           string `json:"os"`
	} `json:"platform,omitempty"`
}

type manifestDoc struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType"`
	Config        *descriptor       `json:"config"`
	Layers        []descriptor      `json:"layers"`
	Manifests     []descriptor      `json:"manifests"`
	Subject       *descriptor       `json:"subject"`
	Annotations   map[string]string `json:"annotations"`
}

func (h *Handler) serveManifest(w http.ResponseWriter, r *http.Request, rt route) {
	byDigest := validDigest(rt.ref)
	if !byDigest && !tagRe.MatchString(rt.ref) {
		h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "%q is neither a tag nor a digest", rt.ref))
		return
	}
	switch r.Method {
	case http.MethodPut:
		h.putManifest(w, r, rt, byDigest)
		return
	case http.MethodGet, http.MethodHead, http.MethodDelete:
	default:
		h.writeError(w, r, errf(http.StatusMethodNotAllowed, codeUnsupported, "method %s is not supported for manifests", r.Method))
		return
	}
	ctx := r.Context()
	repo, err := h.Store.Repository(ctx, rt.name)
	if err != nil {
		h.writeError(w, r, errf(http.StatusNotFound, codeManifestUnknown, "manifest %s not found in %s", rt.ref, rt.name))
		return
	}
	if r.Method == http.MethodDelete {
		var ok bool
		if byDigest {
			ok, err = h.Store.DeleteManifest(ctx, repo.ID, rt.ref)
		} else {
			ok, err = h.Store.DeleteTag(ctx, repo.ID, rt.ref)
		}
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		if !ok {
			h.writeError(w, r, errf(http.StatusNotFound, codeManifestUnknown, "manifest %s not found in %s", rt.ref, rt.name))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	digest := rt.ref
	if !byDigest {
		t, err := h.Store.Tag(ctx, repo.ID, rt.ref)
		if errors.Is(err, store.ErrNotFound) {
			h.writeError(w, r, errf(http.StatusNotFound, codeManifestUnknown, "tag %s not found in %s", rt.ref, rt.name))
			return
		}
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		digest = t.Digest
	}
	m, err := h.Store.Manifest(ctx, repo.ID, digest)
	if errors.Is(err, store.ErrNotFound) {
		h.writeError(w, r, errf(http.StatusNotFound, codeManifestUnknown, "manifest %s not found in %s", rt.ref, rt.name))
		return
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	hd := w.Header()
	mt := m.MediaType
	if mt == "" {
		mt = mtOCIManifest
	}
	hd.Set("Content-Type", mt)
	hd.Set("Docker-Content-Digest", m.Digest)
	hd.Set("ETag", `"`+m.Digest+`"`)
	hd.Set("Content-Length", strconv.Itoa(len(m.Content)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		w.Write(m.Content)
	}
}

func (h *Handler) putManifest(w http.ResponseWriter, r *http.Request, rt route, byDigest bool) {
	ctx := r.Context()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxManifestSize+1))
	if err != nil {
		h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "could not read the manifest"))
		return
	}
	if len(body) > maxManifestSize {
		h.writeError(w, r, errf(http.StatusRequestEntityTooLarge, codeSizeInvalid, "a manifest may have at most %d bytes", maxManifestSize))
		return
	}
	var doc manifestDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "the manifest is not valid JSON: %v", err))
		return
	}
	ct := r.Header.Get("Content-Type")
	if ct != "" {
		if mt, _, err := mime.ParseMediaType(ct); err == nil {
			ct = mt
		}
	}
	mt := doc.MediaType
	switch {
	case mt == "" && ct != "":
		mt = ct
	case mt != "" && ct != "" && ct != mt:
		h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "Content-Type %s does not match the manifest's mediaType %s", ct, mt))
		return
	}
	if mt == "" {
		if doc.Manifests != nil {
			mt = mtOCIIndex
		} else {
			mt = mtOCIManifest
		}
	}
	if doc.SchemaVersion != 2 {
		h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "only manifests of schema version 2 are supported"))
		return
	}

	algo := "sha256"
	if byDigest {
		algo, _, _ = strings.Cut(rt.ref, ":")
	}
	digest := digestOf(algo, body)
	if byDigest && digest != rt.ref {
		h.writeError(w, r, errf(http.StatusBadRequest, codeDigestInvalid, "the manifest has the digest %s, not %s", digest, rt.ref))
		return
	}
	repo, err := h.Store.EnsureRepository(ctx, rt.name)
	if err != nil {
		h.writeError(w, r, err)
		return
	}

	m := store.Manifest{RepoID: repo.ID, Digest: digest, MediaType: mt, ArtifactType: doc.ArtifactType,
		Size: int64(len(body)), Content: body, Annotations: doc.Annotations}
	if doc.Subject != nil {
		if !validDigest(doc.Subject.Digest) {
			h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "the subject has an invalid digest"))
			return
		}
		m.Subject = doc.Subject.Digest
	}
	if isIndex(mt) {
		for _, d := range doc.Manifests {
			if !validDigest(d.Digest) {
				h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "invalid digest %q in manifests", d.Digest))
				return
			}
			m.Children = append(m.Children, d.Digest)
		}
		children, err := h.Store.ManifestsByDigest(ctx, repo.ID, m.Children)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		have := map[string]store.Manifest{}
		for _, c := range children {
			have[c.Digest] = c
		}
		for _, d := range m.Children {
			if _, ok := have[d]; !ok {
				h.writeError(w, r, errf(http.StatusBadRequest, codeManifestBlobUnknown, "the index lists %s, which is not in %s: push it first", d, rt.name))
				return
			}
		}
		m.ImageCreated = indexCreated(doc.Manifests, have)
	} else {
		if doc.Config == nil {
			h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "the manifest has no config"))
			return
		}
		refs := []descriptor{*doc.Config}
		for _, l := range doc.Layers {
			if len(l.URLs) == 0 {
				refs = append(refs, l)
			}
		}
		for _, d := range refs {
			if !validDigest(d.Digest) {
				h.writeError(w, r, errf(http.StatusBadRequest, codeManifestInvalid, "invalid digest %q", d.Digest))
				return
			}
			if !slices.Contains(m.Blobs, d.Digest) {
				m.Blobs = append(m.Blobs, d.Digest)
			}
		}
		have, err := h.Store.RepoHasBlobs(ctx, repo.ID, m.Blobs)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		for _, d := range m.Blobs {
			if !have[d] {
				h.writeError(w, r, errf(http.StatusBadRequest, codeManifestBlobUnknown, "the manifest uses the blob %s, which is not in %s: push it first", d, rt.name))
				return
			}
		}
		if m.ArtifactType == "" {
			// As the referrers API asks: the config's type stands in.
			m.ArtifactType = doc.Config.MediaType
		}
		if doc.Config.MediaType == mtOCIConfig || doc.Config.MediaType == mtDockerConfig {
			m.ImageCreated = h.configCreated(r, doc.Config.Digest, doc.Config.Size)
		}
	}
	tag := ""
	if !byDigest {
		tag = rt.ref
	}
	if err := h.Store.PutManifest(ctx, m, tag); err != nil {
		h.writeError(w, r, err)
		return
	}
	hd := w.Header()
	hd.Set("Location", "/v2/"+rt.name+"/manifests/"+digest)
	hd.Set("Docker-Content-Digest", digest)
	if m.Subject != "" {
		hd.Set("OCI-Subject", m.Subject)
	}
	hd.Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}

// configCreated reads when an image was built from its configuration
// blob; nil if that is not known.
func (h *Handler) configCreated(r *http.Request, digest string, size int64) *time.Time {
	if size <= 0 || size > 1<<20 {
		return nil
	}
	b, err := h.Store.Blob(r.Context(), digest)
	if err != nil {
		return nil
	}
	rc, err := h.Blobs.Open(r.Context(), b.Parts, 0, -1)
	if err != nil {
		return nil
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	if err != nil {
		return nil
	}
	var cfg struct {
		Created string `json:"created"`
	}
	if json.Unmarshal(raw, &cfg) != nil || cfg.Created == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, cfg.Created)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

// indexCreated is the build time of an index: that of its linux/amd64
// image, or else of the first one listed (as docker-cleanup decided).
func indexCreated(list []descriptor, have map[string]store.Manifest) *time.Time {
	if len(list) == 0 {
		return nil
	}
	pick := list[0]
	for _, d := range list {
		if d.Platform != nil && d.Platform.OS == "linux" && d.Platform.Architecture == "amd64" {
			pick = d
			break
		}
	}
	return have[pick.Digest].ImageCreated
}

func (h *Handler) serveReferrers(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.writeError(w, r, errf(http.StatusMethodNotAllowed, codeUnsupported, "referrers are listed with GET"))
		return
	}
	if !validDigest(rt.ref) {
		h.writeError(w, r, errf(http.StatusBadRequest, codeDigestInvalid, "invalid digest %q", rt.ref))
		return
	}
	list := []descriptor{}
	filter := r.URL.Query().Get("artifactType")
	if repo, err := h.Store.Repository(r.Context(), rt.name); err == nil {
		refs, err := h.Store.Referrers(r.Context(), repo.ID, rt.ref)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		for _, m := range refs {
			at := m.ArtifactType
			if filter != "" && at != filter {
				continue
			}
			list = append(list, descriptor{MediaType: m.MediaType, Digest: m.Digest, Size: m.Size, ArtifactType: at, Annotations: m.Annotations})
		}
	}
	if filter != "" {
		w.Header().Set("OCI-Filters-Applied", "artifactType")
	}
	var buf bytes.Buffer
	json.NewEncoder(&buf).Encode(map[string]any{"schemaVersion": 2, "mediaType": mtOCIIndex, "manifests": list})
	w.Header().Set("Content-Type", mtOCIIndex)
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		w.Write(buf.Bytes())
	}
}
