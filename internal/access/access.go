// Package access decides who someone is and what they may do: users and
// their passwords through sesam (github.com/ownlabs-dev/sesam), access
// tokens of the registry's own, and the short-lived bearer tokens Docker
// clients fetch from /token after `docker login`.
//
// sesam keeps users, password hashes and attempt counters in its auth_*
// tables next to the registry's own data. Its HTTP handler and sessions are
// not used: the registry protocol has no cookies, and every request either
// carries a bearer token (signed here with a key sealed by panzerschrank)
// or HTTP Basic credentials (a password or an access token).
package access

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ownlabs-dev/panzerschrank"
	"github.com/ownlabs-dev/sesam/v2"
	"github.com/ownlabs-dev/sesam/v2/plugins/password"

	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// TokenPrefix starts every access token. Stored format: never change it.
const TokenPrefix = "dkr_"

// signingKeyName is the name of the sealed key that signs bearer tokens,
// and with the prefix the purpose it is sealed for. Stored format.
const signingKeyName = "bearer-signing-key"

// BearerTTL is how long a bearer token from /token works.
const BearerTTL = 15 * time.Minute

// credentialCacheTTL is how long a checked password is remembered, so a
// client that sends HTTP Basic credentials with every request does not
// pay for a password hash each time. Only a hash of the credentials is
// kept, in memory.
const credentialCacheTTL = 2 * time.Minute

// Attempt limits for wrong credentials per client address.
const (
	maxFailuresPerClient = 30
	failureWindow        = 15 * time.Minute
)

// Password length in characters.
const (
	MinPasswordLen = 10
	MaxPasswordLen = 200
)

// Errors.
var (
	// ErrUnauthenticated: the credentials are wrong or missing.
	ErrUnauthenticated = errors.New("the user name, password or token is wrong")
	// ErrThrottled: too many wrong attempts from this client or for this
	// user.
	ErrThrottled = errors.New("too many failed sign-in attempts; wait a few minutes and try again")
)

// Level orders what someone may do: each level includes the ones below.
type Level int

// Levels.
const (
	None Level = iota
	Pull
	Push
	Admin
)

// LevelOf returns the level of a role or token access.
func LevelOf(role string) Level {
	switch role {
	case store.RolePull:
		return Pull
	case store.RolePush:
		return Push
	case store.RoleAdmin:
		return Admin
	}
	return None
}

func (l Level) String() string {
	switch l {
	case Pull:
		return store.RolePull
	case Push:
		return store.RolePush
	case Admin:
		return store.RoleAdmin
	}
	return "none"
}

// Identity is who sent a request and what they may do.
type Identity struct {
	UserID   string
	Username string
	Level    Level
}

// Service checks credentials and manages users and tokens.
type Service struct {
	store *store.Store
	auth  *sesam.Auth
	pw    *password.Plugin
	key   []byte
	now   func() time.Time

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	id      Identity
	expires time.Time
}

// New sets up sesam on the store and loads (or makes) the key that signs
// bearer tokens, sealed with box.
func New(ctx context.Context, st *store.Store, box *panzerschrank.Box) (*Service, error) {
	s := &Service{store: st, now: time.Now, cache: map[string]cached{}}
	s.pw = password.New(password.Options{
		Identifier:    password.Username,
		DisableSignUp: true,
		MinLength:     MinPasswordLen,
		MaxLength:     MaxPasswordLen,
	})
	var err error
	s.auth, err = sesam.New(sesam.Config{
		Store: st.Ablage(),
		// BaseURL and the cookie only matter for sesam's own HTTP handler,
		// which the registry does not use.
		BaseURL: "http://localhost",
		Plugins: []sesam.Plugin{s.pw},
	})
	if err != nil {
		return nil, err
	}
	if err := s.auth.Migrate(ctx); err != nil {
		return nil, fmt.Errorf("sign-in tables: %w", err)
	}
	purpose := "dockerregistry:" + signingKeyName
	sealed, err := st.Secret(ctx, signingKeyName)
	if errors.Is(err, store.ErrNotFound) {
		key := make([]byte, 32)
		rand.Read(key)
		sealed, err = st.PutSecretOnce(ctx, signingKeyName, base64.StdEncoding.EncodeToString(box.Seal(key, purpose)))
	}
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return nil, fmt.Errorf("signing key: %w", err)
	}
	if s.key, err = box.Open(raw, purpose); err != nil {
		return nil, fmt.Errorf("signing key: %w (is this the secret key the database was set up with?)", err)
	}
	return s, nil
}

// NormalizeUsername checks a user name: 3 to 32 characters, letters a-z,
// digits, ".", "_" and "-"; upper case is turned into lower case.
func NormalizeUsername(name string) (string, error) {
	n, err := sesam.NormalizeUsername(name)
	if err != nil {
		return "", errors.New("a user name has 3 to 32 characters: letters, digits, dots, dashes and underscores")
	}
	return n, nil
}

// CreateUser creates a user with a password and a role.
func (s *Service) CreateUser(ctx context.Context, username, pw, role string) (store.User, error) {
	name, err := NormalizeUsername(username)
	if err != nil {
		return store.User{}, err
	}
	if !store.ValidRole(role) {
		return store.User{}, fmt.Errorf("unknown role %q: use pull, push or admin", role)
	}
	if err := s.pw.ValidatePassword(pw); err != nil {
		return store.User{}, fmt.Errorf("the password must have %d to %d characters", MinPasswordLen, MaxPasswordLen)
	}
	au, err := s.pw.CreateUser(ctx, sesam.NewUser{Username: name, Name: name}, pw)
	if errors.Is(err, sesam.ErrUsernameTaken) {
		return store.User{}, fmt.Errorf("there is a user named %s already", name)
	}
	if err != nil {
		return store.User{}, err
	}
	u, err := s.store.CreateUser(ctx, name, au.ID, role)
	if err != nil {
		if derr := s.auth.DeleteUser(ctx, au.ID); derr != nil {
			slog.Warn("could not remove an unused sign-in user", "err", derr)
		}
		return store.User{}, err
	}
	return u, nil
}

// SetPassword sets a new password for a user.
func (s *Service) SetPassword(ctx context.Context, username, pw string) error {
	u, err := s.store.UserByName(ctx, strings.ToLower(strings.TrimSpace(username)))
	if err != nil {
		return err
	}
	if err := s.pw.ValidatePassword(pw); err != nil {
		return fmt.Errorf("the password must have %d to %d characters", MinPasswordLen, MaxPasswordLen)
	}
	if err := s.pw.SetPassword(ctx, u.AuthUserID, pw); err != nil {
		return err
	}
	s.forget()
	return nil
}

// DeleteUser removes a user with their tokens.
func (s *Service) DeleteUser(ctx context.Context, username string) error {
	u, err := s.store.UserByName(ctx, strings.ToLower(strings.TrimSpace(username)))
	if err != nil {
		return err
	}
	if err := s.store.DeleteUser(ctx, u.ID); err != nil {
		return err
	}
	if err := s.auth.DeleteUser(ctx, u.AuthUserID); err != nil && !errors.Is(err, sesam.ErrNotFound) {
		return err
	}
	s.forget()
	return nil
}

// NewToken is a token just created; Secret is shown once and never
// stored.
type NewToken struct {
	store.Token
	Secret string
}

// CreateToken makes an access token for a user. access narrows the user's
// role; expires 0 means it never expires.
func (s *Service) CreateToken(ctx context.Context, username, name, access string, expires time.Duration) (NewToken, error) {
	u, err := s.store.UserByName(ctx, strings.ToLower(strings.TrimSpace(username)))
	if err != nil {
		return NewToken{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return NewToken{}, errors.New("give the token a name of 1 to 100 characters, such as the machine or pipeline that uses it")
	}
	if access == "" {
		access = u.Role
	}
	if !store.ValidRole(access) {
		return NewToken{}, fmt.Errorf("unknown access %q: use pull, push or admin", access)
	}
	b := make([]byte, 32)
	rand.Read(b)
	secret := TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	t := store.Token{UserID: u.ID, Name: name, Hash: hashToken(secret), Access: access}
	if expires > 0 {
		at := s.now().Add(expires).UTC().Truncate(time.Second)
		t.ExpiresAt = &at
	}
	t, err = s.store.CreateToken(ctx, t)
	if err != nil {
		return NewToken{}, err
	}
	return NewToken{Token: t, Secret: secret}, nil
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// Authenticate checks a user name with a password or an access token, as
// sent with HTTP Basic or to /token. client is the client's address, for
// the attempt limits.
func (s *Service) Authenticate(ctx context.Context, username, secret, client string) (Identity, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" || secret == "" {
		return Identity{}, ErrUnauthenticated
	}
	ck := cacheKey(username, secret)
	if id, ok := s.cached(ck); ok {
		return id, nil
	}
	clientKey := "dockerregistry:sign-in:client:" + client
	if err := s.auth.Limit(ctx, clientKey, maxFailuresPerClient, failureWindow); err != nil {
		if errors.Is(err, sesam.ErrRateLimited) {
			return Identity{}, ErrThrottled
		}
		return Identity{}, err
	}
	id, err := s.check(ctx, username, secret)
	if err != nil {
		return Identity{}, err
	}
	// Only failures count against the client address.
	if err := s.auth.UndoLimit(ctx, clientKey); err != nil {
		slog.Warn("could not reset sign-in attempts", "err", err)
	}
	s.remember(ck, id)
	return id, nil
}

func (s *Service) check(ctx context.Context, username, secret string) (Identity, error) {
	u, err := s.store.UserByName(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return Identity{}, ErrUnauthenticated
	}
	if err != nil {
		return Identity{}, err
	}
	if strings.HasPrefix(secret, TokenPrefix) {
		t, err := s.store.TokenByHash(ctx, hashToken(secret))
		if errors.Is(err, store.ErrNotFound) || (err == nil && t.UserID != u.ID) {
			return Identity{}, ErrUnauthenticated
		}
		if err != nil {
			return Identity{}, err
		}
		if t.ExpiresAt != nil && !s.now().Before(*t.ExpiresAt) {
			return Identity{}, ErrUnauthenticated
		}
		if err := s.store.TouchToken(ctx, t.ID); err != nil {
			slog.Warn("could not record the use of an access token", "err", err)
		}
		return Identity{UserID: u.ID, Username: u.Username, Level: min(LevelOf(u.Role), LevelOf(t.Access))}, nil
	}
	err = s.pw.VerifyPassword(ctx, u.AuthUserID, secret)
	var rl *sesam.RateLimitError
	switch {
	case errors.As(err, &rl):
		return Identity{}, ErrThrottled
	case errors.Is(err, sesam.ErrWrongPassword):
		return Identity{}, ErrUnauthenticated
	case err != nil:
		return Identity{}, err
	}
	return Identity{UserID: u.ID, Username: u.Username, Level: LevelOf(u.Role)}, nil
}

func cacheKey(username, secret string) string {
	h := sha256.Sum256([]byte(username + "\x00" + secret))
	return string(h[:])
}

func (s *Service) cached(k string) (Identity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.cache[k]
	if !ok || !s.now().Before(c.expires) {
		delete(s.cache, k)
		return Identity{}, false
	}
	return c.id, true
}

func (s *Service) remember(k string, id Identity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if len(s.cache) > 10000 {
		for k, c := range s.cache {
			if !now.Before(c.expires) {
				delete(s.cache, k)
			}
		}
	}
	s.cache[k] = cached{id: id, expires: now.Add(credentialCacheTTL)}
}

// forget drops every remembered credential, after a password or user
// changed.
func (s *Service) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.cache)
}

// bearerClaims is what a bearer token says. Stored format on clients for
// up to BearerTTL.
type bearerClaims struct {
	UserID   string `json:"sub"`
	Username string `json:"name"`
	Level    string `json:"access"`
	Expires  int64  `json:"exp"`
}

// IssueBearer returns a bearer token for id, valid for BearerTTL.
func (s *Service) IssueBearer(id Identity) (token string, expires time.Time) {
	expires = s.now().Add(BearerTTL)
	payload, _ := json.Marshal(bearerClaims{UserID: id.UserID, Username: id.Username, Level: id.Level.String(), Expires: expires.Unix()})
	p := base64.RawURLEncoding.EncodeToString(payload)
	return p + "." + base64.RawURLEncoding.EncodeToString(s.sign(p)), expires
}

func (s *Service) sign(p string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("dockerregistry-bearer\x00" + p))
	return m.Sum(nil)
}

// VerifyBearer checks a bearer token from IssueBearer. An access token
// (dkr_…) is accepted as a bearer token too, for scripts.
func (s *Service) VerifyBearer(ctx context.Context, token string) (Identity, error) {
	if strings.HasPrefix(token, TokenPrefix) {
		t, err := s.store.TokenByHash(ctx, hashToken(token))
		if errors.Is(err, store.ErrNotFound) {
			return Identity{}, ErrUnauthenticated
		}
		if err != nil {
			return Identity{}, err
		}
		if t.ExpiresAt != nil && !s.now().Before(*t.ExpiresAt) {
			return Identity{}, ErrUnauthenticated
		}
		u, err := s.store.User(ctx, t.UserID)
		if err != nil {
			return Identity{}, ErrUnauthenticated
		}
		return Identity{UserID: u.ID, Username: u.Username, Level: min(LevelOf(u.Role), LevelOf(t.Access))}, nil
	}
	p, sig, ok := strings.Cut(token, ".")
	if !ok {
		return Identity{}, ErrUnauthenticated
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, s.sign(p)) {
		return Identity{}, ErrUnauthenticated
	}
	raw, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return Identity{}, ErrUnauthenticated
	}
	var c bearerClaims
	if err := json.Unmarshal(raw, &c); err != nil || s.now().Unix() >= c.Expires {
		return Identity{}, ErrUnauthenticated
	}
	return Identity{UserID: c.UserID, Username: c.Username, Level: LevelOf(c.Level)}, nil
}
