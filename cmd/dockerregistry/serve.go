package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ownlabs-dev/dockerregistry/internal/access"
	"github.com/ownlabs-dev/dockerregistry/internal/blobs"
	"github.com/ownlabs-dev/dockerregistry/internal/registry"
	"github.com/ownlabs-dev/dockerregistry/internal/retention"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

type serveFlags struct {
	common
	listen, url, trustedProxies string
	publicPull                  bool
	adminUser, adminPassword    string

	schedule, tz, keepTags, repositories string
	keep                                 int
	dryRun                               bool
	grace                                time.Duration
}

func serveFlagSet(f *serveFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	f.common.register(fs)
	fs.StringVar(&f.listen, "listen", ":5000", "address of the registry (plain HTTP, meant to sit behind a reverse proxy with HTTPS)")
	fs.StringVar(&f.url, "url", "", "the address the registry is reached at, such as https://registry.example.com; empty takes it from each request")
	fs.StringVar(&f.trustedProxies, "trusted-proxies", "", "addresses or CIDRs of reverse proxies whose X-Forwarded-For and X-Forwarded-Proto are believed, separated by commas")
	fs.BoolVar(&f.publicPull, "public-pull", false, "let anyone pull images without signing in")
	fs.StringVar(&f.adminUser, "admin-user", "", "creates this administrator at the start when there is no user yet (with -admin-password)")
	fs.StringVar(&f.adminPassword, "admin-password", "", "password of -admin-user (better set in the environment)")
	fs.StringVar(&f.schedule, "retention-schedule", "0 3 * * *", `when old tags are deleted and unused data removed, as a cron expression ("0 3 * * *": 3:00 every day); "off" never`)
	fs.StringVar(&f.tz, "retention-tz", "", "time zone of the schedule, such as Europe/Berlin; empty is the system's (UTC in the container)")
	fs.IntVar(&f.keep, "retention-keep", -1, "for repositories no stored rule covers: how many of the newest tags to keep; -1 keeps all")
	fs.StringVar(&f.keepTags, "retention-keep-tags", "", "for those repositories: tags that always stay, as patterns separated by commas, such as latest,release-*")
	fs.StringVar(&f.repositories, "retention-repositories", "**", "the repositories -retention-keep applies to, as a pattern")
	fs.BoolVar(&f.dryRun, "retention-dry-run", false, "only log which tags would be deleted")
	fs.DurationVar(&f.grace, "gc-grace", time.Hour, "data younger than this is never removed, so pushes in progress are safe")
	return fs
}

// fallbackRule is the rule from the -retention-* flags, or nil.
func fallbackRule(keep int, repositories, keepTags string) (*store.Rule, error) {
	if keep < 0 {
		return nil, nil
	}
	if err := retention.CheckPattern(repositories); err != nil {
		return nil, fmt.Errorf("-retention-repositories: %w", err)
	}
	tags, err := splitPatterns(keepTags)
	if err != nil {
		return nil, fmt.Errorf("-retention-keep-tags: %w", err)
	}
	return &store.Rule{Repositories: repositories, Keep: &keep, KeepTags: tags}, nil
}

func splitPatterns(v string) ([]string, error) {
	var out []string
	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if err := retention.CheckPattern(p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func runServe(args []string) error {
	var f serveFlags
	fs := serveFlagSet(&f)
	if err := parseFlags(fs, args, os.LookupEnv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("serve takes no arguments, got %q", fs.Args())
	}
	publicURL, err := parsePublicURL(f.url)
	if err != nil {
		return fmt.Errorf("-url: %w", err)
	}
	trusted, err := parseTrustedProxies(f.trustedProxies)
	if err != nil {
		return fmt.Errorf("-trusted-proxies: %w", err)
	}
	if f.grace <= 0 {
		return errors.New("-gc-grace: give a positive duration such as 1h")
	}
	fallback, err := fallbackRule(f.keep, f.repositories, f.keepTags)
	if err != nil {
		return err
	}
	var sched *retention.Schedule
	if f.schedule != "" && f.schedule != "off" {
		loc := time.Local
		if f.tz != "" {
			if loc, err = time.LoadLocation(f.tz); err != nil {
				return fmt.Errorf("-retention-tz: %w", err)
			}
		}
		if sched, err = retention.ParseSchedule(f.schedule, loc); err != nil {
			return fmt.Errorf("-retention-schedule: %w", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o, err := f.common.open(ctx)
	if err != nil {
		return err
	}
	defer o.Close()
	lock, err := lockDataDir(o.data)
	if errors.Is(err, errDataDirInUse) {
		return fmt.Errorf("%s is in use by another dockerregistry serve", o.data)
	}
	if err != nil {
		return err
	}
	defer lock.Close()

	acc, err := access.New(ctx, o.store, o.box)
	if err != nil {
		return err
	}
	if err := firstAdmin(ctx, o.store, acc, f.adminUser, f.adminPassword); err != nil {
		return err
	}
	bs := blobs.Store{D: o.blobs}
	h := &registry.Handler{Store: o.store, Blobs: bs, Access: acc, PublicPull: f.publicPull, URL: publicURL, TrustedProxies: trusted}

	mux := http.NewServeMux()
	mux.Handle("/v2/", h)
	mux.Handle("/v2", h)
	mux.Handle("/token", h)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("ok\n"))
	})
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       3 * time.Minute,
	}
	ln, err := net.Listen("tcp", f.listen)
	if err != nil {
		return fmt.Errorf("-listen: %w", err)
	}
	httpDone := make(chan error, 1)
	go func() { httpDone <- srv.Serve(ln) }()

	jobsDone := make(chan struct{})
	go func() {
		defer close(jobsDone)
		if sched == nil {
			return
		}
		opts := retention.Options{DryRun: f.dryRun, Fallback: fallback, Grace: f.grace}
		for {
			next := sched.Next(time.Now())
			if next.IsZero() {
				slog.Warn("the retention schedule never comes round; no runs are scheduled", "schedule", f.schedule)
				return
			}
			slog.Info("next retention run", "at", next.Format(time.RFC3339))
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(next)):
			}
			rep, err := retention.Run(ctx, o.store, bs, opts)
			if err != nil && ctx.Err() == nil {
				slog.Error("retention run failed", "err", err)
				continue
			}
			slog.Info("retention run finished", "result", rep.String())
		}
	}()

	db := "sqlite"
	if f.database != "" {
		db = "postgres"
	}
	slog.Info("dockerregistry started", "version", version, "data", o.data, "database", db, "storage", f.storage,
		"listen", ln.Addr().String(), "public_pull", f.publicPull)

	var runErr error
	select {
	case <-ctx.Done():
	case err := <-httpDone:
		runErr = fmt.Errorf("listener: %w", err)
	}
	stop()
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	<-jobsDone
	slog.Info("dockerregistry stopped")
	return runErr
}

// firstAdmin creates the administrator from -admin-user and
// -admin-password while there is no user yet; without them it says how to
// make one.
func firstAdmin(ctx context.Context, st *store.Store, acc *access.Service, user, pw string) error {
	n, err := st.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	if user == "" || pw == "" {
		slog.Warn("there is no user yet: create the first administrator with " +
			"\"dockerregistry admin user add -role admin <name>\" (docker exec into the container), " +
			"or start with DOCKERREGISTRY_ADMIN_USER and DOCKERREGISTRY_ADMIN_PASSWORD")
		return nil
	}
	u, err := acc.CreateUser(ctx, user, pw, store.RoleAdmin)
	if err != nil {
		return fmt.Errorf("-admin-user: %w", err)
	}
	slog.Info("created the first administrator", "user", u.Username)
	return nil
}

// parsePublicURL checks -url: http or https, a host, nothing else.
func parsePublicURL(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("%q is not an address like https://registry.example.com", v)
	}
	return u.Scheme + "://" + u.Host, nil
}

// parseTrustedProxies parses -trusted-proxies: CIDRs or single addresses,
// separated by commas.
func parseTrustedProxies(v string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for part := range strings.SplitSeq(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if p, err := netip.ParsePrefix(part); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(part)
		if err != nil {
			return nil, err
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}
