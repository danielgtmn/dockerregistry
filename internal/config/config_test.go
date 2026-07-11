package config

import (
	"os"
	"strings"
	"testing"
)

func TestRenderYAML_IncludesS3AndAuth(t *testing.T) {
	s := Settings{
		HTTPAddr:         ":5000",
		Realm:            "danielgtmn-dockerregistry",
		HtpasswdPath:     "/auth/htpasswd",
		S3AccessKey:      "AKIA",
		S3SecretKey:      "secret/with:special",
		S3Region:         "eu-central-1",
		S3Bucket:         "my-bucket",
		S3Endpoint:       "https://minio.local:9000",
		S3Secure:         true,
		S3ForcePathStyle: true,
		S3RootDirectory:    "/danielgtmn-dockerregistry",
		S3RedirectDisabled: true,
		LogLevel:           "info",
		DeleteEnabled:      true,
	}
	out := s.RenderYAML()
	for _, want := range []string{
		`bucket: "my-bucket"`,
		`region: "eu-central-1"`,
		"regionendpoint:",
		"forcepathstyle: true",
		"disable: true",
		"htpasswd:",
		"path: /auth/htpasswd",
		"service: danielgtmn-dockerregistry",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("yaml missing %q\n%s", want, out)
		}
	}
	if !strings.Contains(out, `secretkey: "secret/with:special"`) {
		t.Fatalf("secret not quoted properly:\n%s", out)
	}
}

func TestLoad_RequiresBucketAndAuth(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("S3_BUCKET", "")
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_REGION", "AWS_DEFAULT_REGION"} {
		t.Setenv(k, "")
	}

	_, err := Load()
	if err == nil {
		t.Fatal("expected error without bucket/auth")
	}
}

func TestLoad_SingleUser(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("S3_BUCKET", "b")
	t.Setenv("REGISTRY_USER", "admin")
	t.Setenv("REGISTRY_PASSWORD", "secret")
	t.Setenv("S3_REGION", "eu-west-1")

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Users) != 1 || s.Users[0].Name != "admin" {
		t.Fatalf("users: %+v", s.Users)
	}
	if s.S3Bucket != "b" {
		t.Fatalf("bucket: %s", s.S3Bucket)
	}
}

func TestLoad_MultiUsers(t *testing.T) {
	clearAuthEnv(t)
	t.Setenv("S3_BUCKET", "b")
	t.Setenv("REGISTRY_USERS", "alice:a,bob:b")

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Users) != 2 {
		t.Fatalf("want 2 users, got %+v", s.Users)
	}
}

func clearAuthEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"REGISTRY_USER", "REGISTRY_PASSWORD", "REGISTRY_USERS",
		"UIM_USER", "UIM_PASSWORD", "UIM_USERS",
		"S3_ENDPOINT", "S3_FORCE_PATH_STYLE",
	} {
		_ = os.Unsetenv(k)
		t.Setenv(k, "")
	}
}
