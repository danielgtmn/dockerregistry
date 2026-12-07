package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFlagsFromEnvironment(t *testing.T) {
	var f serveFlags
	fs := serveFlagSet(&f)
	env := map[string]string{
		"DOCKERREGISTRY_S3_BUCKET":          "images",
		"DOCKERREGISTRY_LISTEN":             ":7000",
		"DOCKERREGISTRY_PUBLIC_PULL":        "true",
		"DOCKERREGISTRY_RETENTION_KEEP":     "10",
		"DOCKERREGISTRY_GC_GRACE":           "30m",
		"DOCKERREGISTRY_SFTP_HOST_KEY":      "ssh-ed25519 AAAA",
		"DOCKERREGISTRY_RETENTION_SCHEDULE": "@daily",
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	if err := parseFlags(fs, []string{"-listen", ":8000"}, lookup); err != nil {
		t.Fatal(err)
	}
	if f.s3Bucket != "images" || !f.publicPull || f.keep != 10 || f.grace != 30*time.Minute || f.schedule != "@daily" {
		t.Fatalf("from the environment: %+v", f)
	}
	if f.listen != ":8000" {
		t.Fatalf("the command line must win: %s", f.listen)
	}
	env["DOCKERREGISTRY_PUBLIC_PULL"] = "maybe"
	if err := parseFlags(serveFlagSet(&serveFlags{}), nil, lookup); err == nil || !strings.Contains(err.Error(), "DOCKERREGISTRY_PUBLIC_PULL") {
		t.Fatalf("a bad value must name its variable: %v", err)
	}
}

// Ported in spirit from docker-cleanup's test/config.test.ts: retention
// settings are checked, and without a count nothing is deleted.
func TestFallbackRule(t *testing.T) {
	r, err := fallbackRule(-1, "**", "latest")
	if err != nil || r != nil {
		t.Fatalf("no count: %+v, %v", r, err)
	}
	r, err = fallbackRule(3, "team/**", " latest , release-* ,")
	if err != nil || *r.Keep != 3 || r.Repositories != "team/**" || strings.Join(r.KeepTags, "|") != "latest|release-*" {
		t.Fatalf("rule %+v, %v", r, err)
	}
	if _, err := fallbackRule(3, "{a,b", ""); err == nil {
		t.Fatal("an invalid repository pattern must be refused")
	}
	if _, err := fallbackRule(3, "**", "v{1"); err == nil {
		t.Fatal("an invalid tag pattern must be refused")
	}
}

func TestParsing(t *testing.T) {
	if d, err := parseDays("90d"); err != nil || d != 90*24*time.Hour {
		t.Fatalf("90d: %v %v", d, err)
	}
	if d, err := parseDays("12h"); err != nil || d != 12*time.Hour {
		t.Fatalf("12h: %v %v", d, err)
	}
	for _, bad := range []string{"0d", "-1h", "x"} {
		if _, err := parseDays(bad); err == nil {
			t.Errorf("parseDays(%q) accepted", bad)
		}
	}
	if u, err := parsePublicURL("https://registry.example.com/"); err != nil || u != "https://registry.example.com" {
		t.Fatalf("url %q %v", u, err)
	}
	for _, bad := range []string{"registry.example.com", "ftp://x", "https://x/path", "https://u:p@x"} {
		if _, err := parsePublicURL(bad); err == nil {
			t.Errorf("parsePublicURL(%q) accepted", bad)
		}
	}
	if p, err := parseTrustedProxies("10.0.0.0/8, 192.0.2.1"); err != nil || len(p) != 2 {
		t.Fatalf("proxies %v %v", p, err)
	}
}

func TestAdminCommands(t *testing.T) {
	data := t.TempDir()
	adm := func(stdin string, args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		full := []string{"admin"}
		full = append(full, args[0])
		if args[0] != "gc" {
			full = append(full, args[1])
			args = args[2:]
		} else {
			args = args[1:]
		}
		full = append(full, "-data", data)
		full = append(full, args...)
		if err := run(full, strings.NewReader(stdin), &out, &errOut); err != nil {
			t.Fatalf("%v: %v\n%s", full, err, errOut.String())
		}
		return out.String()
	}
	out := adm("", "user", "add", "-role", "admin", "Alice")
	if !strings.Contains(out, "added alice with the role admin") || !strings.Contains(out, "password: ") {
		t.Fatalf("user add: %s", out)
	}
	adm("a-password-from-stdin\n", "user", "add", "-password-stdin", "-role", "pull", "bob")
	if out := adm("", "user", "list"); !strings.Contains(out, "alice") || !strings.Contains(out, "bob") || !strings.Contains(out, "pull") {
		t.Fatalf("user list: %s", out)
	}
	adm("", "user", "role", "bob", "push")
	out = adm("", "token", "create", "-expires", "30d", "alice", "build server")
	if !strings.Contains(out, "dkr_") || !strings.Contains(out, "expires") {
		t.Fatalf("token create: %s", out)
	}
	if out := adm("", "token", "list", "alice"); !strings.Contains(out, "build server") {
		t.Fatalf("token list: %s", out)
	}
	adm("", "retention", "add", "-keep", "5", "-keep-tags", "latest", "team/**")
	adm("", "retention", "add", "-keep-all", "important/*")
	out = adm("", "retention", "list")
	if !strings.Contains(out, "team/**") || !strings.Contains(out, "important/*") || !strings.Contains(out, "all") {
		t.Fatalf("retention list: %s", out)
	}
	if out := adm("", "retention", "run", "-dry-run"); !strings.Contains(out, "dry run") {
		t.Fatalf("retention run: %s", out)
	}
	if out := adm("", "gc"); !strings.Contains(out, "0 repositories checked") {
		t.Fatalf("gc: %s", out)
	}
	adm("", "user", "remove", "bob")

	var out2, errOut bytes.Buffer
	if err := run([]string{"admin", "retention", "add", "-data", data, "x"}, nil, &out2, &errOut); err == nil {
		t.Fatal("a rule without a count must be refused")
	}
	if err := run([]string{"admin", "user", "frobnicate"}, nil, &out2, &errOut); err == nil {
		t.Fatal("an unknown command must fail")
	}
}
