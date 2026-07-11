// Command danielgtmn-dockerregistry bootstraps distribution/registry from
// environment variables: HTTP Basic (htpasswd) + S3 storage, no local image data.
package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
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
	if err := syscall.Exec(bin, args, os.Environ()); err != nil {
		log.Printf("exec failed (%v), falling back to Command", err)
		cmd := exec.Command(bin, "serve", cfg.ConfigPath)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin
		if err := cmd.Run(); err != nil {
			log.Fatalf("registry: %v", err)
		}
	}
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

HTTP:
  HTTP_ADDR                 default :5000
  REGISTRY_REALM            default danielgtmn-dockerregistry
  REGISTRY_HTTP_SECRET      optional registry HTTP secret
  LOG_LEVEL                 default info
  DELETE_ENABLED            default true

Paths (container defaults):
  REGISTRY_CONFIG_PATH      /etc/docker/registry/config.yml
  REGISTRY_HTPASSWD_PATH    /auth/htpasswd
  REGISTRY_BIN              /bin/registry
`)
}
