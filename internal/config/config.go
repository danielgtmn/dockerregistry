package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Settings holds runtime configuration loaded from environment variables.
type Settings struct {
	HTTPAddr string

	// Auth
	Users []User
	Realm string

	// Paths written by the entrypoint
	ConfigPath   string
	HtpasswdPath string
	RegistryBin  string

	// S3
	S3AccessKey      string
	S3SecretKey      string
	S3Region         string
	S3Bucket         string
	S3Endpoint       string
	S3Secure         bool
	S3ForcePathStyle bool
	S3RootDirectory  string
	S3Encrypt        bool
	// S3RedirectDisabled avoids 307 redirects to object storage.
	// Required for private MinIO / non-public S3 endpoints (clients cannot reach them).
	S3RedirectDisabled bool

	// Optional
	LogLevel      string
	DeleteEnabled bool
	HTTPSecret    string
}

// User is a basic-auth credential pair.
type User struct {
	Name     string
	Password string
}

// Load reads configuration from the environment.
func Load() (Settings, error) {
	s := Settings{
		HTTPAddr:         env("HTTP_ADDR", ":5000"),
		Realm:            firstEnv("AUTH_REALM", "REGISTRY_REALM"),
		ConfigPath:       firstEnv("UIM_CONFIG_PATH", "REGISTRY_CONFIG_PATH"),
		HtpasswdPath:     firstEnv("UIM_HTPASSWD_PATH", "REGISTRY_HTPASSWD_PATH"),
		RegistryBin:      firstEnv("UIM_REGISTRY_BIN", "REGISTRY_BIN"),
		S3AccessKey:      firstEnv("S3_ACCESS_KEY", "AWS_ACCESS_KEY_ID"),
		S3SecretKey:      firstEnv("S3_SECRET_KEY", "AWS_SECRET_ACCESS_KEY"),
		S3Region:         firstEnv("S3_REGION", "AWS_REGION", "AWS_DEFAULT_REGION"),
		S3Bucket:         env("S3_BUCKET", ""),
		S3Endpoint:       env("S3_ENDPOINT", ""),
		S3Secure:         envBool("S3_SECURE", true),
		S3ForcePathStyle: envBool("S3_FORCE_PATH_STYLE", false),
		S3RootDirectory:  env("S3_ROOT_DIRECTORY", "/danielgtmn-dockerregistry"),
		S3Encrypt:        envBool("S3_ENCRYPT", false),
		// Default: no client redirects to S3 (works with MinIO and private buckets).
		// Set S3_REDIRECT=true only when clients can reach the object store directly.
		S3RedirectDisabled: !envBool("S3_REDIRECT", false),
		LogLevel:           env("LOG_LEVEL", "info"),
		DeleteEnabled:      envBool("DELETE_ENABLED", true),
		HTTPSecret:         env("REGISTRY_HTTP_SECRET", ""),
	}

	if s.Realm == "" {
		s.Realm = "danielgtmn-dockerregistry"
	}
	if s.ConfigPath == "" {
		s.ConfigPath = "/etc/docker/registry/config.yml"
	}
	if s.HtpasswdPath == "" {
		s.HtpasswdPath = "/auth/htpasswd"
	}
	if s.RegistryBin == "" {
		s.RegistryBin = "/bin/registry"
	}
	if s.S3Region == "" {
		s.S3Region = "us-east-1"
	}

	users, err := loadUsers()
	if err != nil {
		return Settings{}, err
	}
	s.Users = users

	if s.S3Bucket == "" {
		return Settings{}, fmt.Errorf("S3_BUCKET is required")
	}
	if len(s.Users) == 0 {
		return Settings{}, fmt.Errorf("auth required: set REGISTRY_USER/REGISTRY_PASSWORD or REGISTRY_USERS")
	}

	// MinIO / custom endpoints usually need path-style addressing.
	if s.S3Endpoint != "" && os.Getenv("S3_FORCE_PATH_STYLE") == "" {
		s.S3ForcePathStyle = true
	}
	// Custom endpoints are almost never reachable as public redirect targets.
	if s.S3Endpoint != "" && os.Getenv("S3_REDIRECT") == "" {
		s.S3RedirectDisabled = true
	}

	return s, nil
}

func loadUsers() ([]User, error) {
	// Multi-user: REGISTRY_USERS=alice:secret,bob:other
	if raw := strings.TrimSpace(firstEnv("REGISTRY_USERS", "UIM_USERS")); raw != "" {
		var users []User
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, pass, ok := strings.Cut(part, ":")
			if !ok || name == "" || pass == "" {
				return nil, fmt.Errorf("invalid REGISTRY_USERS entry %q (want user:password)", part)
			}
			users = append(users, User{Name: name, Password: pass})
		}
		if len(users) == 0 {
			return nil, fmt.Errorf("REGISTRY_USERS is set but empty")
		}
		return users, nil
	}

	user := firstEnv("REGISTRY_USER", "UIM_USER")
	pass := firstEnv("REGISTRY_PASSWORD", "UIM_PASSWORD")
	if user == "" && pass == "" {
		return nil, nil
	}
	if user == "" || pass == "" {
		return nil, fmt.Errorf("both REGISTRY_USER and REGISTRY_PASSWORD are required")
	}
	return []User{{Name: user, Password: pass}}, nil
}

// RenderYAML produces a distribution/registry config file.
func (s Settings) RenderYAML() string {
	var b strings.Builder

	fmt.Fprintf(&b, "version: 0.1\n")
	fmt.Fprintf(&b, "log:\n")
	fmt.Fprintf(&b, "  level: %s\n", quote(s.LogLevel))
	fmt.Fprintf(&b, "  fields:\n")
	fmt.Fprintf(&b, "    service: danielgtmn-dockerregistry\n")
	fmt.Fprintf(&b, "storage:\n")
	fmt.Fprintf(&b, "  s3:\n")
	if s.S3AccessKey != "" {
		fmt.Fprintf(&b, "    accesskey: %s\n", quote(s.S3AccessKey))
	}
	if s.S3SecretKey != "" {
		fmt.Fprintf(&b, "    secretkey: %s\n", quote(s.S3SecretKey))
	}
	fmt.Fprintf(&b, "    region: %s\n", quote(s.S3Region))
	fmt.Fprintf(&b, "    bucket: %s\n", quote(s.S3Bucket))
	if s.S3Endpoint != "" {
		fmt.Fprintf(&b, "    regionendpoint: %s\n", quote(s.S3Endpoint))
	}
	fmt.Fprintf(&b, "    encrypt: %t\n", s.S3Encrypt)
	fmt.Fprintf(&b, "    secure: %t\n", s.S3Secure)
	fmt.Fprintf(&b, "    v4auth: true\n")
	fmt.Fprintf(&b, "    forcepathstyle: %t\n", s.S3ForcePathStyle)
	fmt.Fprintf(&b, "    rootdirectory: %s\n", quote(s.S3RootDirectory))
	fmt.Fprintf(&b, "  delete:\n")
	fmt.Fprintf(&b, "    enabled: %t\n", s.DeleteEnabled)
	fmt.Fprintf(&b, "  redirect:\n")
	fmt.Fprintf(&b, "    disable: %t\n", s.S3RedirectDisabled)
	fmt.Fprintf(&b, "http:\n")
	fmt.Fprintf(&b, "  addr: %s\n", quote(s.HTTPAddr))
	if s.HTTPSecret != "" {
		fmt.Fprintf(&b, "  secret: %s\n", quote(s.HTTPSecret))
	}
	fmt.Fprintf(&b, "  headers:\n")
	fmt.Fprintf(&b, "    X-Content-Type-Options: [nosniff]\n")
	fmt.Fprintf(&b, "auth:\n")
	fmt.Fprintf(&b, "  htpasswd:\n")
	fmt.Fprintf(&b, "    realm: %s\n", quote(s.Realm))
	fmt.Fprintf(&b, "    path: %s\n", quote(s.HtpasswdPath))
	fmt.Fprintf(&b, "health:\n")
	fmt.Fprintf(&b, "  storagedriver:\n")
	fmt.Fprintf(&b, "    enabled: true\n")
	fmt.Fprintf(&b, "    interval: 10s\n")
	fmt.Fprintf(&b, "    threshold: 3\n")

	return b.String()
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func envBool(key string, def bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

// quote YAML-escapes a scalar when needed.
func quote(s string) string {
	if s == "" {
		return `""`
	}
	needs := strings.ContainsAny(s, ":#{}[],&*?|-<>=!%@`'\"\n\t ") ||
		s == "true" || s == "false" || s == "null" || s == "yes" || s == "no"
	if !needs {
		if s[0] == '*' || s[0] == '&' {
			needs = true
		}
	}
	if !needs {
		return s
	}
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}
