package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"danielgtmn-dockerregistry/internal/config"
)

func TestWriteHtpasswd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "htpasswd")

	err := WriteHtpasswd(path, []config.User{
		{Name: "admin", Password: "s3cret"},
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(raw))
	parts := strings.SplitN(line, ":", 2)
	if len(parts) != 2 || parts[0] != "admin" {
		t.Fatalf("bad line: %q", line)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(parts[1]), []byte("s3cret")); err != nil {
		t.Fatalf("bcrypt mismatch: %v", err)
	}
}
