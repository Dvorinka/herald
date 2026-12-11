// Command herald is the herald email control plane.
//
//	herald serve                    run the API
//	herald migrate up|down|status   manage the database schema
//	herald init <slug> [name]       create the first project and print its API key once
//
// Configuration comes from the environment; see .env.example.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/api"
	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/outbox"
	mailprovider "github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/retention"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/webhook"
	"github.com/Dvorinka/herald/migrations"
)

const usage = `usage:
  herald serve                    run the API
  herald migrate up|down|status   manage the database schema
  herald init <slug> [name]       create the first project and print its API key once
  herald storage-migrate [dry-run] move bytea bodies (inbound raw, attachments) to the S3 store
  herald storage-gc [dry-run] [--grace 24h] delete stored objects no row references`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "herald:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.logLevel}))

	pool, err := pgxpool.New(ctx, cfg.databaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	switch args[0] {
	case "serve":
		return serve(ctx, cfg, log, pool)
	case "migrate":
		return migrate(ctx, args[1:], pool, stdout)
	case "init":
		return initProject(ctx, args[1:], pool, stdout, cfg)
	case "storage-migrate":
		return storageMigrate(ctx, cfg, args[1:], pool, stdout)
	case "storage-gc":
		return storageGC(ctx, cfg, args[1:], pool, stdout)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

func outboundProvider(cfg config) (mailprovider.Provider, error) {
	switch cfg.provider {
	case "ses":
		return mailprovider.NewSES(cfg.sesRegion, cfg.awsAccess, cfg.awsSecret)
	case "smtp":
		return mailprovider.NewSMTP("smtp", mailprovider.SMTPConfig{
			Host: cfg.smtpHost, Port: cfg.smtpPort, Username: cfg.smtpUser, Password: cfg.smtpPass, Security: cfg.smtpSecurity,
		})
	case "":
		return nil, errors.New("HERALD_OUTBOUND_PROVIDER is not set; choose ses or smtp (see .env.example)")
	default:
		return nil, fmt.Errorf("HERALD_OUTBOUND_PROVIDER %q: use ses or smtp", cfg.provider)
	}
}

// blobStore builds the object store from env: nil in the default postgres
// mode, where bodies stay in bytea columns.
func blobStore(cfg config) (blobstore.Store, error) {
	if cfg.storage != "s3" {
		return nil, nil
	}
	return blobstore.NewS3(blobstore.Config{
		Endpoint: cfg.s3Endpoint, Region: cfg.s3Region, Bucket: cfg.s3Bucket,
		AccessKey: cfg.s3AccessKey, SecretKey: cfg.s3SecretKey, Prefix: cfg.s3Prefix,
	})
}

func storageMigrate(ctx context.Context, cfg config, args []string, pool *pgxpool.Pool, stdout io.Writer) error {
	dryRun := false
	for _, a := range args {
		if a == "dry-run" {
			dryRun = true
		} else {
			return fmt.Errorf("unknown storage-migrate argument %q\n%s", a, usage)
		}
	}
	blobs, err := blobStore(cfg)
	if err != nil {
		return err
	}
	if blobs == nil {
		return errors.New("HERALD_STORAGE=s3 (with bucket and credentials) is required to migrate bodies to object storage")
	}
	res, err := store.New(pool).MigrateBlobs(ctx, blobs, dryRun)
	if err != nil {
		return err
	}
	verb := "migrated"
	if dryRun {
		verb = "would migrate"
	}
	fmt.Fprintf(stdout, "%s %d inbound raw bodies and %d attachment bodies to object storage (%d skipped)\n", verb, res.Inbound, res.Attachments, res.Skipped)
	return nil
}

func storageGC(ctx context.Context, cfg config, args []string, pool *pgxpool.Pool, stdout io.Writer) error {
	dryRun := false
	grace := 24 * time.Hour
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "dry-run":
			dryRun = true
		case a == "--grace":
			i++
			if i >= len(args) {
				return fmt.Errorf("storage-gc --grace needs a duration\n%s", usage)
			}
			d, err := time.ParseDuration(args[i])
			if err != nil {
				return fmt.Errorf("storage-gc --grace %q: %w", args[i], err)
			}
			grace = d
		case strings.HasPrefix(a, "--grace="):
			d, err := time.ParseDuration(strings.TrimPrefix(a, "--grace="))
			if err != nil {
				return fmt.Errorf("storage-gc %s: %w", a, err)
			}
			grace = d
		default:
			return fmt.Errorf("unknown storage-gc argument %q\n%s", a, usage)
		}
	}
	blobs, err := blobStore(cfg)
	if err != nil {
		return err
	}
	if blobs == nil {
		return errors.New("HERALD_STORAGE=s3 (with bucket and credentials) is required to sweep orphan objects")
	}
	res, err := store.New(pool, store.WithBlobStore(blobs)).SweepOrphanObjects(ctx, grace, dryRun)
	if err != nil {
		return err
	}
	verb, n := "deleted", res.Deleted
	if dryRun {
		verb, n = "would delete", res.Candidates
	}
	fmt.Fprintf(stdout, "%s %d orphan objects (%d listed, %d failed)\n", verb, n, res.Listed, res.Failed)
	if res.Failed > 0 {
		return fmt.Errorf("%d object deletes failed", res.Failed)
	}
	return nil
}

func serve(ctx context.Context, cfg config, log *slog.Logger, pool *pgxpool.Pool) error {
	if pending, err := migrations.Pending(ctx, pool); err == nil && pending {
		log.Warn("database needs migrating; /readyz stays 503 until `herald migrate up` runs")
	}
	key, err := secret.ParseKey(cfg.secretKey)
	if err != nil {
		return err
	}
	provider, err := outboundProvider(cfg)
	if err != nil {
		return err
	}
	webhookGuard, err := netguard.New(cfg.webhookPrivateAllowlist)
	if err != nil {
		return err
	}
	blobs, err := blobStore(cfg)
	if err != nil {
		return err
	}
	st := store.New(pool, store.WithBlobStore(blobs))
	go outbox.NewWorker(st, provider, log, key).Run(ctx)
	go webhook.NewDispatcher(st, log, key, webhookGuard).Run(ctx)
	go retention.New(st, log).Run(ctx)
	srv := &http.Server{
		Addr:              cfg.addr,
		Handler:           api.New(api.Deps{Log: log, DB: pool, Store: st, SecretKey: key, InboundMaxBytes: cfg.inboundMaxBytes, WebhookGuard: webhookGuard, OutboundProvider: provider.Name()}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.addr)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

func migrate(ctx context.Context, args []string, pool *pgxpool.Pool, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New(usage)
	}
	p, err := migrations.Provider(pool)
	if err != nil {
		return err
	}
	defer p.Close()
	switch args[0] {
	case "up":
		res, err := p.Up(ctx)
		for _, r := range res {
			fmt.Fprintf(stdout, "applied %s (%s)\n", r.Source.Path, r.Duration.Round(time.Millisecond))
		}
		if err == nil && len(res) == 0 {
			fmt.Fprintln(stdout, "already up to date")
		}
		return err
	case "down":
		r, err := p.Down(ctx)
		if r != nil {
			fmt.Fprintf(stdout, "rolled back %s\n", r.Source.Path)
		}
		return err
	case "status":
		all, err := p.Status(ctx)
		for _, s := range all {
			fmt.Fprintf(stdout, "%-8s %s\n", s.State, s.Source.Path)
		}
		return err
	default:
		return fmt.Errorf("unknown migrate command %q\n%s", args[0], usage)
	}
}

var slug = regexp.MustCompile(`^[a-z0-9-]{1,63}$`)

func initProject(ctx context.Context, args []string, pool *pgxpool.Pool, stdout io.Writer, cfg config) error {
	if len(args) < 1 || len(args) > 2 || !slug.MatchString(args[0]) {
		return errors.New("init needs a slug of lowercase letters, digits and dashes, like `herald init acme \"Acme Inc\"`")
	}
	name := args[0]
	if len(args) == 2 && args[1] != "" {
		name = args[1]
	}
	p, _, key, err := store.New(pool).CreateProject(ctx, args[0], name, []apikey.Scope{apikey.Admin})
	if err != nil {
		return err
	}
	if _, err := store.New(pool).SetRetention(ctx, p.ID, store.Retention{InboundDays: cfg.retentionInboundDays, OutboundDays: cfg.retentionOutboundDays}); err != nil {
		return fmt.Errorf("set retention defaults: %w", err)
	}
	fmt.Fprintf(stdout, "Created project %s (%s).\n\nIts admin API key, shown this once. Store it now:\n\n  %s\n\n", p.Slug, p.ID, key)
	return nil
}
