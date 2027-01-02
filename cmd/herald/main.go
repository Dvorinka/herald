// Command herald is the herald email control plane.
//
//	herald serve [--no-worker]      run the API, plus the background workers
//	                                unless --no-worker is given
//	herald worker                   run only the background workers (outbox
//	                                drain + webhook dispatcher), no HTTP listener
//	herald migrate up|down|status   manage the database schema
//	herald init [slug] [name]       create a workspace/project (default: "default") and print its API key once
//	herald config check             validate env config (no database needed)
//	herald send --from .. --to ..   queue one email via the API (HERALD_API_URL, HERALD_API_KEY)
//	herald events tail [--subject]  follow the event log
//	herald webhooks replay <id>     replay matching deliveries in bulk
//	herald backup verify [--json]   read-only post-restore checks (see docs/backup.md)
//	herald doctor direct            preflight checks for direct delivery (port 25, rDNS, HELO, SPF, DKIM, blocklists)
//
// Configuration comes from the environment; see .env.example.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/crypto/acme/autocert"

	"github.com/Dvorinka/herald/internal/alerts"
	"github.com/Dvorinka/herald/internal/api"
	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/auditforwarder"
	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/broadcast"
	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/domainhealth"
	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/gmailpoll"
	"github.com/Dvorinka/herald/internal/graphpoll"
	imapSource "github.com/Dvorinka/herald/internal/imap"
	"github.com/Dvorinka/herald/internal/jmppoll"
	"github.com/Dvorinka/herald/internal/mailguninbox"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/outbox"
	"github.com/Dvorinka/herald/internal/postmaster"
	"github.com/Dvorinka/herald/internal/pqc"
	mailprovider "github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/pushworker"
	"github.com/Dvorinka/herald/internal/retention"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/settings"
	"github.com/Dvorinka/herald/internal/smsworker"
	"github.com/Dvorinka/herald/internal/smtpd"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/submission"
	"github.com/Dvorinka/herald/internal/telemetry"
	"github.com/Dvorinka/herald/internal/voiceworker"
	"github.com/Dvorinka/herald/internal/webhook"
	"github.com/Dvorinka/herald/migrations"
)

// version is stamped at release time via
// -ldflags "-X main.version=<tag>" (GoReleaser and the container build);
// see docs/packaging.md.
var version = "dev"

const usage = `usage:
  herald serve [--no-worker]      run the API (and background workers, unless --no-worker)
  herald worker                   run only the background workers
  herald migrate up|down|status   manage the database schema
  herald init [slug] [name]       create a workspace/project (default: "default") and print its API key once
  herald storage-migrate [dry-run] [--yes]          move bytea bodies (inbound raw, attachments) to the S3 store
  herald storage-migrate reverse [dry-run] [--yes]  move object-backed bodies back to bytea (then delete the objects)
  herald storage-migrate forward [dry-run] [--yes]  same as the plain form
  herald storage-gc [dry-run] [--yes] [--grace 24h] delete stored objects no row references
  herald import resend <slug> [--dry-run]
                                  import domains from a Resend account (RESEND_API_KEY)
  herald config check             validate env config (no database needed)
  herald send --from A --to B --subject S --text T   queue one email via the API
  herald events tail [--subject ID] [--type T] [--once]   follow the event log (SSE stream)
  herald keys list|create --name N --scopes S|revoke ID   manage API keys
  herald replay <delivery-id>       re-queue a webhook delivery
  herald webhooks replay <endpoint-id> [--status failed] [--after RFC3339] [--before RFC3339] [--dry-run]   replay matching deliveries in bulk
  herald domains list|create --name N|records <id>|verify <id>   manage domains
  herald providers list   list mail providers
  herald warmup list|create --scope ip|domain --target T|update <id>|delete <id>   manage direct-delivery warm-up schedules
  herald inbound list|raw <id>|reprocess <id>   inspect inbound mail
  herald suppressions list|add --reason R (--address A|--domain D)|remove <id>   manage suppressions
  herald sms list|send --body B (--to N|--in-reply-to ID)   manage SMS messages
  herald push list|send --subscription-id ID --title T --body B   manage push messages
  herald verifications list|send --channel email|sms|voice --to DEST|check <id> --code C|cancel <id>   manage OTP verifications
  herald voice calls list|get <id>|create --to N --tts-text T|--audio-url U [--sender-id ID] [--from A] [--idempotency-key K]|cancel <id>   manage outbound voice calls
  herald voice senders list|get <id>|create --kind twilio|telnyx|plivo|http --name N --from-number +E164 [--config JSON] [--credentials JSON]|update <id>|delete <id>   manage voice senders
  herald voice inbound list|get <id>   inspect inbound voice calls
  herald backup verify [--json] [--sample N]   read-only backup/restore checks (docs/backup.md)
  herald backup seal --public-key K [--in F] [--out F]     encrypt a backup with hybrid PQ HPKE (MLKEM768-X25519)
  herald backup open --private-key @F [--in F] [--out F]   decrypt an hpqs1: PQ backup archive
  herald secrets rotate [--dry-run]           re-encrypt sealed values under the active HERALD_SECRET_KEYS key
  herald secrets pq-keygen [--type hpke|mldsa65] [--json]  generate post-quantum backup or signing keys
  herald doctor [--json]          check server reachability and API-key auth
  herald doctor pq [--json] [--target host:port]           verify runtime PQ crypto, TLS mode, and optional peer handshake
  herald doctor direct [--json] [--offline] [--domain D] [--helo H] [--ip IP]   preflight checks for direct delivery (docs/transports.md)
  herald doctor mx [--json] [--domain D] [--mx-host H] [--addr host:port]       preflight checks for inbound SMTP MX (docs/transports.md)
  herald schema [noun] [verb] [--output json|yaml|table]  dump machine-readable CLI schema (offline)
  herald status [--project SLUG] [--output json|yaml|table]  combined health, queue, bootstrap, and PQ posture snapshot
  herald setup --url URL [--profile NAME] [--project SLUG] [--key-stdin] [--non-interactive]  guided CLI setup
  herald webhooks listen --forward <local-url> [--secret S] [--type T] [--once]  forward live SSE events locally
  herald login [--url URL] [--profile NAME]   save a server profile (token from HERALD_API_KEY or stdin)
  herald profiles list|use NAME|remove NAME [--yes]   manage saved server profiles
  herald emails|domains|inbound|events|webhooks|templates|contacts|segments|topics|broadcasts|triggers|sms|push|verifications|voice|providers|warmup|suppressions|audit|instance|settings|analytics|deliverability|projects|keys|search <verb> ...   API commands (see herald <noun> <verb> --help)
  herald completion bash|zsh|fish  print shell completion
  herald mcp install <claude|codex|cursor|opencode|vscode>   write the MCP client config (preview first)
  herald mcp serve                run the stdio MCP server from this binary
  herald version                  print the binary version`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "herald:", err)
		os.Exit(exitCodeOf(err))
	}
}

func extractProfileFlag(args []string) ([]string, string, error) {
	out := make([]string, 0, len(args))
	profile := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--profile":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return nil, "", exitErr(exitUsage, errors.New("--profile needs a value"))
			}
			i++
			profile = args[i]
		case strings.HasPrefix(a, "--profile="):
			profile = strings.TrimPrefix(a, "--profile=")
		default:
			out = append(out, a)
		}
	}
	return out, profile, nil
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	if len(args) == 0 {
		return exitErr(exitUsage, errors.New(usage))
	}
	if args[0] == "help" || helpFlagRequested(args) || trailingHelpRequested(args) {
		return printCLIHelp(args, stdout)
	}
	if args[0] != "login" && args[0] != "profiles" {
		cleaned, profile, err := extractProfileFlag(args)
		if err != nil {
			return err
		}
		args = cleaned
		if profile != "" {
			cliProfileOverride = profile
		}
		defer func() { cliProfileOverride = "" }()
	}
	if args[0] == "version" || args[0] == "--version" || args[0] == "-V" {
		return runVersion(args, stdout)
	}
	// Operator commands that talk to a running server (or only validate
	// config) must not require a database connection.
	switch args[0] {
	case "config":
		if len(args) == 2 && args[1] == "check" {
			return configCheck(getenv, stdout)
		}
		return exitErr(exitUsage, fmt.Errorf("unknown config command %q\n%s", strings.Join(args[1:], " "), usage))
	case "healthcheck":
		return healthcheckCLI(getenv)
	case "login":
		return loginCLI(ctx, args[1:], getenv, stdout, nil)
	case "profiles":
		return profilesCLI(ctx, args[1:], getenv, stdout)
	case "completion":
		return completionCLI(args[1:], stdout)
	case "mcp":
		return mcpCLI(ctx, args[1:], getenv, stdout)
	case "doctor":
		return doctorCLI(ctx, args[1:], getenv, stdout)
	case "schema":
		return schemaCLI(args[1:], stdout)
	case "status":
		return statusCLI(ctx, args[1:], getenv, stdout, nil)
	case "setup":
		return setupCLI(ctx, args[1:], getenv, stdout, nil)
	case "secrets":
		if len(args) >= 2 && args[1] == "pq-keygen" {
			return pqKeygenCLI(args[2:], stdout)
		}
	case "backup":
		if len(args) >= 2 && args[1] == "seal" {
			return backupSealCLI(args[2:], stdout)
		}
		if len(args) >= 2 && args[1] == "open" {
			return backupOpenCLI(args[2:], stdout)
		}
	case "audit":
		if len(args) >= 2 && args[1] == "verify-checkpoint" {
			return auditVerifyCheckpointCLI(args[2:], stdout)
		}
	case "send":
		return sendCLI(ctx, args[1:], getenv, stdout, nil)
	case "settings":
		if handled, err := settingsCLI(ctx, args[1:], getenv, stdout, nil); handled {
			return err
		}
	}
	// `events tail` streams SSE; all other coverage commands use the
	// OpenAPI-driven generic CLI (which returns false for unmatched
	// commands and non-agent operator commands).
	if len(args) >= 2 && args[0] == "events" && args[1] == "tail" {
		return eventsTail(ctx, args[1:], getenv, stdout, nil)
	}
	if handled, err := runGenericCLI(ctx, args, getenv, stdout, nil); handled {
		return err
	}
	switch args[0] {
	case "events":
		return eventsTail(ctx, args[1:], getenv, stdout, nil)
	case "keys":
		return keysCLI(ctx, args[1:], getenv, stdout, nil)
	case "replay":
		return replayCLI(ctx, args[1:], getenv, stdout, nil)
	case "webhooks":
		return webhooksCLI(ctx, args[1:], getenv, stdout, nil)
	case "domains":
		return domainsCLI(ctx, args[1:], getenv, stdout, nil)
	case "providers":
		return providersCLI(ctx, args[1:], getenv, stdout, nil)
	case "warmup":
		return warmupCLI(ctx, args[1:], getenv, stdout, nil)
	case "inbound":
		return inboundCLI(ctx, args[1:], getenv, stdout, nil)
	case "suppressions":
		return suppressionsCLI(ctx, args[1:], getenv, stdout, nil)
	case "sms":
		return smsCLI(ctx, args[1:], getenv, stdout, nil)
	case "push":
		return pushCLI(ctx, args[1:], getenv, stdout, nil)
	case "verifications":
		return verificationsCLI(ctx, args[1:], getenv, stdout, nil)
	case "voice":
		return voiceCLI(ctx, args[1:], getenv, stdout, nil)
	}
	switch args[0] {
	case "serve", "worker", "migrate", "init", "storage-migrate", "storage-gc", "import", "backup", "secrets":
	default:
		return exitErr(exitUsage, fmt.Errorf("unknown command %q\n%s", args[0], usage))
	}
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	pqc.SetDefaultTLSMode(cfg.tlsPQMode)
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.logLevel}))

	pool, err := newPool(ctx, cfg)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	switch args[0] {
	case "serve":
		noWorker, err := serveFlags(args[1:])
		if err != nil {
			return err
		}
		effectiveCfg := applyInstanceOverridesOnBoot(ctx, pool, cfg, getenv, log)
		tp, shutdownTracing := setupTracing(ctx, effectiveCfg, log)
		defer shutdownTracing()
		return serve(ctx, effectiveCfg, log, pool, noWorker, tp, getenv)
	case "worker":
		if len(args) > 1 {
			return fmt.Errorf("unknown worker argument %q\n%s", args[1], usage)
		}
		effectiveCfg := applyInstanceOverridesOnBoot(ctx, pool, cfg, getenv, log)
		tp, shutdownTracing := setupTracing(ctx, effectiveCfg, log)
		defer shutdownTracing()
		return worker(ctx, effectiveCfg, log, pool, tp)
	case "migrate":
		return migrate(ctx, args[1:], pool, stdout)
	case "init":
		return initProject(ctx, args[1:], pool, stdout, cfg)
	case "storage-migrate":
		return storageMigrate(ctx, cfg, args[1:], pool, stdout)
	case "storage-gc":
		return storageGC(ctx, cfg, args[1:], pool, stdout)
	case "import":
		return importResend(ctx, args[1:], cfg, store.New(pool), stdout)
	case "backup":
		return backupCLI(ctx, cfg, args[1:], pool, stdout)
	case "secrets":
		return secretsCLI(ctx, cfg, args[1:], pool, stdout)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

// newPool opens the serve/worker pool, applying the optional
// HERALD_DB_MAX_CONNS / HERALD_DB_MIN_CONNS sizing (0 keeps the
// pgxpool defaults). Small hosts can cap the pool well below the
// pgx default instead of competing with Postgres' own defaults.
func newPool(ctx context.Context, cfg config) (*pgxpool.Pool, error) {
	if cfg.dbMaxConns == 0 && cfg.dbMinConns == 0 {
		return pgxpool.New(ctx, cfg.databaseURL)
	}
	pcfg, err := pgxpool.ParseConfig(cfg.databaseURL)
	if err != nil {
		return nil, err
	}
	if cfg.dbMaxConns > 0 {
		pcfg.MaxConns = cfg.dbMaxConns
	}
	if cfg.dbMinConns > 0 {
		pcfg.MinConns = cfg.dbMinConns
	}
	return pgxpool.NewWithConfig(ctx, pcfg)
}

// mxACME builds the autocert manager for the MX listener's
// certificate (TLS-ALPN challenge on the MX port itself; no port 80
// listener, no http-01). The host policy admits only the configured
// MX domain, and certificates persist in the cache dir (0700).
func mxACME(domain, cacheDir string) (*autocert.Manager, error) {
	if cacheDir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, err
		}
		cacheDir = filepath.Join(base, "herald", "acme")
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, err
	}
	return &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(domain),
		Cache:      autocert.DirCache(cacheDir),
	}, nil
}

func outboundProvider(cfg config) (mailprovider.Provider, error) {
	guard, err := netguard.New(cfg.webhookPrivateAllowlist)
	if err != nil {
		return nil, err
	}
	return outboundProviderWithGuard(cfg, guard)
}

func outboundProviderWithGuard(cfg config, guard *netguard.Guard) (mailprovider.Provider, error) {
	switch cfg.provider {
	case "ses":
		return mailprovider.NewSES(cfg.sesRegion, cfg.awsAccess, cfg.awsSecret)
	case "smtp":
		return mailprovider.NewSMTP("smtp", mailprovider.SMTPConfig{
			Host: cfg.smtpHost, Port: cfg.smtpPort, Username: cfg.smtpUser, Password: cfg.smtpPass, Security: cfg.smtpSecurity,
		})
	case "direct":
		return mailprovider.NewDirect(mailprovider.DirectConfig{HELO: cfg.directHELO, ProxyURL: cfg.directProxy, LocalAddr: cfg.directBind, LocalAddrs: cfg.directBinds, Guard: guard})
	case "":
		// No instance default: every sending domain must select a
		// provider row (see /v1/providers), or sends fail permanently.
		return nil, nil
	default:
		return nil, fmt.Errorf("HERALD_OUTBOUND_PROVIDER %q: use ses, smtp or direct", cfg.provider)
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
	reverse := false
	seenDirection := false
	dryRun := false
	yes := false
	for _, a := range args {
		switch a {
		case "--yes", "yes":
			yes = true
		case "reverse":
			if seenDirection {
				return fmt.Errorf("unknown storage-migrate argument %q\n%s", a, usage)
			}
			seenDirection = true
			reverse = true
		case "forward":
			if seenDirection {
				return fmt.Errorf("unknown storage-migrate argument %q\n%s", a, usage)
			}
			seenDirection = true
		case "dry-run":
			dryRun = true
		default:
			return fmt.Errorf("unknown storage-migrate argument %q\n%s", a, usage)
		}
	}
	if !dryRun && !yes {
		return errors.New("storage-migrate moves and removes stored bodies; preview with `herald storage-migrate dry-run`, then re-run with --yes")
	}
	blobs, err := blobStore(cfg)
	if err != nil {
		return err
	}
	if blobs == nil {
		if reverse {
			return errors.New("HERALD_STORAGE=s3 (with bucket and credentials) is required to restore bodies from object storage")
		}
		return errors.New("HERALD_STORAGE=s3 (with bucket and credentials) is required to migrate bodies to object storage")
	}
	st := store.New(pool)
	verb := "migrated"
	if dryRun {
		verb = "would migrate"
	}
	if reverse {
		res, err := st.RestoreBlobs(ctx, blobs, dryRun)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s %d inbound raw bodies and %d attachment bodies from object storage back to bytea (%d skipped)\n", verb, res.Inbound, res.Attachments, res.Skipped)
		return nil
	}
	res, err := st.MigrateBlobs(ctx, blobs, dryRun)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s %d inbound raw bodies and %d attachment bodies to object storage (%d skipped)\n", verb, res.Inbound, res.Attachments, res.Skipped)
	return nil
}

func storageGC(ctx context.Context, cfg config, args []string, pool *pgxpool.Pool, stdout io.Writer) error {
	dryRun := false
	yes := false
	grace := 24 * time.Hour
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "dry-run":
			dryRun = true
		case a == "--yes", a == "yes":
			yes = true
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
	if !dryRun && !yes {
		return errors.New("storage-gc deletes unreferenced objects; preview with `herald storage-gc dry-run`, then re-run with --yes")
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

// setupTracing builds the tracer provider when an OTLP endpoint is
// configured and registers it globally (so libraries see the same
// provider). It returns a nil provider when tracing is disabled — the
// value api.Deps and the workers treat as "no tracing middleware, no
// spans" — plus a shutdown that flushes pending spans. Shutdown uses a
// fresh context because the process context is already cancelled by the
// time serve/worker unwind here.
func setupTracing(ctx context.Context, cfg config, log *slog.Logger) (trace.TracerProvider, func()) {
	if !cfg.otel.Enabled() {
		return nil, func() {}
	}
	tp, shutdown, err := telemetry.NewProvider(ctx, cfg.otel)
	if err != nil {
		// Tracing must never take the server down: log and continue
		// uninstrumented rather than refusing to serve or drain mail.
		log.Warn("tracing disabled: could not create exporter", "error", err)
		return nil, func() {}
	}
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	log.Info("tracing enabled", "endpoint", cfg.otel.Endpoint, "sample_ratio", cfg.otel.SampleRatio)
	return tp, func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(shutdownCtx); err != nil {
			log.Warn("tracing shutdown", "error", err)
		}
	}
}

// serveFlags parses `herald serve` arguments. The only flag is --no-worker:
// API only, for deployments that run `herald worker` as its own process.
func serveFlags(args []string) (noWorker bool, err error) {
	for _, a := range args {
		if a != "--no-worker" {
			return false, fmt.Errorf("unknown serve argument %q\n%s", a, usage)
		}
		noWorker = true
	}
	return noWorker, nil
}

func hostOnly(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func warnPending(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool) {
	if pending, err := migrations.Pending(ctx, pool); err == nil && pending {
		log.Warn("database needs migrating; run `herald migrate up`")
	}
}

// background is everything the worker loops need from the config: the store,
// the decryption key, the outbound provider and the webhook SSRF guard. Both
// `serve` and `worker` build it the same way, so a split deployment behaves
// exactly like the all-in-one one.
type background struct {
	store            *store.Store
	secret           secret.Key
	keyring          *secret.Keyring
	provider         mailprovider.Provider
	guard            *netguard.Guard
	bounceDomain     string
	publicURL        string
	directHELO       string
	directProxy      string
	directBind       string
	directBinds      []string
	mxHost           string
	dnsblDomainZones []string
	dnsblIPZones     []string
	inboundMaxBytes  int64
	smsDailyCap      int
	voiceDailyCap    int
	vapid            pushprovider.Config
	// pushClient rides the SSRF guard for subscription endpoints.
	pushClient *http.Client
	// voiceClient rides the operator-configured guard (including the
	// private allowlist) for voice provider/audio requests.
	voiceClient *http.Client
	// tracerProvider is nil unless tracing is configured (see
	// setupTracing); the workers treat nil as their no-op tracer.
	tracerProvider trace.TracerProvider
	// providerObserver is the /metrics registry's provider-attempt sink
	// for the outbox worker; nil (worker-only mode) leaves attempts
	// uncounted.
	providerObserver outbox.ProviderObserver
	// postmasterWorker is nil unless Google Postmaster OAuth credentials
	// are configured; it imports deliverability snapshots daily.
	postmasterWorker *postmaster.Worker
	// mailgunInboxWorker is nil unless Mailgun Inbox Placement credentials
	// are configured; it runs periodic seed-placement tests.
	mailgunInboxWorker *mailguninbox.Worker
	// webhookPQKey optionally dual-signs outgoing webhooks and SIEM batches
	// with FIPS 204 ML-DSA-65.
	webhookPQKey *pqc.MLDSAKeypair
}

func setupBackground(cfg config, pool *pgxpool.Pool) (background, error) {
	kr, err := secret.ParseKeyring(cfg.secretKey, cfg.secretKeys)
	if err != nil {
		return background{}, err
	}
	key := kr.PrimaryKey()
	guard, err := netguard.New(cfg.webhookPrivateAllowlist)
	if err != nil {
		return background{}, err
	}
	provider, err := outboundProviderWithGuard(cfg, guard)
	if err != nil {
		return background{}, err
	}
	blobs, err := blobStore(cfg)
	if err != nil {
		return background{}, err
	}
	pushClient := guard.HTTPClient(15 * time.Second)
	voiceClient := guard.HTTPClient(30 * time.Second)
	mxHost := ""
	if cfg.mxAddr != "" {
		mxHost = dnscheck.NormalizeMXHost(cfg.mxDomain)
	}
	st := store.New(pool, store.WithBlobStore(blobs), store.WithBodyCrypto(kr, cfg.encryptBodiesAtRest))
	var postmasterWorker *postmaster.Worker
	if cfg.postmasterClientID != "" {
		pc := postmaster.NewClient(cfg.postmasterClientID, cfg.postmasterClientSecret, cfg.postmasterRefreshToken,
			postmaster.WithHTTPClient(guard.HTTPClient(30*time.Second)))
		postmasterWorker = postmaster.NewWorker(st, pc, slog.Default(),
			postmaster.WithInterval(cfg.postmasterPollInterval), postmaster.WithLookbackDays(cfg.postmasterLookbackDays))
	}
	var mailgunInboxWorker *mailguninbox.Worker
	if cfg.mailgunInboxAPIKey != "" {
		mc := mailguninbox.NewClient(cfg.mailgunInboxAPIKey, cfg.mailgunInboxBaseURL,
			mailguninbox.WithHTTPClient(guard.HTTPClient(60*time.Second)))
		mailgunInboxWorker = mailguninbox.NewWorker(st, mc, slog.Default(),
			mailguninbox.WithFrom(cfg.mailgunInboxFrom), mailguninbox.WithSubject(cfg.mailgunInboxSubject),
			mailguninbox.WithSeedList(cfg.mailgunInboxSeedList), mailguninbox.WithInterval(cfg.mailgunInboxInterval))
	}
	var webhookPQKey *pqc.MLDSAKeypair
	if len(cfg.webhookPQKeys) > 0 {
		webhookPQKey = cfg.webhookPQKeys[0]
	}
	return background{store: st, secret: key, keyring: kr, provider: provider, guard: guard, bounceDomain: cfg.bounceDomain, publicURL: cfg.publicURL, directHELO: cfg.directHELO, directProxy: cfg.directProxy, directBind: cfg.directBind, directBinds: cfg.directBinds, mxHost: mxHost, dnsblDomainZones: cfg.dnsblDomainZones, dnsblIPZones: cfg.dnsblIPZones, inboundMaxBytes: cfg.inboundMaxBytes, smsDailyCap: cfg.smsDailyCap, voiceDailyCap: cfg.voiceDailyCap, vapid: vapidConfigFrom(cfg), pushClient: pushClient, voiceClient: voiceClient, postmasterWorker: postmasterWorker, mailgunInboxWorker: mailgunInboxWorker, webhookPQKey: webhookPQKey}, nil
}

// backgroundLoops is how many background goroutines start runs:
// outbox drain, webhook dispatcher, retention sweeper, broadcast
// fan-out, the threshold alert evaluator, the daily domain health
// checker, the IMAP mailbox poller, the JMAP, Graph and Gmail pull
// pollers, the SMS worker, the push worker, the voice worker, and the
// SIEM audit forwarder. The instance health endpoint reports it.
const backgroundLoops = 14

// loopCount includes the optional Postmaster poller and Mailgun inbox
// placement runner when configured.
func (b background) loopCount() int {
	n := backgroundLoops
	if b.postmasterWorker != nil {
		n++
	}
	if b.mailgunInboxWorker != nil {
		n++
	}
	return n
}

func (b background) start(ctx context.Context, log *slog.Logger) {
	go outbox.NewWorker(b.store, b.provider, log, b.secret, b.bounceDomain, b.publicURL, outbox.WithKeyring(b.keyring), outbox.WithHTTPClient(b.guard.HTTPClient(30*time.Second)), outbox.WithGuard(b.guard), outbox.WithDirectHELO(b.directHELO), outbox.WithDirectProxy(b.directProxy), outbox.WithDirectBind(b.directBind), outbox.WithDirectLocalAddrs(b.directBinds), outbox.WithTracerProvider(b.tracerProvider), outbox.WithMetricsObserver(b.providerObserver)).Run(ctx)
	go webhook.NewDispatcher(b.store, log, b.secret, b.guard, webhook.WithKeyring(b.keyring), webhook.WithPQSigningKey(b.webhookPQKey), webhook.WithTracerProvider(b.tracerProvider)).Run(ctx)
	go auditforwarder.New(b.store, log, b.secret, b.guard, auditforwarder.WithKeyring(b.keyring), auditforwarder.WithPQSigningKey(b.webhookPQKey)).Run(ctx)
	go retention.New(b.store, log).Run(ctx)
	go broadcast.New(b.store, log, store.FanOutOptions{PublicURL: b.publicURL, TokenKey: func() []byte {
		var k secret.Key
		if b.keyring != nil {
			k = b.keyring.DeriveSubkey("optintoken")
		} else {
			k = secret.DeriveSubkey(b.secret, "optintoken")
		}
		return k[:]
	}()}).Run(ctx)
	go alerts.New(b.store, log, b.guard, b.bounceDomain).Run(ctx)
	instanceProvider := ""
	if b.provider != nil {
		instanceProvider = b.provider.Name()
	}
	go domainhealth.New(b.store, log, instanceProvider, nil, domainhealth.BlocklistResolver{}, domainhealth.WithBlocklistZones(b.dnsblDomainZones, b.dnsblIPZones), domainhealth.WithMXHost(b.mxHost)).Run(ctx)
	poller := imapSource.New(b.store, b.secret, log)
	poller.Keyring = b.keyring
	poller.MaxMessageBytes = b.inboundMaxBytes
	if b.guard != nil {
		// OAuth2 token exchanges ride the same operator-configured
		// guard as webhooks and alerts.
		poller.HTTPClient = b.guard.HTTPClient(30 * time.Second)
	}
	go poller.Run(ctx)
	jmapPoller := jmppoll.New(b.store, b.secret, log)
	jmapPoller.Keyring = b.keyring
	jmapPoller.MaxMessageBytes = b.inboundMaxBytes
	if b.guard != nil {
		// JMAP session/API/download calls ride the same
		// operator-configured guard as webhooks and alerts.
		jmapPoller.HTTPClient = b.guard.HTTPClient(30 * time.Second)
	}
	go jmapPoller.Run(ctx)
	graphPoller := graphpoll.New(b.store, b.secret, log)
	graphPoller.Keyring = b.keyring
	graphPoller.MaxMessageBytes = b.inboundMaxBytes
	if b.guard != nil {
		graphPoller.HTTPClient = b.guard.HTTPClient(30 * time.Second)
	}
	go graphPoller.Run(ctx)
	gmailPoller := gmailpoll.New(b.store, b.secret, log)
	gmailPoller.Keyring = b.keyring
	gmailPoller.MaxMessageBytes = b.inboundMaxBytes
	if b.guard != nil {
		gmailPoller.HTTPClient = b.guard.HTTPClient(30 * time.Second)
	}
	go gmailPoller.Run(ctx)
	go smsworker.New(b.store, b.secret, log, smsworker.WithKeyring(b.keyring), smsworker.WithHTTPClient(b.guard.HTTPClient(30*time.Second)), smsworker.WithDailyCap(b.smsDailyCap), smsworker.WithPublicURL(b.publicURL)).Run(ctx)
	go pushworker.New(b.store, b.secret, b.vapid, log, pushworker.WithKeyring(b.keyring), pushworker.WithHTTPClient(b.pushClient), pushworker.WithPublicURL(b.publicURL)).Run(ctx)
	go voiceworker.New(b.store, b.secret, log, voiceworker.WithKeyring(b.keyring), voiceworker.WithPublicURL(b.publicURL), voiceworker.WithHTTPClient(b.voiceClient), voiceworker.WithGuard(b.guard), voiceworker.WithDailyCap(b.voiceDailyCap)).Run(ctx)
	if b.postmasterWorker != nil {
		go b.postmasterWorker.Run(ctx)
	}
	if b.mailgunInboxWorker != nil {
		go b.mailgunInboxWorker.Run(ctx)
	}
}

// worker runs only the background loops — outbox drain, webhook
// dispatcher and the retention sweeper — with no HTTP listener. Claims use FOR UPDATE SKIP LOCKED, so
// it is safe next to a `serve` that still runs its own loops; the intended
// split is `serve --no-worker` here and `worker` there.
func worker(ctx context.Context, cfg config, log *slog.Logger, pool *pgxpool.Pool, tp trace.TracerProvider) error {
	warnPending(ctx, log, pool)
	b, err := setupBackground(cfg, pool)
	if err != nil {
		return err
	}
	b.tracerProvider = tp
	if b.provider == nil {
		log.Warn("no instance outbound provider configured (HERALD_OUTBOUND_PROVIDER); domains must select a provider row")
	}
	b.start(ctx, log)
	log.Info("worker running", "jobs", "outbox + webhook dispatcher + retention sweeper + broadcast fan-out + alerts + domain health + imap poller + jmap poller + graph poller + gmail poller + sms worker + push worker", "http", "disabled")
	<-ctx.Done()
	log.Info("worker shutting down")
	return nil
}

// applyInstanceOverridesOnBoot loads persisted instance_settings rows (if the
// table is migrated), layers them over process env (leaving bootstrap-only
// keys untouched), re-runs loadConfig when overrides exist, and best-effort
// repairs HERALD_ENV_FILE drift.
func applyInstanceOverridesOnBoot(ctx context.Context, pool *pgxpool.Pool, cfg config, getenv func(string) string, log *slog.Logger) config {
	kr, err := secret.ParseKeyring(cfg.secretKey, cfg.secretKeys)
	if err != nil {
		return cfg
	}
	rows, err := store.New(pool).ListInstanceSettings(ctx)
	if err != nil || len(rows) == 0 {
		return cfg
	}
	overrides := make(map[string]settings.StoredOverride, len(rows))
	for _, r := range rows {
		entry, ok := settings.Lookup(r.Key)
		if !ok || entry.BootstrapOnly {
			continue
		}
		val := ""
		if entry.Secret {
			if len(r.ValueEncrypted) > 0 {
				plain, oerr := secret.OpenWith(kr, kr.PrimaryKey(), r.ValueEncrypted)
				if oerr != nil {
					log.WarnContext(ctx, "could not decrypt instance setting at boot", "key", r.Key, "error", oerr)
					continue
				}
				val = string(plain)
			}
		} else if r.ValueText != nil {
			val = *r.ValueText
		}
		overrides[entry.Key] = settings.StoredOverride{Key: entry.Key, Value: val, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy}
	}
	if len(overrides) == 0 {
		return cfg
	}
	effective, err := loadConfig(settings.LayeredGetenv(overrides, getenv))
	if err != nil {
		log.WarnContext(ctx, "instance settings overrides failed validation; keeping env config", "error", err)
		return cfg
	}
	pqc.SetDefaultTLSMode(effective.tlsPQMode)
	if envPath := strings.TrimSpace(getenv("HERALD_ENV_FILE")); envPath != "" {
		if _, serr := settings.SyncEnvFile(envPath, settings.DesiredEnvMap(overrides), settings.OwnedEnvVars()); serr != nil {
			log.WarnContext(ctx, "startup env file sync failed", "path", envPath, "error", serr)
		}
	}
	return effective
}

func serve(ctx context.Context, cfg config, log *slog.Logger, pool *pgxpool.Pool, noWorker bool, tp trace.TracerProvider, getenv func(string) string) error {
	// /readyz stays 503 while migrations are pending, in both modes.
	warnPending(ctx, log, pool)
	b, err := setupBackground(cfg, pool)
	if err != nil {
		return err
	}
	b.tracerProvider = tp
	metricsReg := api.NewMetrics()
	b.providerObserver = metricsReg
	if noWorker {
		log.Info("API only (--no-worker): background workers are off; run `herald worker` separately")
	} else {
		b.start(ctx, log)
	}
	workersTotal := b.loopCount()
	workersRunning := workersTotal
	if noWorker {
		workersRunning = 0
	}
	if err := serveSubmission(ctx, cfg, log, b.store); err != nil {
		return err
	}

	var mxErrc chan error
	mxTLSMode := "none"
	if cfg.mxAddr != "" {
		var mxTLS *tls.Config
		if cfg.mxTLSCertFile != "" {
			var err error
			mxTLS, err = newReloadingTLSConfig(cfg.mxTLSCertFile, cfg.mxTLSKeyFile, log)
			if err != nil {
				return err
			}
			mxTLSMode = "file"
		} else if cfg.mxACME {
			log.Info("smtp mx acme enabled: TLS-ALPN-01 requires TCP port 443 to reach Herald for certificate issuance; on port-25-only hosts use HERALD_SMTP_MX_TLS_CERT_FILE/HERALD_SMTP_MX_TLS_KEY_FILE instead", "domain", cfg.mxDomain)
			mgr, err := mxACME(cfg.mxDomain, cfg.mxACMECacheDir)
			if err != nil {
				return fmt.Errorf("smtp mx acme: %w", err)
			}
			mxTLS = pqc.ServerTLSConfig(cfg.tlsPQMode, mgr.TLSConfig())
			mxTLSMode = "acme"
		}
		mxFeedback := feedback.NewService(b.store, log, cfg.softBounceThreshold, b.secret, cfg.bounceDomain).WithKeyring(b.keyring)
		onAccept := func(ctx context.Context, projectID string, recipients []string, raw []byte) {
			if err := mxFeedback.ProcessDSN(ctx, projectID, recipients, raw); err != nil {
				log.WarnContext(ctx, "mx dsn feedback failed", "error", err)
			}
			if err := mxFeedback.ProcessARF(ctx, projectID, raw); err != nil {
				log.WarnContext(ctx, "mx arf feedback failed", "error", err)
			}
		}
		mxErrc = make(chan error, 1)
		go func() {
			mxErrc <- smtpd.Serve(ctx, b.store, log, smtpd.Options{
				Addr: cfg.mxAddr, Domain: cfg.mxDomain, TLSConfig: mxTLS, MaxMessageBytes: cfg.inboundMaxBytes,
				VerifyAuth: cfg.mxVerifyAuth, RspamdURL: cfg.mxRspamdURL, RspamdPassword: cfg.mxRspamdPassword,
				OnAccept:         onAccept,
				RspamdHTTPClient: b.guard.HTTPClient(10 * time.Second),
			})
		}()
	}
	providerName := ""
	if b.provider != nil {
		providerName = b.provider.Name()
	} else {
		log.Warn("no instance outbound provider configured (HERALD_OUTBOUND_PROVIDER); domains must select a provider row")
	}
	secWarnings := api.CheckExtendedSecurityPosture(api.SecurityPostureInput{
		PublicURL:             cfg.publicURL,
		SecureCookies:         cfg.secureCookies,
		TrustedProxies:        cfg.trustedProxies,
		StrictCallbackAuth:    cfg.strictCallbackAuth,
		RateLimitKeyPerMinute: cfg.rateLimitKeyPerMinute,
		CallbackRateLimitPM:   cfg.callbackRateLimitPerMinute,
		OIDCEnabled:           oidcConfigFrom(cfg).Enabled(),
		KeyRotationConfigured: strings.TrimSpace(cfg.secretKeys) != "",
	})
	for _, w := range secWarnings {
		log.Warn("security posture warning", "detail", w)
	}
	pqHS, classicHS := pqc.HandshakeTotals()
	posture := api.PostureConfig{
		StorageBackend:   cfg.storage,
		S3EndpointHost:   hostOnly(cfg.s3Endpoint),
		OIDCIssuerHost:   hostOnly(cfg.oidcIssuer),
		OTLPEndpointHost: hostOnly(cfg.otel.Endpoint),
		MXEnabled:        cfg.mxAddr != "",
		MXDomain:         cfg.mxDomain,
		MXTLSMode:        mxTLSMode,
		MXVerifyAuth:     cfg.mxVerifyAuth,
		MXACME:           cfg.mxACME,
		MXRspamdHost:     hostOnly(cfg.mxRspamdURL),
		DNSBLDomainZones: cfg.dnsblDomainZones,
		DNSBLIPZones:     cfg.dnsblIPZones,
		VAPIDEnabled:     cfg.vapidPublicKey != "",
		Airgap:           cfg.airgap,
		SecurityWarnings: secWarnings,
		SecurityControls: &api.SecurityControls{
			StrictCallbackAuth:           cfg.strictCallbackAuth,
			SecureCookies:                cfg.secureCookies,
			TrustedProxiesConfigured:     len(cfg.trustedProxies) > 0,
			RateLimitsEnabled:            cfg.rateLimitKeyPerMinute > 0,
			CallbackRateLimitEnabled:     cfg.callbackRateLimitPerMinute > 0,
			OIDCEnabled:                  oidcConfigFrom(cfg).Enabled(),
			KeyRotationConfigured:        strings.TrimSpace(cfg.secretKeys) != "",
			OperatorAuditTokenConfigured: strings.TrimSpace(os.Getenv("HERALD_OPERATOR_TOKEN")) != "",
			PQTLSMode:                    string(cfg.tlsPQMode),
			PQHandshakesTotal:            pqHS,
			ClassicalHandshakesTotal:     classicHS,
			WebhookPQSigningConfigured:   len(cfg.webhookPQKeys) > 0,
			AuditPQSigningConfigured:     cfg.auditPQKey != nil,
			EncryptBodiesAtRestDefault:   cfg.encryptBodiesAtRest,
		},
	}
	srv := &http.Server{
		Addr:              cfg.addr,
		Handler:           api.New(api.Deps{Log: log, DB: pool, Store: b.store, SecretKey: b.secret, SecretKeyring: b.keyring, InboundMaxBytes: cfg.inboundMaxBytes, WebhookGuard: b.guard, AttachmentGuard: b.guard, PushHTTPClient: b.pushClient, OutboundProvider: providerName, SESTopicARN: cfg.sesTopicARN, SoftBounceThreshold: cfg.softBounceThreshold, BounceDomain: cfg.bounceDomain, RateLimitKeyPerMinute: cfg.rateLimitKeyPerMinute, RateLimitProjectPerMinute: cfg.rateLimitProjectPerMinute, CallbackRateLimitPerMinute: cfg.callbackRateLimitPerMinute, AllowedDestinationPrefixes: cfg.allowedDestPrefixes, SMSDailyCap: cfg.smsDailyCap, VoiceDailyCap: cfg.voiceDailyCap, StrictCallbackAuth: cfg.strictCallbackAuth, SecureCookies: cfg.secureCookies, Version: version, WorkersRunning: workersRunning, WorkersTotal: workersTotal, TrustedProxies: cfg.trustedProxies, PublicURL: cfg.publicURL, TracerProvider: tp, OIDC: oidcConfigFrom(cfg), VAPID: vapidConfigFrom(cfg), Metrics: metricsReg, Posture: posture, WebhookPQKeys: cfg.webhookPQKeys, AuditPQKey: cfg.auditPQKey, EncryptBodiesAtRestDefault: cfg.encryptBodiesAtRest, EnvFilePath: strings.TrimSpace(getenv("HERALD_ENV_FILE")), InstanceEnvLookup: getenv}),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    64 << 10,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.addr)

	select {
	case err := <-errc:
		return err
	case err := <-mxErrc:
		if err == nil {
			return errors.New("smtp mx stopped")
		}
		return fmt.Errorf("smtp mx: %w", err)
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdown)
	if mxErrc != nil {
		select {
		case mxErr := <-mxErrc:
			if mxErr != nil {
				log.Warn("smtp mx shutdown", "error", mxErr)
			}
		case <-shutdown.Done():
			log.Warn("smtp mx did not stop before shutdown deadline")
		}
	}
	return shutdownErr
}

func healthcheckCLI(getenv func(string) string) error {
	addr := strings.TrimSpace(getenv("HERALD_ADDR"))
	if addr == "" {
		addr = ":8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid HERALD_ADDR %q: %w", addr, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned HTTP %d", resp.StatusCode)
	}
	return nil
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

func parseInitArgs(args []string) (slugVal, name string, err error) {
	if len(args) == 0 {
		return "default", "Default workspace", nil
	}
	if len(args) > 2 || !slug.MatchString(args[0]) {
		return "", "", errors.New("init needs an optional slug of lowercase letters, digits and dashes, like `herald init` or `herald init acme \"Acme Inc\"`")
	}
	name = args[0]
	if len(args) == 2 && args[1] != "" {
		name = args[1]
	}
	return args[0], name, nil
}

func initProject(ctx context.Context, args []string, pool *pgxpool.Pool, stdout io.Writer, cfg config) error {
	slugVal, name, err := parseInitArgs(args)
	if err != nil {
		return err
	}
	p, _, key, err := store.New(pool).CreateProject(ctx, slugVal, name, []apikey.Scope{apikey.Admin})
	if err != nil {
		return err
	}
	if _, err := store.New(pool).SetRetention(ctx, p.ID, store.Retention{InboundDays: cfg.retentionInboundDays, OutboundDays: cfg.retentionOutboundDays}, store.EventActor{}); err != nil {
		return fmt.Errorf("set retention defaults: %w", err)
	}
	fmt.Fprintf(stdout, "Created project %s (%s).\n\nIts admin API key, shown this once. Store it now:\n\n  %s\n\n", p.Slug, p.ID, key)
	return nil
}

// serveSubmission starts the opt-in SMTP submission listeners (587
// STARTTLS and/or 465 implicit TLS) when their addresses are configured.
// Both need the same certificate/key pair; neither starts without one.
func serveSubmission(ctx context.Context, cfg config, log *slog.Logger, st *store.Store) error {
	if cfg.submissionAddr == "" && cfg.submissionTLSAddr == "" {
		return nil
	}
	if cfg.submissionCertFile == "" || cfg.submissionKeyFile == "" {
		return errors.New("submission listeners need HERALD_SUBMISSION_TLS_CERT_FILE and HERALD_SUBMISSION_TLS_KEY_FILE")
	}
	cert, err := tls.LoadX509KeyPair(cfg.submissionCertFile, cfg.submissionKeyFile)
	if err != nil {
		return fmt.Errorf("submission tls: %w", err)
	}
	tlsCfg := pqc.ServerTLSConfig(cfg.tlsPQMode, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	domain := cfg.submissionDomain
	if domain == "" {
		domain = "localhost"
	}
	for _, listen := range []struct {
		addr        string
		implicitTLS bool
	}{
		{cfg.submissionAddr, false},
		{cfg.submissionTLSAddr, true},
	} {
		if listen.addr == "" {
			continue
		}
		opts := submission.Options{Addr: listen.addr, Domain: domain, TLSConfig: tlsCfg, ImplicitTLS: listen.implicitTLS, MaxMessageBytes: cfg.inboundMaxBytes}
		go func() {
			if err := submission.Serve(ctx, st, log, opts); err != nil {
				log.Error("smtp submission listener", "addr", listen.addr, "error", err)
			}
		}()
	}
	return nil
}
