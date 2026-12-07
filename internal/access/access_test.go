package access_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ownlabs-dev/panzerschrank"

	"github.com/ownlabs-dev/dockerregistry/internal/access"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
	"github.com/ownlabs-dev/dockerregistry/internal/store/storetest"
)

func TestUsersPasswordsAndTokens(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		box, _ := panzerschrank.New(panzerschrank.GenerateKey())
		acc, err := access.New(ctx, st, box)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := acc.CreateUser(ctx, "ci", "short", store.RolePush); err == nil {
			t.Fatal("a short password must be refused")
		}
		if _, err := acc.CreateUser(ctx, "a b", "long-enough-1", store.RolePush); err == nil {
			t.Fatal("a name with a space must be refused")
		}
		if _, err := acc.CreateUser(ctx, "CI-Bot", "long-enough-1", store.RolePush); err != nil {
			t.Fatal(err)
		}
		if _, err := acc.CreateUser(ctx, "ci-bot", "long-enough-2", store.RolePull); err == nil {
			t.Fatal("a second user with the same name")
		}
		id, err := acc.Authenticate(ctx, "ci-bot", "long-enough-1", "192.0.2.1")
		if err != nil || id.Level != access.Push || id.Username != "ci-bot" {
			t.Fatalf("sign in: %+v, %v", id, err)
		}
		if _, err := acc.Authenticate(ctx, "ci-bot", "wrong-password", "192.0.2.1"); !errors.Is(err, access.ErrUnauthenticated) {
			t.Fatalf("wrong password: %v", err)
		}
		if _, err := acc.Authenticate(ctx, "nobody", "long-enough-1", "192.0.2.1"); !errors.Is(err, access.ErrUnauthenticated) {
			t.Fatalf("unknown user: %v", err)
		}
		// A new password ends the remembered old one at once.
		if err := acc.SetPassword(ctx, "ci-bot", "new-password-9"); err != nil {
			t.Fatal(err)
		}
		if _, err := acc.Authenticate(ctx, "ci-bot", "long-enough-1", "192.0.2.1"); err == nil {
			t.Fatal("the old password still works")
		}

		nt, err := acc.CreateToken(ctx, "ci-bot", "pipeline", store.RoleAdmin, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(nt.Secret, access.TokenPrefix) || nt.Hash == "" || strings.Contains(nt.Hash, nt.Secret) {
			t.Fatalf("token %+v", nt)
		}
		// A token never gets more than its user.
		id, err = acc.Authenticate(ctx, "ci-bot", nt.Secret, "192.0.2.1")
		if err != nil || id.Level != access.Push {
			t.Fatalf("token sign in: %+v, %v", id, err)
		}

		bearer, _ := acc.IssueBearer(id)
		got, err := acc.VerifyBearer(ctx, bearer)
		if err != nil || got != id {
			t.Fatalf("bearer: %+v, %v", got, err)
		}
		p, sig, _ := strings.Cut(bearer, ".")
		for _, bad := range []string{p + "." + sig[1:], "x" + bearer, p, "", "a.b"} {
			if _, err := acc.VerifyBearer(ctx, bad); err == nil {
				t.Fatalf("tampered bearer %q accepted", bad)
			}
		}
		// A bearer token signed by another installation is refused.
		other, _ := access.New(ctx, mustStore(t), box)
		if _, err := other.VerifyBearer(ctx, bearer); err == nil {
			t.Fatal("bearer of another key accepted")
		}

		if err := acc.DeleteUser(ctx, "ci-bot"); err != nil {
			t.Fatal(err)
		}
		if _, err := acc.Authenticate(ctx, "ci-bot", nt.Secret, "192.0.2.1"); err == nil {
			t.Fatal("token of a removed user works")
		}
	})
}

func TestSigningKeyNeedsTheSecretKey(t *testing.T) {
	ctx := context.Background()
	st := mustStore(t)
	box, _ := panzerschrank.New(panzerschrank.GenerateKey())
	if _, err := access.New(ctx, st, box); err != nil {
		t.Fatal(err)
	}
	if _, err := access.New(ctx, st, box); err != nil {
		t.Fatalf("second start: %v", err)
	}
	other, _ := panzerschrank.New(panzerschrank.GenerateKey())
	if _, err := access.New(ctx, st, other); err == nil {
		t.Fatal("a wrong secret key must be noticed")
	}
}

func TestClientLimit(t *testing.T) {
	ctx := context.Background()
	st := mustStore(t)
	box, _ := panzerschrank.New(panzerschrank.GenerateKey())
	acc, _ := access.New(ctx, st, box)
	acc.CreateUser(ctx, "someone", "long-enough-1", store.RolePull)
	var err error
	for range 40 {
		_, err = acc.Authenticate(ctx, "unknown-user", "guess", "198.51.100.7")
	}
	if !errors.Is(err, access.ErrThrottled) {
		t.Fatalf("after 40 failures: %v", err)
	}
	// Another client is not affected.
	if _, err := acc.Authenticate(ctx, "someone", "long-enough-1", "198.51.100.8"); err != nil {
		t.Fatal(err)
	}
}

func mustStore(t *testing.T) *store.Store {
	t.Helper()
	return storetest.Backends()[0].Open(t)
}
