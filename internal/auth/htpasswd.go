package auth

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"danielgtmn-dockerregistry/internal/config"
)

// WriteHtpasswd writes an Apache-compatible bcrypt htpasswd file for the given users.
func WriteHtpasswd(path string, users []config.User) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create htpasswd dir: %w", err)
	}

	var lines []string
	for _, u := range users {
		hash, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("bcrypt user %q: %w", u.Name, err)
		}
		// Go produces $2a$; distribution/htpasswd accept $2a$ and $2y$.
		lines = append(lines, fmt.Sprintf("%s:%s", u.Name, string(hash)))
	}

	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write htpasswd: %w", err)
	}
	return nil
}
