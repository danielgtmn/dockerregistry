package registry_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ownlabs-dev/depot/local"
	"github.com/ownlabs-dev/panzerschrank"

	"github.com/ownlabs-dev/dockerregistry/internal/access"
	"github.com/ownlabs-dev/dockerregistry/internal/blobs"
	"github.com/ownlabs-dev/dockerregistry/internal/registry"
	"github.com/ownlabs-dev/dockerregistry/internal/retention"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
	"github.com/ownlabs-dev/dockerregistry/internal/store/storetest"
)

const adminPW = "admin-password-1"

type env struct {
	t     *testing.T
	srv   *httptest.Server
	st    *store.Store
	acc   *access.Service
	bs    blobs.Store
	dir   string
	h     *registry.Handler
	user  string
	pass  string
	token string // bearer from /token, empty: Basic
}

func newEnv(t *testing.T, st *store.Store) *env {
	t.Helper()
	ctx := context.Background()
	box, err := panzerschrank.New(panzerschrank.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	acc, err := access.New(ctx, st, box)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acc.CreateUser(ctx, "admin", adminPW, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	d, err := local.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, acc: acc, bs: blobs.Store{D: d}, dir: dir, user: "admin", pass: adminPW}
	e.h = &registry.Handler{Store: st, Blobs: e.bs, Access: acc}
	mux := http.NewServeMux()
	mux.Handle("/v2/", e.h)
	mux.Handle("/token", e.h)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) do(method, path string, body []byte, hdr ...string) *http.Response {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, r)
	if err != nil {
		e.t.Fatal(err)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	switch {
	case e.token != "":
		req.Header.Set("Authorization", "Bearer "+e.token)
	case e.user != "":
		req.SetBasicAuth(e.user, e.pass)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { res.Body.Close() })
	return res
}

func readAll(t *testing.T, res *http.Response) []byte {
	t.Helper()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func want(t *testing.T, res *http.Response, status int) {
	t.Helper()
	if res.StatusCode != status {
		t.Fatalf("%s %s: status %d, want %d: %s", res.Request.Method, res.Request.URL.Path, res.StatusCode, status, readAll(t, res))
	}
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

// pushBlob uploads b in one request.
func (e *env) pushBlob(repo string, b []byte) string {
	e.t.Helper()
	d := digest(b)
	want(e.t, e.do("POST", "/v2/"+repo+"/blobs/uploads/?digest="+d, b, "Content-Type", "application/octet-stream"), http.StatusCreated)
	return d
}

// pushImage pushes a small image built at created and tags it.
func (e *env) pushImage(repo, tag string, created time.Time, layer string) string {
	e.t.Helper()
	cfg := []byte(fmt.Sprintf(`{"created":%q,"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`, created.Format(time.RFC3339)))
	cd := e.pushBlob(repo, cfg)
	ld := e.pushBlob(repo, []byte(layer))
	m := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":%d}]}`,
		cd, len(cfg), ld, len(layer))
	res := e.do("PUT", "/v2/"+repo+"/manifests/"+tag, []byte(m), "Content-Type", "application/vnd.oci.image.manifest.v1+json")
	want(e.t, res, http.StatusCreated)
	return res.Header.Get("Docker-Content-Digest")
}

// parseBearerChallenge is ported from docker-cleanup's
// src/registry/challenge.ts, which read the challenge of a registry.
func parseBearerChallenge(h string) map[string]string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(h), "Bearer ")
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`([a-zA-Z0-9_]+)\s*=\s*("([^"]*)"|([^\s,]+))`).FindAllStringSubmatch(rest, -1) {
		if m[3] != "" {
			out[m[1]] = m[3]
		} else {
			out[m[1]] = m[4]
		}
	}
	if out["realm"] == "" {
		return nil
	}
	return out
}

func TestParseBearerChallenge(t *testing.T) {
	// Ported from docker-cleanup test/challenge.test.ts.
	got := parseBearerChallenge(`Bearer realm="https://auth.example/token",service="registry.example",scope="repository:my/app:pull"`)
	if got["realm"] != "https://auth.example/token" || got["service"] != "registry.example" || got["scope"] != "repository:my/app:pull" {
		t.Fatalf("parsed %v", got)
	}
	if parseBearerChallenge(`Basic realm="x"`) != nil {
		t.Fatal("a Basic challenge must not parse")
	}
}

// TestDockerLogin follows what docker login and later pushes do: a 401
// with a bearer challenge, a token from the realm with the credentials,
// then requests with the token. It is the counterpart of docker-cleanup's
// "renews bearer token after 401".
func TestDockerLogin(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		e := newEnv(t, st)
		e.user = ""
		res := e.do("GET", "/v2/", nil)
		want(t, res, http.StatusUnauthorized)
		ch := parseBearerChallenge(res.Header.Get("WWW-Authenticate"))
		if ch == nil || ch["realm"] != e.srv.URL+"/token" {
			t.Fatalf("challenge %q", res.Header.Get("WWW-Authenticate"))
		}
		res = e.do("GET", "/v2/team/app/tags/list", nil)
		want(t, res, http.StatusUnauthorized)
		if ch := parseBearerChallenge(res.Header.Get("WWW-Authenticate")); ch["scope"] != "repository:team/app:pull" {
			t.Fatalf("scope in %q", res.Header.Get("WWW-Authenticate"))
		}

		token := func(user, pw string) (*http.Response, string) {
			req, _ := http.NewRequest("GET", ch["realm"]+"?service="+ch["service"]+"&scope=repository:team/app:pull,push", nil)
			req.SetBasicAuth(user, pw)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var body struct {
				Token string `json:"token"`
			}
			json.NewDecoder(res.Body).Decode(&body)
			return res, body.Token
		}
		if res, _ := token("admin", "wrong-password"); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong password: %d", res.StatusCode)
		}
		res, tok := token("ADMIN", adminPW)
		if res.StatusCode != http.StatusOK || tok == "" {
			t.Fatalf("token: %d", res.StatusCode)
		}
		e.token = tok
		want(t, e.do("GET", "/v2/", nil), http.StatusOK)
		e.token = tok[:len(tok)-2] + "xx"
		want(t, e.do("GET", "/v2/", nil), http.StatusUnauthorized)

		// An access token works as the password, and as a bearer token.
		nt, err := e.acc.CreateToken(context.Background(), "admin", "ci", store.RolePull, 0)
		if err != nil {
			t.Fatal(err)
		}
		if res, tok := token("admin", nt.Secret); res.StatusCode != http.StatusOK || tok == "" {
			t.Fatalf("token with an access token: %d", res.StatusCode)
		}
		if res, _ := token("someone-else", nt.Secret); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("an access token of another user: %d", res.StatusCode)
		}
		e.token = nt.Secret
		want(t, e.do("GET", "/v2/", nil), http.StatusOK)
		// The token has pull access only, although its user is an admin.
		want(t, e.do("POST", "/v2/team/app/blobs/uploads/", nil), http.StatusForbidden)

		e.token = ""
		e.user, e.pass = "admin", nt.Secret
		want(t, e.do("GET", "/v2/", nil), http.StatusOK)
	})
}

func TestTokenExpires(t *testing.T) {
	st, _ := store.New(memstoreNew())
	e := newEnv(t, st)
	nt, err := e.acc.CreateToken(context.Background(), "admin", "short", "", time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	e.pass = nt.Secret
	want(t, e.do("GET", "/v2/", nil), http.StatusUnauthorized)
}

func TestPermissions(t *testing.T) {
	st, _ := store.New(memstoreNew())
	e := newEnv(t, st)
	ctx := context.Background()
	e.pushImage("team/app", "v1", time.Now(), "layer")
	for _, u := range []struct{ name, role string }{{"reader", store.RolePull}, {"writer", store.RolePush}} {
		if _, err := e.acc.CreateUser(ctx, u.name, "password-of-"+u.name, u.role); err != nil {
			t.Fatal(err)
		}
	}
	e.user, e.pass = "reader", "password-of-reader"
	want(t, e.do("GET", "/v2/team/app/manifests/v1", nil), http.StatusOK)
	want(t, e.do("POST", "/v2/team/app/blobs/uploads/", nil), http.StatusForbidden)

	e.user, e.pass = "writer", "password-of-writer"
	want(t, e.do("POST", "/v2/team/app/blobs/uploads/", nil), http.StatusAccepted)
	want(t, e.do("DELETE", "/v2/team/app/manifests/v1", nil), http.StatusForbidden)

	// Pulling without signing in, when allowed; pushing still asks for
	// credentials.
	e.user = ""
	want(t, e.do("GET", "/v2/team/app/manifests/v1", nil), http.StatusUnauthorized)
	e.h.PublicPull = true
	want(t, e.do("GET", "/v2/team/app/manifests/v1", nil), http.StatusOK)
	want(t, e.do("POST", "/v2/team/app/blobs/uploads/", nil), http.StatusUnauthorized)

	e.user, e.pass = "admin", adminPW
	want(t, e.do("DELETE", "/v2/team/app/manifests/v1", nil), http.StatusAccepted)
	want(t, e.do("GET", "/v2/team/app/manifests/v1", nil), http.StatusNotFound)
	want(t, e.do("GET", "/v2/Team/App/tags/list", nil), http.StatusBadRequest)
}

// TestChunkedUpload uploads a blob in three chunks (three stored parts) and
// reads ranges that cross them.
func TestChunkedUpload(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		e := newEnv(t, st)
		content := bytes.Repeat([]byte("0123456789"), 1000)
		res := e.do("POST", "/v2/big/blobs/uploads/", nil)
		want(t, res, http.StatusAccepted)
		loc := res.Header.Get("Location")
		chunks := [][]byte{content[:3000], content[3000:7001], content[7001:]}
		off := 0
		for i, c := range chunks {
			res := e.do("PATCH", loc, c, "Content-Range", fmt.Sprintf("%d-%d", off, off+len(c)-1), "Content-Type", "application/octet-stream")
			want(t, res, http.StatusAccepted)
			off += len(c)
			if got := res.Header.Get("Range"); got != fmt.Sprintf("0-%d", off-1) {
				t.Fatalf("chunk %d: Range %q", i, got)
			}
			if i == 0 {
				// A chunk that does not continue the upload.
				res := e.do("PATCH", loc, []byte("x"), "Content-Range", "10-10")
				want(t, res, http.StatusRequestedRangeNotSatisfiable)
			}
		}
		res = e.do("GET", loc, nil)
		want(t, res, http.StatusNoContent)
		if res.Header.Get("Range") != fmt.Sprintf("0-%d", len(content)-1) {
			t.Fatalf("status Range %q", res.Header.Get("Range"))
		}
		want(t, e.do("PUT", loc+"?digest="+digest([]byte("other")), nil), http.StatusBadRequest)
		d := digest(content)
		want(t, e.do("PUT", loc+"?digest="+d, nil), http.StatusCreated)

		res = e.do("GET", "/v2/big/blobs/"+d, nil)
		want(t, res, http.StatusOK)
		if !bytes.Equal(readAll(t, res), content) {
			t.Fatal("content differs")
		}
		res = e.do("GET", "/v2/big/blobs/"+d, nil, "Range", "bytes=2990-7010")
		want(t, res, http.StatusPartialContent)
		if !bytes.Equal(readAll(t, res), content[2990:7011]) {
			t.Fatal("range differs")
		}
		res = e.do("GET", "/v2/big/blobs/"+d, nil, "Range", "bytes=-5")
		want(t, res, http.StatusPartialContent)
		if !bytes.Equal(readAll(t, res), content[len(content)-5:]) {
			t.Fatal("suffix range differs")
		}
		want(t, e.do("GET", "/v2/big/blobs/"+d, nil, "Range", "bytes=20000-"), http.StatusRequestedRangeNotSatisfiable)
		// Another repository does not see it until it is mounted.
		want(t, e.do("HEAD", "/v2/other/blobs/"+d, nil), http.StatusNotFound)
		want(t, e.do("POST", "/v2/other/blobs/uploads/?mount="+d+"&from=big", nil), http.StatusCreated)
		want(t, e.do("HEAD", "/v2/other/blobs/"+d, nil), http.StatusOK)
	})
}

func TestManifestsTagsAndCatalog(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		e := newEnv(t, st)
		d := e.pushImage("a/b", "v1", time.Now(), "l1")
		res := e.do("GET", "/v2/a/b/manifests/v1", nil, "Accept", "application/vnd.oci.image.manifest.v1+json")
		want(t, res, http.StatusOK)
		body := readAll(t, res)
		if digest(body) != d || res.Header.Get("Content-Type") != "application/vnd.oci.image.manifest.v1+json" {
			t.Fatalf("manifest %s, type %s", digest(body), res.Header.Get("Content-Type"))
		}
		want(t, e.do("HEAD", "/v2/a/b/manifests/"+d, nil), http.StatusOK)

		// A manifest using a blob the repository does not hold.
		bad := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + digest([]byte("nope")) + `","size":4},"layers":[]}`
		res = e.do("PUT", "/v2/a/b/manifests/bad", []byte(bad), "Content-Type", "application/vnd.oci.image.manifest.v1+json")
		want(t, res, http.StatusBadRequest)
		if !strings.Contains(string(readAll(t, res)), "MANIFEST_BLOB_UNKNOWN") {
			t.Fatal("want MANIFEST_BLOB_UNKNOWN")
		}

		for _, tag := range []string{"v2", "v3", "latest"} {
			want(t, e.do("PUT", "/v2/a/b/manifests/"+tag, body, "Content-Type", "application/vnd.oci.image.manifest.v1+json"), http.StatusCreated)
		}
		// Paging through the tags with Link, as docker-cleanup's client
		// paged through the catalog.
		var all []string
		path := "/v2/a/b/tags/list?n=2"
		for path != "" {
			res := e.do("GET", path, nil)
			want(t, res, http.StatusOK)
			var page struct{ Tags []string }
			json.Unmarshal(readAll(t, res), &page)
			all = append(all, page.Tags...)
			path = ""
			if m := regexp.MustCompile(`^<([^>]+)>; rel="next"$`).FindStringSubmatch(res.Header.Get("Link")); m != nil {
				path = m[1]
			}
		}
		if !slices.Equal(all, []string{"latest", "v1", "v2", "v3"}) {
			t.Fatalf("tags %v", all)
		}

		e.pushImage("c/d", "x", time.Now(), "l2")
		e.pushImage("e", "x", time.Now(), "l3")
		var repos []string
		path = "/v2/_catalog?n=1"
		for path != "" {
			res := e.do("GET", path, nil)
			want(t, res, http.StatusOK)
			var page struct{ Repositories []string }
			json.Unmarshal(readAll(t, res), &page)
			repos = append(repos, page.Repositories...)
			path = ""
			if m := regexp.MustCompile(`^<([^>]+)>; rel="next"$`).FindStringSubmatch(res.Header.Get("Link")); m != nil {
				path = m[1]
			}
		}
		if !slices.Equal(repos, []string{"a/b", "c/d", "e"}) {
			t.Fatalf("catalog %v", repos)
		}
		want(t, e.do("DELETE", "/v2/a/b/manifests/v3", nil), http.StatusAccepted)
		want(t, e.do("GET", "/v2/a/b/manifests/v3", nil), http.StatusNotFound)
		want(t, e.do("GET", "/v2/a/b/manifests/v2", nil), http.StatusOK)
	})
}

func countParts(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	filepath.WalkDir(filepath.Join(dir, "parts"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// TestRetentionAndGarbageCollection pushes tags built at different
// times, applies a rule (keep 2, always keep latest and release-*) and
// checks that old tags, their manifests and the blobs only they used are
// gone while the rest still pulls.
func TestRetentionAndGarbageCollection(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		e := newEnv(t, st)
		ctx := context.Background()
		base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		dOld := e.pushImage("team/app", "v1", base, "layer-1")
		e.pushImage("team/app", "v2", base.Add(24*time.Hour), "layer-2")
		e.pushImage("team/app", "v3", base.Add(48*time.Hour), "layer-3")
		e.pushImage("team/app", "v4", base.Add(72*time.Hour), "layer-4")
		e.pushImage("team/app", "release-0", base.Add(-time.Hour), "layer-r")
		// latest points at the oldest image: deleting v1 must keep it.
		want(t, e.do("PUT", "/v2/team/app/manifests/latest", readAll(t, e.do("GET", "/v2/team/app/manifests/"+dOld, nil)),
			"Content-Type", "application/vnd.oci.image.manifest.v1+json"), http.StatusCreated)
		e.pushImage("other/app", "only", base, "layer-o")
		before := countParts(t, e.dir)

		keep := 2
		if _, err := st.AddRule(ctx, store.Rule{Repositories: "team/**", Keep: &keep, KeepTags: []string{"latest", "release-*"}}); err != nil {
			t.Fatal(err)
		}
		later := func() time.Time { return time.Now().Add(2 * time.Hour) }

		rep, err := retention.Run(ctx, st, e.bs, retention.Options{DryRun: true, Now: later})
		if err != nil {
			t.Fatal(err)
		}
		if rep.TagsDeleted != 2 || countParts(t, e.dir) != before {
			t.Fatalf("dry run: %+v, parts %d of %d", rep, countParts(t, e.dir), before)
		}

		rep, err = retention.Run(ctx, st, e.bs, retention.Options{Now: later})
		if err != nil {
			t.Fatal(err)
		}
		res := e.do("GET", "/v2/team/app/tags/list", nil)
		var list struct{ Tags []string }
		json.Unmarshal(readAll(t, res), &list)
		if !slices.Equal(list.Tags, []string{"latest", "release-0", "v3", "v4"}) {
			t.Fatalf("tags after retention: %v (%+v)", list.Tags, rep)
		}
		// v2's manifest, config and layer are gone; v1 stays through latest.
		if rep.TagsDeleted != 2 || rep.ManifestsGone != 1 || rep.BlobsDeleted != 2 {
			t.Fatalf("report %+v", rep)
		}
		if got := countParts(t, e.dir); got != before-2 {
			t.Fatalf("parts %d, want %d", got, before-2)
		}
		for _, tag := range []string{"latest", "release-0", "v3", "v4"} {
			res := e.do("GET", "/v2/team/app/manifests/"+tag, nil)
			want(t, res, http.StatusOK)
			var m struct{ Layers []struct{ Digest string } }
			json.Unmarshal(readAll(t, res), &m)
			want(t, e.do("GET", "/v2/team/app/blobs/"+m.Layers[0].Digest, nil), http.StatusOK)
		}
		want(t, e.do("GET", "/v2/team/app/manifests/v2", nil), http.StatusNotFound)
		want(t, e.do("GET", "/v2/other/app/manifests/only", nil), http.StatusOK)

		// Nothing more to do on a second run.
		rep, err = retention.Run(ctx, st, e.bs, retention.Options{Now: later})
		if err != nil || rep.TagsDeleted != 0 || rep.BlobsDeleted != 0 {
			t.Fatalf("second run: %+v, %v", rep, err)
		}
	})
}

// TestGarbageCollectionGrace keeps what was pushed a moment ago, even
// without a tag, and removes unfinished uploads only when they are old.
func TestGarbageCollectionGrace(t *testing.T) {
	st, _ := store.New(memstoreNew())
	e := newEnv(t, st)
	ctx := context.Background()
	e.pushBlob("r", []byte("fresh blob"))
	res := e.do("POST", "/v2/r/blobs/uploads/", nil)
	e.do("PATCH", res.Header.Get("Location"), []byte("half"))
	rep, err := retention.CollectGarbage(ctx, st, e.bs, retention.Options{})
	if err != nil || rep.BlobsDeleted != 0 || rep.UploadsRemoved != 0 || countParts(t, e.dir) != 2 {
		t.Fatalf("now: %+v, %v, parts %d", rep, err, countParts(t, e.dir))
	}
	rep, err = retention.CollectGarbage(ctx, st, e.bs, retention.Options{Now: func() time.Time { return time.Now().Add(48 * time.Hour) }})
	if err != nil || rep.BlobsDeleted != 1 || rep.UploadsRemoved != 1 || countParts(t, e.dir) != 0 || rep.RepositoriesGone != 1 {
		t.Fatalf("later: %+v, %v, parts %d", rep, err, countParts(t, e.dir))
	}
}
