package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ownlabs-dev/depot"
	"github.com/ownlabs-dev/depot/local"
	"github.com/ownlabs-dev/depot/s3"
	"github.com/ownlabs-dev/depot/sftp"
	"github.com/ownlabs-dev/panzerschrank"

	"github.com/ownlabs-dev/dockerregistry/internal/store"
)

// envName is the environment variable of a flag: DOCKERREGISTRY_ and the
// flag's name in upper case with "-" as "_" (-s3-bucket:
// DOCKERREGISTRY_S3_BUCKET).
func envName(flagName string) string {
	return "DOCKERREGISTRY_" + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

// parseFlags sets every flag of fs from its environment variable first and
// then parses args, so a flag on the command line wins over the
// environment.
func parseFlags(fs *flag.FlagSet, args []string, lookup func(string) (string, bool)) error {
	var err error
	fs.VisitAll(func(f *flag.Flag) {
		if err != nil {
			return
		}
		if v, ok := lookup(envName(f.Name)); ok {
			if e := f.Value.Set(v); e != nil {
				err = fmt.Errorf("%s: %w", envName(f.Name), e)
			}
		}
	})
	if err != nil {
		return err
	}
	return fs.Parse(args)
}

// Layout of the data directory.
const (
	dbFile = "dockerregistry.db" // the SQLite database, unless -database names Postgres
	// lockFile is held (flock) by serve, so two never use one data
	// directory.
	lockFile = "dockerregistry.lock"
	// blobDir holds image content with -storage local (the default).
	blobDir = "blobs"
)

// common are the flags of serve and of the admin commands: where the data
// is.
type common struct {
	data, database, storage string

	s3Endpoint, s3Region, s3Bucket, s3Prefix, s3AccessKey, s3SecretKey string
	s3PathStyle                                                        bool

	sftpAddr, sftpUser, sftpPassword, sftpKeyFile, sftpHostKey, sftpRoot string
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.data, "data", "/data", "data directory: the secret key, the SQLite database and, with -storage local, the image content")
	fs.StringVar(&c.database, "database", "", "Postgres to keep users, tags and rules in, as postgres://user:password@host:5432/name?sslmode=require; empty keeps them in SQLite in the data directory")
	fs.StringVar(&c.storage, "storage", "local", "where image content is kept: local (the data directory), s3 (S3 or S3-compatible object storage) or sftp (an SFTP server, such as a storage box)")
	fs.StringVar(&c.s3Endpoint, "s3-endpoint", "", "address of S3-compatible storage, such as https://fsn1.your-objectstorage.com; empty is Amazon S3")
	fs.StringVar(&c.s3Region, "s3-region", "us-east-1", "region of the bucket")
	fs.StringVar(&c.s3Bucket, "s3-bucket", "", "bucket for the image content")
	fs.StringVar(&c.s3Prefix, "s3-prefix", "", "folder inside the bucket, so several registries can share one")
	fs.StringVar(&c.s3AccessKey, "s3-access-key", "", "access key id")
	fs.StringVar(&c.s3SecretKey, "s3-secret-key", "", "secret access key (better set in the environment than on the command line)")
	fs.BoolVar(&c.s3PathStyle, "s3-path-style", false, "put the bucket into the path of addresses instead of the host name (needed by MinIO)")
	fs.StringVar(&c.sftpAddr, "sftp-addr", "", "SFTP server as host or host:port, such as u12345.your-storagebox.de:23")
	fs.StringVar(&c.sftpUser, "sftp-user", "", "SFTP user name")
	fs.StringVar(&c.sftpPassword, "sftp-password", "", "SFTP password (better set in the environment), or use -sftp-key-file")
	fs.StringVar(&c.sftpKeyFile, "sftp-key-file", "", "file with the private SSH key for SFTP")
	fs.StringVar(&c.sftpHostKey, "sftp-host-key", "", "the server's public host key, as ssh-keyscan prints it (required: it proves the server is the right one)")
	fs.StringVar(&c.sftpRoot, "sftp-root", "", "directory on the SFTP server for the image content; it must exist")
}

// prepareDataDir creates the data directory. It holds the secret key, so
// it is made 0700 when our user owns it. It may be a volume someone else
// created (mounted as root, with our user allowed to write): then a
// warning says so.
func prepareDataDir(data string) error {
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	fi, err := os.Stat(data)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) == os.Getuid() {
		if fi.Mode().Perm() != 0o700 {
			return os.Chmod(data, 0o700)
		}
		return nil
	}
	if fi.Mode().Perm()&0o077 != 0 {
		slog.Warn("the data directory belongs to another user and others may enter it; consider making it owned by the user the registry runs as with mode 0700",
			"dir", data, "mode", fs.FileMode(fi.Mode().Perm()).String())
	}
	return nil
}

// errDataDirInUse: another process holds the data directory's lock.
var errDataDirInUse = errors.New("another registry process uses this data directory")

// lockDataDir takes the lock of the data directory, which must exist.
func lockDataDir(data string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(data, lockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errDataDirInUse
		}
		return nil, fmt.Errorf("lock %s: %w", data, err)
	}
	return f, nil
}

// opened is what the common flags lead to.
type opened struct {
	data  string
	store *store.Store
	box   *panzerschrank.Box
	blobs depot.Store
}

func (o *opened) Close() {
	if c, ok := o.blobs.(interface{ Close() error }); ok {
		c.Close()
	}
	o.store.Close()
}

// open prepares the data directory and opens the database, the secret key
// and the storage for image content.
func (c *common) open(ctx context.Context) (*opened, error) {
	data, err := filepath.Abs(c.data)
	if err != nil {
		return nil, err
	}
	if err := prepareDataDir(data); err != nil {
		return nil, err
	}
	var st *store.Store
	switch {
	case c.database == "":
		st, err = store.OpenSQLite(filepath.Join(data, dbFile))
	case strings.HasPrefix(c.database, "postgres://"), strings.HasPrefix(c.database, "postgresql://"):
		st, err = store.OpenPostgres(c.database)
	default:
		return nil, errors.New("-database must be empty (SQLite in the data directory) or a postgres:// URL")
	}
	if err != nil {
		return nil, err
	}
	box, err := panzerschrank.OpenKeyFile(filepath.Join(data, panzerschrank.KeyFile))
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("secret key: %w", err)
	}
	bs, err := c.openStorage(ctx, data)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("-storage %s: %w", c.storage, err)
	}
	return &opened{data: data, store: st, box: box, blobs: bs}, nil
}

func (c *common) openStorage(ctx context.Context, data string) (depot.Store, error) {
	switch c.storage {
	case "local", "":
		dir := filepath.Join(data, blobDir)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		return local.New(dir)
	case "s3":
		if c.s3Bucket == "" {
			return nil, errors.New("set -s3-bucket (DOCKERREGISTRY_S3_BUCKET)")
		}
		return s3.New(s3.Config{Endpoint: c.s3Endpoint, Region: c.s3Region, Bucket: c.s3Bucket, PathStyle: c.s3PathStyle,
			Prefix: strings.Trim(c.s3Prefix, "/"), AccessKeyID: c.s3AccessKey, SecretAccessKey: c.s3SecretKey})
	case "sftp":
		cfg := sftp.Config{Addr: c.sftpAddr, User: c.sftpUser, Password: c.sftpPassword, Root: c.sftpRoot}
		if c.sftpHostKey != "" {
			for line := range strings.SplitSeq(c.sftpHostKey, "\n") {
				if line = strings.TrimSpace(line); line != "" {
					cfg.HostKeys = append(cfg.HostKeys, line)
				}
			}
		}
		if c.sftpKeyFile != "" {
			key, err := os.ReadFile(c.sftpKeyFile)
			if err != nil {
				return nil, err
			}
			cfg.PrivateKey = key
		}
		return sftp.New(ctx, cfg)
	}
	return nil, errors.New("give local, s3 or sftp")
}
