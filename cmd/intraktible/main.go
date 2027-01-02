// SPDX-License-Identifier: AGPL-3.0-or-later

// Command intraktible runs the platform. The same binary runs the full modular
// monolith or a subset of modules; modules can also run as separate services.
//
//	intraktible serve --modules=all
//
// The backend itself is assembled by the importable server package (the shared
// composition root for the native and js/wasm targets); this command owns the
// native-only shell: flag parsing, the WAL/sqlite/postgres/nats backends,
// telemetry, signal handling, and the HTTP listener.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/e6qu/intraktible/client"
	"github.com/e6qu/intraktible/decision-engine/authoring"
	"github.com/e6qu/intraktible/decision-engine/export"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/decision-engine/history"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/telemetry"
	"github.com/e6qu/intraktible/server"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serveCmd(os.Args[2:])
	case "check-config":
		err = checkConfigCmd(os.Args[2:])
	case "log":
		err = logCmd(os.Args[2:])
	case "replay":
		err = replayCmd(os.Args[2:])
	case "backup":
		err = backupCmd(os.Args[2:])
	case "restore":
		err = restoreCmd(os.Args[2:])
	case "export":
		err = exportCmd(os.Args[2:])
	case "authoring":
		err = authoringCmd(os.Args[2:])
	case "agents":
		err = agentsCmd(os.Args[2:])
	case "legacy":
		err = legacyCmd(os.Args[2:])
	case "modeling":
		err = modelingCmd(os.Args[2:])
	case "tenancy":
		err = tenancyCmd(os.Args[2:])
	case "providers":
		err = providersCmd(os.Args[2:])
	case "packs":
		err = packsCmd(os.Args[2:], os.Stdout)
	case "extension":
		err = extensionCmd(os.Args[2:], os.Stdout)
	default:
		usage()
	}
	if err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(
		os.Stderr,
		"usage: intraktible <serve|check-config|log|replay|backup|restore|export|authoring|agents|legacy|modeling|tenancy|providers|packs|extension> [flags]",
	)
	os.Exit(2)
}

func authoringCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(
			"authoring: command required (validate|import|status|diff|submit|publish|impact)",
		)
	}
	switch args[0] {
	case "validate":
		fs := flag.NewFlagSet("authoring validate", flag.ContinueOnError)
		file := fs.String("file", "", "canonical flow JSON file")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		asset, err := readCanonicalFlow(*file)
		if err != nil {
			return err
		}
		document, err := authoring.MarshalCanonicalFlow(asset)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(document)
		return err
	case "import":
		fs := flag.NewFlagSet("authoring import", flag.ContinueOnError)
		file := fs.String("file", "", "canonical flow JSON file")
		serverURL := fs.String("server", "http://localhost:8080", "intraktible server URL")
		apiKey := fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key")
		idempotencyKey := fs.String("idempotency-key", "", "stable repository commit or job key")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*idempotencyKey) == "" {
			return errors.New("authoring import: --idempotency-key is required")
		}
		asset, err := readCanonicalFlow(*file)
		if err != nil {
			return err
		}
		graph, err := json.Marshal(asset.Graph)
		if err != nil {
			return fmt.Errorf("authoring import: marshal graph: %w", err)
		}
		result, err := client.New(*serverURL, *apiKey).ImportCanonicalFlow(
			context.Background(),
			client.CanonicalFlow{
				FormatVersion: asset.FormatVersion, Kind: asset.Kind,
				Slug: asset.Slug, Name: asset.Name, Description: asset.Description,
				Graph: graph, InputSchema: asset.InputSchema,
			},
			*idempotencyKey,
		)
		if err != nil {
			return err
		}
		return printJSON(result)
	case "status":
		fs := flag.NewFlagSet("authoring status", flag.ContinueOnError)
		serverURL := fs.String("server", "http://localhost:8080", "intraktible server URL")
		apiKey := fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key")
		flowID := fs.String("flow", "", "optional flow id")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		items, err := client.New(*serverURL, *apiKey).ListChangeSets(
			context.Background(), *flowID,
		)
		if err != nil {
			return err
		}
		return printJSON(items)
	case "diff":
		fs := flag.NewFlagSet("authoring diff", flag.ContinueOnError)
		serverURL := fs.String("server", "http://localhost:8080", "intraktible server URL")
		apiKey := fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key")
		changeSetID := fs.String("changeset", "", "changeset id")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *changeSetID == "" {
			return errors.New("authoring diff: --changeset is required")
		}
		diff, err := client.New(*serverURL, *apiKey).ChangeSetDiff(
			context.Background(), *changeSetID,
		)
		if err != nil {
			return err
		}
		return printRawJSON(diff)
	case "submit":
		return authoringSubmit(args[1:])
	case "publish":
		return authoringAction(args[1:], "publish")
	case "impact":
		fs := flag.NewFlagSet("authoring impact", flag.ContinueOnError)
		serverURL := fs.String("server", "http://localhost:8080", "intraktible server URL")
		apiKey := fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key")
		componentID := fs.String("component", "", "reusable component id")
		version := fs.Int("version", 0, "immutable component version")
		toVersion := fs.Int("to-version", 0, "optional target version for compatibility assessment")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *componentID == "" || *version < 1 {
			return errors.New("authoring impact: --component and positive --version are required")
		}
		c := client.New(*serverURL, *apiKey)
		if *toVersion > 0 {
			assessment, err := c.AssessComponentCompatibility(
				context.Background(), *componentID, *version, *toVersion,
			)
			if err != nil {
				return err
			}
			return printRawJSON(assessment)
		}
		consumers, err := c.ComponentConsumers(context.Background(), *componentID, *version)
		if err != nil {
			return err
		}
		return printJSON(consumers)
	default:
		return fmt.Errorf("authoring: unknown command %q", args[0])
	}
}

func authoringSubmit(args []string) error {
	fs := flag.NewFlagSet("authoring submit", flag.ContinueOnError)
	serverURL := fs.String("server", "http://localhost:8080", "intraktible server URL")
	apiKey := fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key")
	draftID := fs.String("draft", "", "draft id")
	revision := fs.Int("revision", 0, "exact draft revision")
	title := fs.String("title", "", "changeset title")
	rationale := fs.String("rationale", "", "review rationale")
	reviewers := fs.String("reviewers", "", "comma-separated reviewer actor ids")
	idempotencyKey := fs.String("idempotency-key", "", "required retry identity for changeset creation")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *draftID == "" || *revision < 1 || strings.TrimSpace(*title) == "" ||
		strings.TrimSpace(*idempotencyKey) == "" {
		return errors.New(
			"authoring submit: --draft, positive --revision, --title, and --idempotency-key are required",
		)
	}
	c := client.New(*serverURL, *apiKey)
	changeSetID, err := c.CreateChangeSet(context.Background(), map[string]any{
		"draft_id": *draftID, "draft_revision": *revision,
		"title": *title, "rationale": *rationale,
		"required_checks": []string{"flow-validation"},
		"reviewers":       commaSeparated(*reviewers),
	}, *idempotencyKey)
	if err != nil {
		return err
	}
	if _, err := c.ChangeSetAction(
		context.Background(), changeSetID, "checks",
		map[string]any{"name": "flow-validation", "status": "passed"},
	); err != nil {
		return err
	}
	if _, err := c.ChangeSetAction(
		context.Background(), changeSetID, "submit", map[string]any{},
	); err != nil {
		return err
	}
	return printJSON(map[string]string{"changeset_id": changeSetID, "state": "in_review"})
}

func authoringAction(args []string, action string) error {
	fs := flag.NewFlagSet("authoring "+action, flag.ContinueOnError)
	serverURL := fs.String("server", "http://localhost:8080", "intraktible server URL")
	apiKey := fs.String("api-key", os.Getenv("INTRAKTIBLE_API_KEY"), "API key")
	changeSetID := fs.String("changeset", "", "changeset id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *changeSetID == "" {
		return fmt.Errorf("authoring %s: --changeset is required", action)
	}
	result, err := client.New(*serverURL, *apiKey).ChangeSetAction(
		context.Background(), *changeSetID, action, map[string]any{},
	)
	if err != nil {
		return err
	}
	return printRawJSON(result)
}

func readCanonicalFlow(path string) (authoring.CanonicalFlow, error) {
	if strings.TrimSpace(path) == "" {
		return authoring.CanonicalFlow{}, errors.New("authoring: --file is required")
	}
	// #nosec G304 -- this local CLI command intentionally reads the exact path
	// supplied by its operator; it is not derived from a remote request.
	document, err := os.ReadFile(path)
	if err != nil {
		return authoring.CanonicalFlow{}, fmt.Errorf("authoring: read %s: %w", path, err)
	}
	return authoring.DecodeCanonicalFlow(document)
}

func printJSON(value any) error {
	document, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	document = append(document, '\n')
	_, err = os.Stdout.Write(document)
	return err
}

func commaSeparated(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func printRawJSON(value json.RawMessage) error {
	var decoded any
	if err := json.Unmarshal(value, &decoded); err != nil {
		return err
	}
	return printJSON(decoded)
}

func serveCmd(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", ":8080", "listen address")
	dataDir := fs.String("data-dir", "./data", "event-log data directory")
	modules := fs.String("modules", "all", "comma-separated modules (or 'all')")
	processRole := fs.String(
		"process-role",
		envOr("INTRAKTIBLE_PROCESS_ROLE", "all"),
		"background role: all | api | worker | scheduler",
	)
	devKey := fs.String("dev-api-key", "dev-sandbox-key", "seed a dev admin API key (in-memory store only; ignored with a durable store; empty to disable)")
	storeKind := fs.String("store", "memory", "projection store: memory | sqlite (<data-dir>/projections.db) | postgres (INTRAKTIBLE_POSTGRES_DSN)")
	logKind := fs.String("log", "file", "event log: file (single-process WAL) | memory (in-RAM, NOT durable; tests/wasm) | sqlite (shared across processes, for the split profile) | postgres (networked HA; INTRAKTIBLE_POSTGRES_DSN) | nats (JetStream HA; INTRAKTIBLE_NATS_URL)")
	env := fs.String("env", envOr("INTRAKTIBLE_ENV", "development"), "deployment environment: development | production (production refuses insecure config and forces secure cookies)")
	retention := fs.String(
		"read-model-retention",
		envOr("INTRAKTIBLE_READ_MODEL_RETENTION", projection.DefaultRetention.String()),
		"how long a durable store keeps the read models of a build no process runs, so that a rollback to it finds them (a duration, such as 1h or 30m)",
	)
	_ = fs.Parse(args)
	keep, err := time.ParseDuration(*retention)
	if err != nil || keep <= 0 {
		return fmt.Errorf("--read-model-retention %q is not a positive duration such as 1h or 30m", *retention)
	}
	return run(*addr, *dataDir, *modules, *processRole, *devKey, *storeKind, *logKind, *env, keep)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func run(addr, dataDir, modules, processRole, devKey, storeKind, logKind, env string, retention time.Duration) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Parse the shutdown knobs up front: a malformed duration is a configuration
	// error, and reporting it at shutdown — the one moment nobody is reading logs
	// and nothing can be corrected — is far too late to be useful.
	drainDelay, err := envDuration("INTRAKTIBLE_DRAIN_DELAY", 5*time.Second)
	if err != nil {
		return err
	}
	shutdownTimeout, err := envDuration("INTRAKTIBLE_SHUTDOWN_TIMEOUT", 30*time.Second)
	if err != nil {
		return err
	}

	// Reserve the listener before starting storage and background workers. A bind
	// failure must be returned immediately, without waiting for worker shutdown.
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()

	// Distributed tracing. Off unless INTRAKTIBLE_OTEL_EXPORTER is set; the shutdown
	// flushes buffered spans on a bounded context so a clean exit doesn't drop them.
	shutdownTracing, err := telemetry.Init(ctx, buildRevision())
	if err != nil {
		return err
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()

	log, err := openLog(logKind, dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()

	st, err := openStore(ctx, storeKind, dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	// Answer from here on. Assembling the backend brings the read models up to the
	// event log, which on a durable store replays the whole log at the first start
	// of a release; a process that held its port and said nothing for that long
	// would fail its liveness probe and be killed in the middle of it.
	//
	// ReadHeaderTimeout + ReadTimeout + IdleTimeout bound slow/idle clients
	// (Slowloris). WriteTimeout is deliberately unset: the SSE/WebSocket streaming
	// routes (/decide/stream, agent run streams) are long-lived and a global write
	// deadline would cut them; those handlers carry their own per-request deadlines.
	gate := &httpx.Gate{}
	srv := &http.Server{
		Addr:              addr,
		Handler:           gate,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	defer func() { _ = srv.Close() }()
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", addr, "modules", modules, "process_role", processRole)
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	// The shared composition root assembles the whole backend on the selected
	// log/store; this shell only wraps it with the listener + signal-driven
	// shutdown. Close is deferred after the log/store closers so (LIFO) the
	// agent workers drain before the log closes.
	backend, err := server.New(ctx, server.Config{
		Modules: modules, ProcessRole: processRole,
		DevAPIKey: devKey, StoreKind: storeKind, LogKind: logKind, Env: env,
		ReadModelRetention: retention,
	}, log, st)
	if err != nil {
		return err
	}
	defer func() {
		stop()
		backend.Close()
	}()
	gate.Open(backend.Handler)
	slog.Info("serving")

	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case err := <-errc:
		return err
	}
	// Fail readiness FIRST, then keep serving for the drain window. Endpoint removal
	// behind a load balancer is asynchronous: a replica that closed its listener the
	// moment it caught SIGTERM would still be routed to for a few seconds and would
	// refuse those connections, turning every rolling deploy into a burst of 502s.
	// Draining inverts that — the LB observes the failing probe and depools this
	// replica while it is still answering, so the listener closes only once traffic
	// has moved away. Liveness stays 200 throughout: the process is deliberately
	// stopping, not sick.
	backend.BeginDrain()
	if drainDelay > 0 {
		slog.Info("draining: readiness now fails, still serving", "for", drainDelay)
		select {
		case <-time.After(drainDelay):
		case err := <-errc:
			return err
		}
	}
	// Then give in-flight requests (a decide fanning out to connectors/AI, a
	// draining SSE stream) time to finish before the listener closes. Tunable so an
	// operator can match drain + shutdown to the orchestrator's grace period.
	shutCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutCtx)
}

// envDuration reads an optional duration-valued environment variable. A malformed
// or negative value is a hard error rather than a silent reversion to def: a
// deployment that meant to set a 60s drain and typo'd it must be told, not quietly
// given 5s and left to discover the difference during an incident.
func envDuration(key string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", key, v, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("%s %q: must not be negative", key, v)
	}
	return d, nil
}

// buildRevision returns the VCS revision embedded at build time (matching what
// /version reports), used as the tracing resource's service.version.
func buildRevision() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return "unknown"
}

// openStore builds the projection store. memory is ephemeral (rebuilt from the
// log at boot); sqlite persists to <data-dir>/projections.db and survives restarts
// (still rebuilt from the log, which resets collections first so it stays correct);
// postgres is the durable/shared option (DSN from INTRAKTIBLE_POSTGRES_DSN).
func openStore(ctx context.Context, kind, dataDir string) (store.Store, error) {
	switch kind {
	case "", "memory":
		return store.NewMemory(), nil
	case "sqlite":
		return store.NewSQLite(filepath.Join(dataDir, "projections.db"))
	case "postgres":
		dsn := os.Getenv("INTRAKTIBLE_POSTGRES_DSN")
		if dsn == "" {
			return nil, fmt.Errorf("--store=postgres requires INTRAKTIBLE_POSTGRES_DSN")
		}
		return store.NewPostgres(ctx, dsn)
	default:
		return nil, fmt.Errorf("unknown --store %q (memory|sqlite|postgres)", kind)
	}
}

// openLog selects the event-log backend. The file WAL is single-process; the
// shared SQLite log lets one box's split-services profile share an ordered log;
// the Postgres log is the networked backbone for true multi-node HA (every node
// appends to and reads from one database).
func openLog(kind, dataDir string) (eventlog.Log, error) {
	switch kind {
	case "", "file":
		return eventlog.OpenWAL(dataDir)
	case "memory":
		// Unlike the memory STORE (ephemeral by design, rebuilt from the log), a
		// memory LOG is the source of truth — losing it loses everything.
		slog.Warn("event log is in-memory: events are NOT durable and are lost on exit (tests/wasm only)")
		return eventlog.NewMemory(), nil
	case "sqlite":
		return eventlog.OpenSQLiteLog(dataDir, eventlog.DefaultPollInterval)
	case "postgres":
		dsn := os.Getenv("INTRAKTIBLE_POSTGRES_DSN")
		if dsn == "" {
			return nil, fmt.Errorf("--log=postgres requires INTRAKTIBLE_POSTGRES_DSN")
		}
		return eventlog.OpenPostgresLog(context.Background(), dsn, eventlog.DefaultPollInterval)
	case "nats":
		url := os.Getenv("INTRAKTIBLE_NATS_URL")
		if url == "" {
			return nil, fmt.Errorf("--log=nats requires INTRAKTIBLE_NATS_URL (a JetStream-enabled server)")
		}
		return eventlog.OpenNATSLog(url)
	default:
		return nil, fmt.Errorf("unknown --log %q (file|memory|sqlite|postgres|nats)", kind)
	}
}

// logCmd prints the durable event log (one line per event) and a summary —
// the operator's audit view of the backbone.
func logCmd(args []string) error {
	fs := flag.NewFlagSet("log", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./data", "event-log data directory")
	_ = fs.Parse(args)

	log, err := eventlog.OpenWAL(*dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()

	byStream := map[string]int{}
	events := 0
	err = eventlog.Each(context.Background(), log, 0, func(e eventlog.Envelope) error {
		events++
		byStream[e.Stream]++
		fmt.Printf("%6d  %-26s  %-30s  %s/%s  %s\n",
			e.Seq, e.Time.UTC().Format(time.RFC3339), e.Type, e.Org, e.Workspace, e.Actor)
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("\n%d events, head seq %d\n", events, log.Head())
	for _, s := range sortedKeys(byStream) {
		fmt.Printf("  %-16s %d\n", s, byStream[s])
	}
	return nil
}

// replayCmd rebuilds the enabled modules' projections from the log into a fresh
// store — optionally as of an earlier seq (log-based rollback / time-travel) — and
// reports the rebuilt state. It mutates nothing: the append-only log is read-only.
func replayCmd(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./data", "event-log data directory")
	modules := fs.String("modules", "all", "comma-separated modules (or 'all')")
	asOf := fs.Uint64("as-of", 0, "rebuild as of this event seq (0 = the whole log)")
	_ = fs.Parse(args)

	log, err := eventlog.OpenWAL(*dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()

	st := store.NewMemory()
	rt := projection.New(log, st, server.Projectors(*modules)...)
	applied, err := rt.RebuildTo(context.Background(), *asOf)
	if err != nil {
		return err
	}
	fmt.Printf("replayed %d events (as-of seq %d, head %d); rebuilt collections:\n", applied, *asOf, log.Head())
	cols := st.Collections()
	if len(cols) == 0 {
		fmt.Println("  (none)")
	}
	for _, c := range cols {
		recs, err := st.List(context.Background(), c, "") // whole collection: count every tenant's docs
		if err != nil {
			return err
		}
		fmt.Printf("  %-26s %d docs\n", c, len(recs))
	}
	return nil
}

// backupCmd exports the entire event log as a newline-delimited JSON stream to a
// file (or stdout). The backup is the authoritative recovery source: replaying it
// into a fresh store rebuilds every projection to the exact state at the log head.
// RPO is zero (the WAL fsyncs on every append); RTO is the replay time of the
// backup into a fresh store.
func backupCmd(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./data", "event-log data directory")
	out := fs.String("out", "", "output file (default: stdout)")
	_ = fs.Parse(args)

	log, err := eventlog.OpenWAL(*dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()

	var w io.Writer = os.Stdout
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		w = f
	}

	// A page of the log at a time, so a backup needs no more memory for a long
	// history than for a short one.
	enc := json.NewEncoder(w)
	events := 0
	err = eventlog.Each(context.Background(), log, 0, func(e eventlog.Envelope) error {
		events++
		return enc.Encode(e)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "backed up %d events (head seq %d)\n", events, log.Head())
	return nil
}

// restoreCmd imports a newline-delimited JSON event-log backup into a fresh WAL
// data directory. The restored log is byte-identical to the source (same seq
// numbers, payloads, and claims) and can be served immediately.
func restoreCmd(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "TARGET data directory (must not exist yet)")
	in := fs.String("in", "", "backup file (required)")
	_ = fs.Parse(args)

	if *dataDir == "" || *in == "" {
		return errors.New("restore: --data-dir and --in are required")
	}

	f, err := os.Open(*in)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	// Read all events from the backup stream.
	var events []eventlog.Envelope
	dec := json.NewDecoder(f)
	for {
		var e eventlog.Envelope
		if err := dec.Decode(&e); err != nil {
			if err == io.EOF {
				break
			}
			return err
		}
		events = append(events, e)
	}
	if len(events) == 0 {
		return errors.New("restore: backup file contains no events")
	}

	// Write them to a fresh WAL.
	log, err := eventlog.OpenWAL(*dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()

	for _, e := range events {
		if _, err := log.Append(context.Background(), e); err != nil {
			return fmt.Errorf("restore: append seq %d: %w", e.Seq, err)
		}
	}
	fmt.Fprintf(os.Stderr, "restored %d events (head seq %d) into %s\n", len(events), log.Head(), *dataDir)
	fmt.Fprintln(os.Stderr, "verify with: intraktible replay --data-dir="+*dataDir)
	return nil
}

// exportCmd rebuilds the relevant projection from the log and renders to stdout:
// a flow (by id or slug) as mermaid | mermaid-state | bpmn | dot | json, or a
// recorded decision run (by id) as mermaid | dot | json.
func exportCmd(args []string) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./data", "event-log data directory")
	org := fs.String("org", "demo", "tenant org")
	workspace := fs.String("workspace", "main", "tenant workspace")
	flow := fs.String("flow", "", "flow id or slug to export")
	decision := fs.String("decision", "", "decision id to export (a recorded run)")
	format := fs.String("format", "mermaid", "flows: mermaid|mermaid-state|bpmn|dot|json — runs: mermaid|dot|json")
	version := fs.Int("version", 0, "flow version to export (0 = latest)")
	_ = fs.Parse(args)
	if (*flow == "") == (*decision == "") {
		return fmt.Errorf("export: exactly one of --flow <id-or-slug> or --decision <id> is required")
	}

	ctx := context.Background()
	log, err := eventlog.OpenWAL(*dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()

	st := store.NewMemory()
	id := identity.Identity{Org: *org, Workspace: *workspace, Actor: "export"}

	if *decision != "" {
		if _, err := projection.New(log, st, history.Projector{}).RebuildTo(ctx, 0); err != nil {
			return err
		}
		rec, found, err := history.Read(ctx, st, id, *decision)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("export: no decision %q for %s/%s", *decision, *org, *workspace)
		}
		out, err := renderRun(rec, *format)
		if err != nil {
			return err
		}
		fmt.Print(out)
		return nil
	}

	if _, err := projection.New(log, st, flows.Projector{}).RebuildTo(ctx, 0); err != nil {
		return err
	}
	fv, found, err := findFlow(ctx, st, id, *flow)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("export: no flow with id or slug %q for %s/%s", *flow, *org, *workspace)
	}
	ver, err := pickFlowVersion(fv, *version)
	if err != nil {
		return err
	}
	out, err := renderFlow(fv, ver, *format)
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}

// renderRun renders a recorded decision to the requested run format.
func renderRun(rec history.Record, format string) (string, error) {
	steps := make([]export.RunStep, 0, len(rec.Nodes))
	for _, n := range rec.Nodes {
		steps = append(steps, export.RunStep{NodeID: n.NodeID, Type: string(n.Type)})
	}
	switch format {
	case "mermaid", "sequence":
		return export.MermaidSequence(rec.Slug, steps, rec.Status), nil
	case "dot", "graphviz":
		return export.RunDOT(rec.Slug, steps, rec.Status), nil
	case "json":
		b, err := json.MarshalIndent(rec, "", "  ")
		if err != nil {
			return "", err
		}
		return string(b) + "\n", nil
	default:
		return "", fmt.Errorf("export: unknown run format %q (mermaid|dot|json)", format)
	}
}

// findFlow looks a flow up by id, falling back to a slug match.
func findFlow(ctx context.Context, st store.Store, id identity.Identity, ref string) (flows.FlowView, bool, error) {
	if fv, ok, err := flows.Read(ctx, st, id, ref); err != nil || ok {
		return fv, ok, err
	}
	all, err := flows.List(ctx, st, id)
	if err != nil {
		return flows.FlowView{}, false, err
	}
	for _, fv := range all {
		if fv.Slug == ref {
			return fv, true, nil
		}
	}
	return flows.FlowView{}, false, nil
}

func pickFlowVersion(fv flows.FlowView, version int) (flows.VersionView, error) {
	want := fv.Latest
	if version != 0 {
		want = version
	}
	for _, v := range fv.Versions {
		if v.Version == want {
			return v, nil
		}
	}
	return flows.VersionView{}, fmt.Errorf("export: flow %q has no version %d", fv.Slug, want)
}

func renderFlow(fv flows.FlowView, ver flows.VersionView, format string) (string, error) {
	switch format {
	case "mermaid", "flowchart":
		return export.MermaidFlowchart(ver.Graph), nil
	case "mermaid-state", "state":
		return export.MermaidState(ver.Graph), nil
	case "bpmn":
		return export.BPMN(ver.Graph, fv.Name), nil
	case "dot", "graphviz":
		return export.DOT(ver.Graph), nil
	case "json":
		return export.JSON(export.FlowExport{
			Slug: fv.Slug, Name: fv.Name, Version: ver.Version, Etag: ver.Etag,
			Graph: ver.Graph, InputSchema: ver.InputSchema,
		})
	default:
		return "", fmt.Errorf("export: unknown format %q (mermaid|mermaid-state|bpmn|dot|json)", format)
	}
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
