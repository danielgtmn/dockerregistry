package registry

import (
	"errors"
	"net/http"
	"time"

	"github.com/ownlabs-dev/dockerregistry/internal/access"
)

// serveToken: GET /token with HTTP Basic credentials (what Docker clients
// do after a 401 with a bearer challenge), or POST /token with the form
// fields grant_type=password, username and password (the OAuth2 variant
// some clients use). Without credentials it gives an anonymous token,
// which can pull only when the registry allows that for everyone.
func (h *Handler) serveToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var user, secret string
	switch r.Method {
	case http.MethodGet:
		user, secret, _ = r.BasicAuth()
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
			return
		}
		switch r.PostForm.Get("grant_type") {
		case "password":
			user, secret = r.PostForm.Get("username"), r.PostForm.Get("password")
		default:
			// Refresh tokens are not issued: the client falls back to
			// its stored credentials.
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "invalid_request"})
		return
	}
	id := access.Identity{}
	if user != "" || secret != "" {
		var err error
		id, err = h.Access.Authenticate(r.Context(), user, secret, h.clientIP(r))
		switch {
		case errors.Is(err, access.ErrThrottled):
			w.Header().Set("Retry-After", "300")
			h.writeError(w, r, errf(http.StatusTooManyRequests, codeTooManyRequests, "%s", err.Error()))
			return
		case errors.Is(err, access.ErrUnauthenticated):
			w.Header().Set("WWW-Authenticate", `Basic realm="`+h.service(r)+`"`)
			h.writeError(w, r, errf(http.StatusUnauthorized, codeUnauthorized, "%s", err.Error()))
			return
		case err != nil:
			h.writeError(w, r, err)
			return
		}
	} else if h.PublicPull {
		id.Level = access.Pull
	}
	token, expires := h.Access.IssueBearer(id)
	now := h.now()
	writeJSON(w, http.StatusOK, map[string]any{
		"token":        token,
		"access_token": token,
		"expires_in":   int(expires.Sub(now) / time.Second),
		"issued_at":    now.UTC().Format(time.RFC3339),
	})
}
