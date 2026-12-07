package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/ownlabs-dev/dockerregistry/internal/access"
	"github.com/ownlabs-dev/dockerregistry/internal/blobs"
	"github.com/ownlabs-dev/dockerregistry/internal/retention"
	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

const adminUsage = `usage: dockerregistry admin <command> [flags] [arguments]

Users (roles: pull reads, push also writes, admin also deletes):
  user add [-role push] [-password-stdin] <name>    add a user; prints a new password unless one is read from stdin
  user list                                         list users
  user role <name> <role>                           change a user's role
  user password [-password-stdin] <name>            set a new password (printed unless read from stdin)
  user remove <name>                                remove a user and their access tokens

Access tokens (use them instead of the password, e.g. for docker login in CI):
  token create [-access pull] [-expires 90d] <user> <token name>   make a token; it is printed once
  token list <user>                                                 list a user's tokens
  token remove <user> <token id>                                    remove a token

Retention (the first rule whose pattern matches a repository decides):
  retention list                                    list the rules in order
  retention add [-keep N | -keep-all] [-keep-tags latest,release-*] <repositories>
                                                    add a rule, such as: retention add -keep 10 'team/**'
  retention remove <rule id>                        remove a rule
  retention run [-dry-run] [-gc-grace 1h]           delete old tags now, then remove unused data
  gc [-dry-run] [-gc-grace 1h]                      only remove unused data (manifests without tags, unused blobs)

Every command also takes the flags that say where the data is (-data,
-database, -storage and the -s3-*/-sftp-* flags), as serve does; in the
container they come from the environment.
`

func runAdmin(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, adminUsage)
		return errors.New("no admin command given")
	}
	cmd := args[0]
	rest := args[1:]
	if cmd != "gc" {
		if len(rest) == 0 {
			fmt.Fprint(stderr, adminUsage)
			return fmt.Errorf("admin %s needs a command", cmd)
		}
		cmd, rest = cmd+" "+rest[0], rest[1:]
	}
	a := &admin{stdin: stdin, out: stdout}
	fs := flag.NewFlagSet("admin "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	a.c.register(fs)
	var (
		role, accessFlag, expires, keepTags string
		pwStdin, keepAll, dryRun            bool
		keep                                int
		grace                               time.Duration
		fbKeep                              int
		fbRepos, fbTags                     string
	)
	switch cmd {
	case "user add":
		fs.StringVar(&role, "role", store.RolePush, "pull, push or admin")
		fs.BoolVar(&pwStdin, "password-stdin", false, "read the password from standard input")
	case "user password":
		fs.BoolVar(&pwStdin, "password-stdin", false, "read the password from standard input")
	case "token create":
		fs.StringVar(&accessFlag, "access", "", "pull, push or admin; empty is the user's role (a token never gets more than its user)")
		fs.StringVar(&expires, "expires", "", "how long the token works, such as 90d or 12h; empty never expires")
	case "retention add":
		fs.IntVar(&keep, "keep", -1, "how many of the newest tags to keep")
		fs.BoolVar(&keepAll, "keep-all", false, "keep every tag of matching repositories (leave them alone)")
		fs.StringVar(&keepTags, "keep-tags", "", "tags that always stay, as patterns separated by commas")
	case "retention run", "gc":
		fs.BoolVar(&dryRun, "dry-run", false, "only report what would be deleted")
		fs.DurationVar(&grace, "gc-grace", time.Hour, "data younger than this is never removed")
		if cmd == "retention run" {
			fs.IntVar(&fbKeep, "retention-keep", -1, "as for serve: for repositories no stored rule covers")
			fs.StringVar(&fbTags, "retention-keep-tags", "", "as for serve")
			fs.StringVar(&fbRepos, "retention-repositories", "**", "as for serve")
			fs.BoolVar(&dryRun, "retention-dry-run", false, "same as -dry-run")
		}
	case "user list", "user role", "user remove", "token list", "token remove", "retention list", "retention remove":
	default:
		fmt.Fprint(stderr, adminUsage)
		return fmt.Errorf("unknown admin command %q", cmd)
	}
	if err := parseFlags(fs, rest, os.LookupEnv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if grace < 0 || (grace == 0 && (cmd == "gc" || cmd == "retention run")) {
		return errors.New("-gc-grace: give a positive duration such as 1h (1s to remove everything that is unused)")
	}
	argv := fs.Args()
	need := map[string]int{"user add": 1, "user list": 0, "user role": 2, "user password": 1, "user remove": 1,
		"token create": 2, "token list": 1, "token remove": 2, "retention list": 0, "retention add": 1,
		"retention remove": 1, "retention run": 0, "gc": 0}[cmd]
	if len(argv) != need {
		return fmt.Errorf("admin %s takes %d argument(s), got %d (flags go before the arguments)", cmd, need, len(argv))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o, err := a.c.open(ctx)
	if err != nil {
		return err
	}
	defer o.Close()
	a.st = o.store
	if strings.HasPrefix(cmd, "user") || strings.HasPrefix(cmd, "token") {
		if a.acc, err = access.New(ctx, o.store, o.box); err != nil {
			return err
		}
	}
	bs := blobs.Store{D: o.blobs}

	switch cmd {
	case "user add":
		pw, generated, err := a.password(pwStdin)
		if err != nil {
			return err
		}
		u, err := a.acc.CreateUser(ctx, argv[0], pw, role)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "added %s with the role %s\n", u.Username, u.Role)
		if generated {
			fmt.Fprintf(a.out, "password: %s\n(shown once; sign in with docker login)\n", pw)
		}
	case "user list":
		users, err := a.st.Users(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tROLE\tADDED")
		for _, u := range users {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", u.Username, u.Role, u.CreatedAt.Format(time.DateOnly))
		}
		tw.Flush()
	case "user role":
		u, err := a.st.UserByName(ctx, strings.ToLower(argv[0]))
		if err != nil {
			return err
		}
		if err := a.st.SetRole(ctx, u.ID, argv[1]); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "%s now has the role %s\n", u.Username, argv[1])
	case "user password":
		pw, generated, err := a.password(pwStdin)
		if err != nil {
			return err
		}
		if err := a.acc.SetPassword(ctx, argv[0], pw); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "set a new password for %s\n", argv[0])
		if generated {
			fmt.Fprintf(a.out, "password: %s\n(shown once)\n", pw)
		}
	case "user remove":
		if err := a.acc.DeleteUser(ctx, argv[0]); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "removed %s\n", argv[0])
	case "token create":
		d, err := parseDays(expires)
		if err != nil {
			return fmt.Errorf("-expires: %w", err)
		}
		t, err := a.acc.CreateToken(ctx, argv[0], argv[1], accessFlag, d)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "token %s (%s) for %s with access %s\n", t.ID, t.Name, argv[0], t.Access)
		if t.ExpiresAt != nil {
			fmt.Fprintf(a.out, "expires %s\n", t.ExpiresAt.Format(time.RFC3339))
		}
		fmt.Fprintf(a.out, "%s\n(shown once; use it as the password: docker login -u %s)\n", t.Secret, strings.ToLower(argv[0]))
	case "token list":
		u, err := a.st.UserByName(ctx, strings.ToLower(argv[0]))
		if err != nil {
			return err
		}
		tokens, err := a.st.Tokens(ctx, u.ID)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tACCESS\tCREATED\tLAST USED\tEXPIRES")
		for _, t := range tokens {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, t.Access, t.CreatedAt.Format(time.DateOnly),
				orNever(t.LastUsedAt), orNever(t.ExpiresAt))
		}
		tw.Flush()
	case "token remove":
		u, err := a.st.UserByName(ctx, strings.ToLower(argv[0]))
		if err != nil {
			return err
		}
		if err := a.st.DeleteToken(ctx, u.ID, argv[1]); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "removed token %s\n", argv[1])
	case "retention list":
		rules, err := a.st.Rules(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tREPOSITORIES\tKEEP\tALWAYS KEEP")
		for _, r := range rules {
			k := "all"
			if r.Keep != nil {
				k = strconv.Itoa(*r.Keep)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, r.Repositories, k, strings.Join(r.KeepTags, ","))
		}
		tw.Flush()
	case "retention add":
		if err := retention.CheckPattern(argv[0]); err != nil {
			return err
		}
		tags, err := splitPatterns(keepTags)
		if err != nil {
			return fmt.Errorf("-keep-tags: %w", err)
		}
		r := store.Rule{Repositories: argv[0], KeepTags: tags}
		switch {
		case keepAll && keep >= 0:
			return errors.New("give either -keep or -keep-all")
		case keepAll:
		case keep >= 0:
			r.Keep = &keep
		default:
			return errors.New("say how many tags to keep with -keep N, or -keep-all")
		}
		r, err = a.st.AddRule(ctx, r)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "added rule %s\n", r.ID)
	case "retention remove":
		if err := a.st.DeleteRule(ctx, argv[0]); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "removed rule %s\n", argv[0])
	case "retention run":
		fallback, err := fallbackRule(fbKeep, fbRepos, fbTags)
		if err != nil {
			return err
		}
		rep, err := retention.Run(ctx, a.st, bs, retention.Options{DryRun: dryRun, Fallback: fallback, Grace: grace})
		if err != nil {
			return err
		}
		fmt.Fprintln(a.out, prefixDry(dryRun)+rep.String())
	case "gc":
		rep, err := retention.CollectGarbage(ctx, a.st, bs, retention.Options{DryRun: dryRun, Grace: grace})
		if err != nil {
			return err
		}
		fmt.Fprintln(a.out, prefixDry(dryRun)+rep.String())
	}
	return nil
}

type admin struct {
	c     common
	st    *store.Store
	acc   *access.Service
	stdin io.Reader
	out   io.Writer
}

func prefixDry(dry bool) string {
	if dry {
		return "dry run, nothing deleted: "
	}
	return ""
}

func orNever(t *time.Time) string {
	if t == nil {
		return "never"
	}
	return t.Format(time.DateOnly)
}

// password reads a password from stdin or makes a new one.
func (a *admin) password(fromStdin bool) (pw string, generated bool, err error) {
	if !fromStdin {
		return strings.ToLower(rand.Text()), true, nil
	}
	line, err := bufio.NewReader(a.stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	pw = strings.TrimRight(line, "\r\n")
	if pw == "" {
		return "", false, errors.New("no password on standard input")
	}
	return pw, false, nil
}

// parseDays parses a duration that may also be given in days ("90d").
func parseDays(v string) (time.Duration, error) {
	if v == "" {
		return 0, nil
	}
	if n, ok := strings.CutSuffix(v, "d"); ok {
		d, err := strconv.Atoi(n)
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("%q is not a number of days", v)
		}
		return time.Duration(d) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not a duration such as 90d or 12h", v)
	}
	return d, nil
}
