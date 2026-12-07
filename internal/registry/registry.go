// Package registry serves the OCI distribution API (/v2/), the protocol
// docker, podman, containerd, buildkit and ORAS speak, and /token, where
// Docker clients exchange the user name and password or access token of
// `docker login` for a short-lived bearer token.
//
// Metadata (repositories, manifests, tags, which blobs a repository holds,
// uploads in progress) lives in internal/store; the content of blobs in
// internal/blobs on a depot store. Who may do what is decided here from
// the identity internal/access returns: pull reads, push also writes,
// admin also deletes.
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ownlabs-dev/dockerregistry/internal/access"
	"github.com/ownlabs-dev/dockerregistry/internal/blobs"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// Handler serves /v2/ and /token.
type Handler struct {
	Store  *store.Store
	Blobs  blobs.Store
	Access *access.Service
	// PublicPull lets anyone pull without signing in.
	PublicPull bool
	// URL is the address the registry is reached at, such as
	// https://registry.example.com; empty takes it from each request.
	URL string
	// TrustedProxies may set X-Forwarded-For and X-Forwarded-Proto.
	TrustedProxies []netip.Prefix
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

const (
	// maxManifestSize is the largest manifest accepted, as in the
	// distribution spec's recommendation.
	maxManifestSize = 4 << 20
	// shortDeadline bounds requests without blob content; long ones get
	// longDeadline.
	shortDeadline = 5 * time.Minute
	longDeadline  = 12 * time.Hour
)

// Error codes of the distribution spec.
const (
	codeBlobUnknown         = "BLOB_UNKNOWN"
	codeBlobUploadInvalid   = "BLOB_UPLOAD_INVALID"
	codeBlobUploadUnknown   = "BLOB_UPLOAD_UNKNOWN"
	codeDigestInvalid       = "DIGEST_INVALID"
	codeManifestBlobUnknown = "MANIFEST_BLOB_UNKNOWN"
	codeManifestInvalid     = "MANIFEST_INVALID"
	codeManifestUnknown     = "MANIFEST_UNKNOWN"
	codeNameInvalid         = "NAME_INVALID"
	codeNameUnknown         = "NAME_UNKNOWN"
	codeSizeInvalid         = "SIZE_INVALID"
	codeUnauthorized        = "UNAUTHORIZED"
	codeDenied              = "DENIED"
	codeUnsupported         = "UNSUPPORTED"
	codeTooManyRequests     = "TOOMANYREQUESTS"
	codeRangeInvalid        = "RANGE_INVALID"
)

// apiError is an error answered in the format of the distribution spec.
type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.message }

func errf(status int, code, format string, args ...any) *apiError {
	return &apiError{status: status, code: code, message: fmt.Sprintf(format, args...)}
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var ae *apiError
	if !errors.As(err, &ae) {
		switch {
		case errors.Is(err, store.ErrNotFound):
			ae = errf(http.StatusNotFound, codeNameUnknown, "%s", err.Error())
		case errors.Is(err, store.ErrConflict):
			ae = errf(http.StatusConflict, codeBlobUploadInvalid, "%s", err.Error())
		case errors.Is(err, store.ErrInvalid):
			ae = errf(http.StatusBadRequest, codeManifestInvalid, "%s", err.Error())
		default:
			if r.Context().Err() == nil {
				slog.Error("registry request failed", "method", r.Method, "path", r.URL.Path, "err", err)
			}
			ae = errf(http.StatusInternalServerError, "UNKNOWN", "internal error; the server log has the details")
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(ae.status)
	if r.Method == http.MethodHead {
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"code": ae.code, "message": ae.message}}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// Repository names and tags as the distribution spec defines them.
var (
	nameRe = regexp.MustCompile(`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*$`)
	tagRe  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}$`)
)

// maxNameLength bounds repository names (as distribution does).
const maxNameLength = 255

// route is what a /v2/ path asks for.
type route struct {
	kind   string // base, catalog, tags, manifest, blob, uploads, upload, referrers
	name   string
	ref    string // tag or digest, upload id
	scoped bool
}

func parseRoute(path string) (route, bool) {
	rest, ok := strings.CutPrefix(path, "/v2/")
	if !ok {
		if path == "/v2" {
			return route{kind: "base"}, true
		}
		return route{}, false
	}
	if rest == "" {
		return route{kind: "base"}, true
	}
	if rest == "_catalog" {
		return route{kind: "catalog"}, true
	}
	rest = strings.TrimSuffix(rest, "/")
	segs := strings.Split(rest, "/")
	n := len(segs)
	at := func(i int) string {
		if i < 0 || i >= n {
			return ""
		}
		return segs[i]
	}
	name := func(k int) string { return strings.Join(segs[:max(n-k, 0)], "/") }
	switch {
	case n >= 3 && at(n-2) == "tags" && at(n-1) == "list":
		return route{kind: "tags", name: name(2), scoped: true}, true
	case n >= 3 && at(n-2) == "blobs" && at(n-1) == "uploads":
		return route{kind: "uploads", name: name(2), scoped: true}, true
	case n >= 4 && at(n-3) == "blobs" && at(n-2) == "uploads":
		return route{kind: "upload", name: name(3), ref: at(n - 1), scoped: true}, true
	case n >= 3 && at(n-2) == "blobs":
		return route{kind: "blob", name: name(2), ref: at(n - 1), scoped: true}, true
	case n >= 3 && at(n-2) == "manifests":
		return route{kind: "manifest", name: name(2), ref: at(n - 1), scoped: true}, true
	case n >= 3 && at(n-2) == "referrers":
		return route{kind: "referrers", name: name(2), ref: at(n - 1), scoped: true}, true
	}
	return route{}, false
}

// ServeHTTP serves /v2/ and /token.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path == "/token" {
		setDeadline(w, shortDeadline)
		h.serveToken(w, r)
		return
	}
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		h.writeError(w, r, errf(http.StatusNotFound, codeNameUnknown, "unknown address"))
		return
	}
	if rt.kind == "blob" || rt.kind == "uploads" || rt.kind == "upload" {
		setDeadline(w, longDeadline)
	} else {
		setDeadline(w, shortDeadline)
	}
	if rt.scoped && (len(rt.name) > maxNameLength || !nameRe.MatchString(rt.name)) {
		h.writeError(w, r, errf(http.StatusBadRequest, codeNameInvalid,
			"invalid repository name %q: lower-case letters and digits, separated by '.', '_', '-' or '/'", rt.name))
		return
	}

	need, actions := access.Pull, "pull"
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodDelete:
		need, actions = access.Admin, "delete"
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		need, actions = access.Push, "pull,push"
	default:
		h.writeError(w, r, errf(http.StatusMethodNotAllowed, codeUnsupported, "method %s is not supported here", r.Method))
		return
	}
	if rt.kind == "catalog" || rt.kind == "base" {
		need = access.Pull
	}
	id, err := h.identify(r)
	if err != nil {
		h.challenge(w, r, rt, actions, err)
		return
	}
	if id.Level < need {
		if id.Username == "" {
			// Anonymous (nobody, or pulling without signing in): ask
			// for credentials.
			h.challenge(w, r, rt, actions, nil)
			return
		}
		h.writeError(w, r, errf(http.StatusForbidden, codeDenied, "%s may not %s here", who(id), actions))
		return
	}
	switch rt.kind {
	case "base":
		writeJSON(w, http.StatusOK, struct{}{})
	case "catalog":
		h.serveCatalog(w, r)
	case "tags":
		h.serveTags(w, r, rt)
	case "manifest":
		h.serveManifest(w, r, rt)
	case "blob":
		h.serveBlob(w, r, rt)
	case "uploads":
		h.serveStartUpload(w, r, rt)
	case "upload":
		h.serveUpload(w, r, rt)
	case "referrers":
		h.serveReferrers(w, r, rt)
	}
}

func who(id access.Identity) string {
	if id.Username == "" {
		return "anonymous"
	}
	return id.Username
}

func setDeadline(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	now := time.Now()
	_ = rc.SetReadDeadline(now.Add(d))
	_ = rc.SetWriteDeadline(now.Add(d + time.Minute))
}

// identify returns who sent r: from a bearer token, HTTP Basic
// credentials, or nobody (Level None, or Pull with PublicPull).
func (h *Handler) identify(r *http.Request) (access.Identity, error) {
	authz := r.Header.Get("Authorization")
	scheme, cred, _ := strings.Cut(authz, " ")
	switch {
	case authz == "":
		if h.PublicPull {
			return access.Identity{Level: access.Pull}, nil
		}
		return access.Identity{}, nil
	case strings.EqualFold(scheme, "Bearer"):
		return h.Access.VerifyBearer(r.Context(), strings.TrimSpace(cred))
	case strings.EqualFold(scheme, "Basic"):
		user, pw, ok := r.BasicAuth()
		if !ok {
			return access.Identity{}, access.ErrUnauthenticated
		}
		return h.Access.Authenticate(r.Context(), user, pw, h.clientIP(r))
	}
	return access.Identity{}, access.ErrUnauthenticated
}

// challenge answers 401 with the bearer challenge Docker clients follow to
// /token (or 429 when throttled).
func (h *Handler) challenge(w http.ResponseWriter, r *http.Request, rt route, actions string, err error) {
	if errors.Is(err, access.ErrThrottled) {
		w.Header().Set("Retry-After", "300")
		h.writeError(w, r, errf(http.StatusTooManyRequests, codeTooManyRequests, "%s", err.Error()))
		return
	}
	if err != nil && !errors.Is(err, access.ErrUnauthenticated) {
		h.writeError(w, r, err)
		return
	}
	c := fmt.Sprintf(`Bearer realm="%s/token",service="%s"`, h.baseURL(r), h.service(r))
	if rt.scoped {
		c += fmt.Sprintf(`,scope="repository:%s:%s"`, rt.name, actions)
	} else if rt.kind == "catalog" {
		c += `,scope="registry:catalog:*"`
	}
	w.Header().Set("WWW-Authenticate", c)
	msg := "authentication required: sign in with docker login"
	if err != nil {
		msg = err.Error()
	}
	h.writeError(w, r, errf(http.StatusUnauthorized, codeUnauthorized, "%s", msg))
}

// hostRe is a host name or address with an optional port, as a Host header
// may carry it.
var hostRe = regexp.MustCompile(`^(\[[0-9a-fA-F:.]+\]|[A-Za-z0-9.-]+)(:[0-9]{1,5})?$`)

func (h *Handler) baseURL(r *http.Request) string {
	if h.URL != "" {
		return h.URL
	}
	scheme := "http"
	if h.isHTTPS(r) {
		scheme = "https"
	}
	host := r.Host
	if !hostRe.MatchString(host) {
		host = "localhost"
	}
	return scheme + "://" + host
}

func (h *Handler) service(r *http.Request) string {
	u := h.baseURL(r)
	_, host, _ := strings.Cut(u, "://")
	return host
}

func (h *Handler) trusted(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range h.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func peerAddr(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.Unmap().WithZone(""), true
}

// clientIP is the direct peer, or, when the peer is a trusted proxy, the
// right-most address in X-Forwarded-For that is not a trusted proxy.
func (h *Handler) clientIP(r *http.Request) string {
	peer, ok := peerAddr(r)
	if !ok {
		return r.RemoteAddr
	}
	if !h.trusted(peer) {
		return peer.String()
	}
	parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil {
			break
		}
		if !h.trusted(a) {
			return a.Unmap().String()
		}
	}
	return peer.String()
}

func (h *Handler) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	peer, ok := peerAddr(r)
	return ok && h.trusted(peer) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// paging reads n and last of a list request. n < 0 means no limit given.
func paging(r *http.Request) (n int, last string, err error) {
	n = -1
	if v := r.URL.Query().Get("n"); v != "" {
		n, err = strconv.Atoi(v)
		if err != nil || n < 0 {
			return 0, "", errf(http.StatusBadRequest, codeUnsupported, "n must be a number of 0 or more")
		}
		n = min(n, 10000)
	}
	return n, r.URL.Query().Get("last"), nil
}

func (h *Handler) serveCatalog(w http.ResponseWriter, r *http.Request) {
	n, last, err := paging(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	names := []string{}
	if n != 0 {
		repos, err := h.Store.Repositories(r.Context(), last, max(n, 0))
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		for _, rp := range repos {
			names = append(names, rp.Name)
		}
		if n > 0 && len(names) == n {
			w.Header().Set("Link", fmt.Sprintf(`</v2/_catalog?last=%s&n=%d>; rel="next"`, names[len(names)-1], n))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"repositories": names})
}

func (h *Handler) serveTags(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.writeError(w, r, errf(http.StatusMethodNotAllowed, codeUnsupported, "tags are listed with GET"))
		return
	}
	repo, err := h.Store.Repository(r.Context(), rt.name)
	if err != nil {
		h.writeError(w, r, errf(http.StatusNotFound, codeNameUnknown, "repository %s not found", rt.name))
		return
	}
	n, last, err := paging(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	names := []string{}
	if n != 0 {
		tags, err := h.Store.Tags(r.Context(), repo.ID, last, max(n, 0))
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		for _, t := range tags {
			names = append(names, t.Name)
		}
		if n > 0 && len(names) == n {
			w.Header().Set("Link", fmt.Sprintf(`</v2/%s/tags/list?last=%s&n=%d>; rel="next"`, rt.name, names[len(names)-1], n))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": rt.name, "tags": names})
}
