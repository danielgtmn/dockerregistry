package store

import (
	"context"
	"errors"
	"time"

	"github.com/ownlabs-dev/ablage"
)

// Roles of users, and the access of tokens. Each includes the ones before:
// push can pull, admin can push and delete.
const (
	RolePull  = "pull"
	RolePush  = "push"
	RoleAdmin = "admin"
)

// ValidRole reports whether r is one of the roles.
func ValidRole(r string) bool { return r == RolePull || r == RolePush || r == RoleAdmin }

// User is someone who signs in to the registry. AuthUserID is their sesam
// user, which holds the password.
type User struct {
	ID         string
	Username   string
	AuthUserID string
	Role       string
	CreatedAt  time.Time
}

var errUserNotFound = notFoundf("user not found")

func userOf(r userRow) User {
	return User{ID: r.ID, Username: r.Username, AuthUserID: r.AuthUserID, Role: r.Role, CreatedAt: r.CreatedAt}
}

// CountUsers returns how many users there are.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	n, err := s.r.users.Count(ctx, ablage.All)
	return int(n), err
}

// CreateUser stores a new user signing in as the sesam user authUserID.
func (s *Store) CreateUser(ctx context.Context, username, authUserID, role string) (User, error) {
	if !ValidRole(role) {
		return User{}, invalidf("unknown role %q: use pull, push or admin", role)
	}
	row := userRow{Username: username, AuthUserID: authUserID, Role: role, CreatedAt: s.now()}
	if err := s.r.users.Create(ctx, &row); err != nil {
		if errors.Is(err, ablage.ErrReference) {
			return User{}, notFoundf("sign-in user not found")
		}
		return User{}, dup(err, conflictf("there is a user named %s already", username))
	}
	return userOf(row), nil
}

// User returns one user.
func (s *Store) User(ctx context.Context, id string) (User, error) {
	if id == "" {
		return User{}, errUserNotFound
	}
	row, err := s.r.users.Get(ctx, id)
	if err != nil {
		return User{}, missing(err, errUserNotFound)
	}
	return userOf(row), nil
}

// UserByName returns the user with the name.
func (s *Store) UserByName(ctx context.Context, username string) (User, error) {
	row, err := s.r.users.First(ctx, ablage.Query{Where: ablage.Eq("username", username)})
	if err != nil {
		return User{}, missing(err, errUserNotFound)
	}
	return userOf(row), nil
}

// Users lists all users by name.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.r.users.Find(ctx, ablage.Query{OrderBy: []ablage.Order{ablage.Asc("username")}})
	if err != nil {
		return nil, err
	}
	out := make([]User, len(rows))
	for i, r := range rows {
		out[i] = userOf(r)
	}
	return out, nil
}

// SetRole changes a user's role.
func (s *Store) SetRole(ctx context.Context, id, role string) error {
	if !ValidRole(role) {
		return invalidf("unknown role %q: use pull, push or admin", role)
	}
	return missing(s.r.users.Patch(ctx, id, ablage.Row{"role": role}), errUserNotFound)
}

// DeleteUser removes a user with their tokens.
func (s *Store) DeleteUser(ctx context.Context, id string) error {
	n, err := s.r.users.DeleteWhere(ctx, ablage.Eq("id", id))
	if err != nil {
		return err
	}
	if n == 0 {
		return errUserNotFound
	}
	return nil
}

// Token is an access token of a user. Hash is the hex SHA-256 of the
// token; the token itself is never stored.
type Token struct {
	ID         string
	UserID     string
	Name       string
	Hash       string
	Access     string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	// ExpiresAt nil means the token never expires.
	ExpiresAt *time.Time
}

var errTokenNotFound = notFoundf("access token not found")

func tokenOf(r tokenRow) Token {
	return Token{ID: r.ID, UserID: r.UserID, Name: r.Name, Hash: r.Hash, Access: r.Access, CreatedAt: r.CreatedAt,
		LastUsedAt: r.LastUsedAt, ExpiresAt: r.ExpiresAt}
}

// CreateToken stores a token; ID and CreatedAt are filled in.
func (s *Store) CreateToken(ctx context.Context, t Token) (Token, error) {
	if !ValidRole(t.Access) {
		return Token{}, invalidf("unknown access %q: use pull, push or admin", t.Access)
	}
	row := tokenRow{UserID: t.UserID, Name: t.Name, Hash: t.Hash, Access: t.Access, CreatedAt: s.now(), ExpiresAt: t.ExpiresAt}
	if err := s.r.tokens.Create(ctx, &row); err != nil {
		if errors.Is(err, ablage.ErrReference) {
			return Token{}, errUserNotFound
		}
		return Token{}, err
	}
	return tokenOf(row), nil
}

// TokenByHash returns the token with the hash.
func (s *Store) TokenByHash(ctx context.Context, hash string) (Token, error) {
	row, err := s.r.tokens.First(ctx, ablage.Query{Where: ablage.Eq("hash", hash)})
	if err != nil {
		return Token{}, missing(err, errTokenNotFound)
	}
	return tokenOf(row), nil
}

// Tokens lists the tokens of a user, oldest first.
func (s *Store) Tokens(ctx context.Context, userID string) ([]Token, error) {
	rows, err := s.r.tokens.Find(ctx, ablage.Query{Where: ablage.Eq("user_id", userID),
		OrderBy: []ablage.Order{ablage.Asc("created_at")}})
	if err != nil {
		return nil, err
	}
	out := make([]Token, len(rows))
	for i, r := range rows {
		out[i] = tokenOf(r)
	}
	return out, nil
}

// TouchToken records that a token was just used.
func (s *Store) TouchToken(ctx context.Context, id string) error {
	return missing(s.r.tokens.Patch(ctx, id, ablage.Row{"last_used_at": s.now()}), errTokenNotFound)
}

// DeleteToken removes a token of a user.
func (s *Store) DeleteToken(ctx context.Context, userID, id string) error {
	n, err := s.r.tokens.DeleteWhere(ctx, ablage.And(ablage.Eq("id", id), ablage.Eq("user_id", userID)))
	if err != nil {
		return err
	}
	if n == 0 {
		return errTokenNotFound
	}
	return nil
}

// Secret returns the sealed value stored under name, or ErrNotFound.
func (s *Store) Secret(ctx context.Context, name string) (string, error) {
	row, err := s.r.secrets.First(ctx, ablage.Query{Where: ablage.Eq("name", name)})
	if err != nil {
		return "", missing(err, notFoundf("secret %s not found", name))
	}
	return row.Sealed, nil
}

// PutSecretOnce stores sealed under name unless a value is stored already;
// it returns the value that is stored afterwards (the first one wins when
// two processes start at once).
func (s *Store) PutSecretOnce(ctx context.Context, name, sealed string) (string, error) {
	row := secretRow{Name: name, Sealed: sealed, CreatedAt: s.now()}
	err := s.r.secrets.Create(ctx, &row)
	if errors.Is(err, ablage.ErrDuplicate) {
		return s.Secret(ctx, name)
	}
	if err != nil {
		return "", err
	}
	return sealed, nil
}
