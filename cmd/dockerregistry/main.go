// Command dockerregistry is a private registry for container images: one
// process that speaks the protocol of docker, podman and other OCI clients,
// signs people in, keeps image content in a local directory, S3 or SFTP,
// and deletes old tags on a schedule.
//
//	dockerregistry serve                 run it
//	dockerregistry admin ...             manage users, access tokens and retention rules
//	dockerregistry version               print the version
package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	_ "time/tzdata" // time zones for -retention-tz without a system database
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

const usage = `usage:
  dockerregistry serve [flags]              run the registry
  dockerregistry admin <command> [flags]    manage users, access tokens and retention rules
  dockerregistry version                    print the version

Run "dockerregistry serve -h" or "dockerregistry admin" for details. Every
flag can also be set in the environment as DOCKERREGISTRY_<NAME> (for
example DOCKERREGISTRY_DATA=/data, DOCKERREGISTRY_S3_BUCKET=images); a
flag on the command line wins.
`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "dockerregistry:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("no command given")
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "admin":
		return runAdmin(args[1:], stdin, stdout, stderr)
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "dockerregistry", version)
		return nil
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	}
	fmt.Fprint(stderr, usage)
	return fmt.Errorf("unknown command %q", args[0])
}
