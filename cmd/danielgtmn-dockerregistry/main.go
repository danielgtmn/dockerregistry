// Command danielgtmn-dockerregistry bootstraps distribution/registry from
// environment variables: HTTP Basic (htpasswd) + S3 storage, no local image data.
package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"danielgtmn-dockerregistry/internal/auth"
	"danielgtmn-dockerregistry/internal/config"
)

const appName = "danielgtmn-dockerregistry"

func main() {
	log.SetFlags(0)
	log.SetPrefix(appName + ": ")

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "-v", "--version":
			fmt.Println(appName + " (distribution/registry entrypoint)")
			return
		case "help", "-h", "--help":
			printHelp()
			return
		}
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	if err := auth.WriteHtpasswd(cfg.HtpasswdPath, cfg.Users); err != nil {
		log.Fatalf("htpasswd: %v", err)
	}

	yaml := cfg.RenderYAML()
	if err := os.MkdirAll(filepath.Dir(cfg.ConfigPath), 0o755); err != nil {
		log.Fatalf("config dir: %v", err)
	}
	if err := os.WriteFile(cfg.ConfigPath, []byte(yaml), 0o600); err != nil {
		log.Fatalf("write config: %v", err)
	}

	log.Printf("starting distribution registry on %s (bucket=%s region=%s)",
		cfg.HTTPAddr, cfg.S3Bucket, cfg.S3Region)
	if cfg.S3Endpoint != "" {
		log.Printf("s3 endpoint=%s path_style=%t", cfg.S3Endpoint, cfg.S3ForcePathStyle)
	}
	log.Printf("auth users=%d realm=%q", len(cfg.Users), cfg.Realm)

	bin := cfg.RegistryBin
	args := []string{bin, "serve", cfg.ConfigPath}
	// Drop entrypoint-only vars so distribution does not warn about unknown REGISTRY_*.
	env := scrubRegistryEnv(os.Environ())
	if err := syscall.Exec(bin, args, env); err != nil {
		log.Printf("exec failed (%v), falling back to Command", err)
		cmd := exec.Command(bin, "serve", cfg.ConfigPath)
		cmd.Env = env
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin
		if err := cmd.Run(); err != nil {
			log.Fatalf("registry: %v", err)
		}
	}
}

// scrubRegistryEnv removes entrypoint-only variables before starting distribution.
// distribution treats every REGISTRY_* key as a config override and logs warnings
// for unknown ones (e.g. REGISTRY_USER used only by this entrypoint).
func scrubRegistryEnv(in []string) []string {
	drop := map[string]struct{}{
		"REGISTRY_USER":          {},
		"REGISTRY_PASSWORD":      {},
		"REGISTRY_USERS":         {},
		"REGISTRY_REALM":         {},
		"REGISTRY_CONFIG_PATH":   {},
		"REGISTRY_HTPASSWD_PATH": {},
		"REGISTRY_BIN":           {},
		"UIM_USER":               {},
		"UIM_PASSWORD":           {},
		"UIM_USERS":              {},
		"UIM_CONFIG_PATH":        {},
		"UIM_HTPASSWD_PATH":      {},
		"UIM_REGISTRY_BIN":       {},
		"AUTH_REALM":             {},
	}
	out := make([]string, 0, len(in))
	for _, e := range in {
		key, _, _ := strings.Cut(e, "=")
		if _, ok := drop[key]; ok {
			continue
		}
		out = append(out, e)
	}
	return out
}

func printHelp() {
	fmt.Print(`danielgtmn-dockerregistry — env-driven entrypoint for distribution/registry

Configures HTTP Basic Auth (htpasswd) and S3 storage from environment
variables, then execs the official registry binary. Image data is not
stored on the local disk.

Required:
  REGISTRY_USER / REGISTRY_PASSWORD   single user
  REGISTRY_USERS                      multi-user: alice:secret,bob:other
  S3_BUCKET                           target bucket

S3:
  S3_REGION                 default us-east-1 (also AWS_REGION)
  S3_ACCESS_KEY             (also AWS_ACCESS_KEY_ID)
  S3_SECRET_KEY             (also AWS_SECRET_ACCESS_KEY)
  S3_ENDPOINT               optional, for MinIO / R2 / custom
  S3_SECURE                 default true
  S3_FORCE_PATH_STYLE       default true when S3_ENDPOINT is set
  S3_ROOT_DIRECTORY         default /danielgtmn-dockerregistry
  S3_ENCRYPT                default false
  S3_REDIRECT               default false (keep blob traffic on the registry)

HTTP:
  HTTP_ADDR                 default :5000
  AUTH_REALM                default danielgtmn-dockerregistry
  REGISTRY_HTTP_SECRET      optional registry HTTP secret
  LOG_LEVEL                 default info
  DELETE_ENABLED            default true

Paths (container defaults):
  UIM_CONFIG_PATH           /etc/docker/registry/config.yml
  UIM_HTPASSWD_PATH         /auth/htpasswd
  UIM_REGISTRY_BIN          /bin/registry
`)
}
