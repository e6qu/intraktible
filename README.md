<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# intraktible

An open-source, self-hostable **governed decision platform**, with a credit-lending compliance
vertical: build decision flows visually, run them deterministically, and keep every decision
replayable from an append-only event log. Each thing that reaches production has one path there: a
flow through reviewed changes, a model through recorded lineage, an AI agent through a reviewed
release, a traffic split through a governed experiment.

- **decision-engine/** — visual flow builder and execution runtime; governed authoring and
  four-eyes deployment; experiments with decision-linked outcomes; durable batch and backtest jobs;
  model registry with drift and performance monitoring
- **case-manager/** — governed case types, routing and queues, bulk review, evidence, independent
  QA, SLA operations, analytics, and exact resume of a decision suspended for human review
- **context-layer/** — entities, events, point-in-time features, and connectors to outside data
- **agent-manager/** — LLM task agents inside flows and case work: drafts for the sandbox, and
  governed releases, evaluations, and deployments for everywhere else

Around those: a modeling pipeline (dataset snapshots, training and evaluation jobs), a model-risk
inventory, and a credit-lending compliance set (fair-lending screening, adverse-action notices,
reconsideration, consent, retention, erasure).

**Stack:** Go (functional core / imperative shell) · SvelteKit + Svelte Flow, embedded in the
binary · a pluggable append-only **event log** (file WAL, SQLite, Postgres, NATS) with JSONB
projections (memory, SQLite, Postgres) · a modular monolith that also splits into services ·
OIDC/SAML SSO, SCIM, RBAC · a pluggable AI provider.

**Honest status.** Everything above is implemented and tested, including the tenancy control
plane: organization, workspace, and membership status govern every request and every background
job, and quotas refuse the work they meter. Three older paths have been retired in favour of the
governed ones (deployment-level traffic splits, registry agents outside the sandbox, models without
lineage); what a workspace still runs on them is listed on its **Retired paths** page with the step
for each. What is still open is in [BUGS.md](BUGS.md). Where intraktible is thin compared with
commercial platforms is in [docs/GAPS.md](docs/GAPS.md).

Start at **[AGENTS.md](AGENTS.md)** to contribute; **[PLAN.md](PLAN.md)** has the architecture and
roadmap; a runnable walkthrough is in **[docs/EXAMPLE.md](docs/EXAMPLE.md)**.

**Live demo:** the real Go backend, compiled to WebAssembly, runs entirely in the browser (no server;
a seeded event log replays at boot) at
**[e6qu.github.io/intraktible/demo/](https://e6qu.github.io/intraktible/demo/)** — explore every persona
without signing up. AI responses in the demo are simulated; everything else is the same code a
self-hosted deployment runs.

**AI-readable pages:** every page of the UI exports itself for an AI agent — **Copy for AI** in the
header (or the page guide's export row) produces a semi-structured markdown document: what the page
is, the exact REST calls it made this visit (the same `/v1` API serves self-hosted deployments;
OpenAPI 3.1 at `/openapi.json`), and a summary of its current content.

**Quick start:** `make dev`, then open **http://localhost:5173** and sign in with the dev key
`dev-sandbox-key`. Everything else is below.

## Running locally

It's **one binary** — `intraktible` — that runs the whole platform or any subset, with pluggable
storage. The different "ways to run it" are just flags on the same `serve` command; pick a path.

**Prerequisites:** Go **1.27+** (backend) · Node **22.17+** (only to build or dev the UI) · Docker (optional).

### Fastest path — full-stack dev with hot reload

```sh
make dev
```

Starts the Go API on **:8080** and the SvelteKit dev server on **:5173** (hot-reload, proxying API
calls to the backend) in one command. Open **http://localhost:5173** and sign in with the seeded dev
key **`dev-sandbox-key`**. Ctrl-C stops both.

### Run the single binary (UI embedded, production-like)

```sh
make run                       # build + serve everything → http://localhost:8080
go run ./cmd/intraktible serve # no build step; serves the full API + a placeholder UI page
make dist && ./bin/intraktible serve   # self-contained artifact: the real UI baked into the binary
```

These serve the embedded SPA on **:8080** — no Node needed at runtime.

### One command, many ways — `serve` flags

| Flag | Default | What it does |
| --- | --- | --- |
| `--modules` | `all` | Which modules run — `all` (every product module), or a comma list of `decision-engine,case-manager,context-layer,agent-manager`. The `hello` example slice is not part of `all`; name it to run it (`all,hello`) |
| `--store` | `memory` | Projection store: `memory` (ephemeral, rebuilt from the log) · `sqlite` (durable, `<data-dir>/projections.db`) · `postgres` (`INTRAKTIBLE_POSTGRES_DSN`) |
| `--log` | `file` | Event log: `file` (single-process WAL) · `sqlite` (shared across processes — used by the split profile) · `postgres` (`INTRAKTIBLE_POSTGRES_DSN`) · `nats` (JetStream HA, `INTRAKTIBLE_NATS_URL`) |
| `--addr` | `:8080` | Listen address |
| `--data-dir` | `./data` | Where the event log (and the SQLite store) live |
| `--dev-api-key` | `dev-sandbox-key` | Seed a dev admin key — **in-memory store only**; ignored with a durable store, so production never boots with it (set empty to disable) |

```sh
intraktible serve                                       # modular monolith, in-memory
intraktible serve --modules=decision-engine             # run just one module
intraktible serve --store=sqlite                         # projections survive restarts
INTRAKTIBLE_POSTGRES_DSN=postgres://… intraktible serve --store=postgres
```

Read models are always a fold of the append-only event log, so your data survives a store swap. The
in-memory store rebuilds them at every start. A durable store keeps them for each build of the
program: a restart resumes, and the first start of a new release builds its own from the log,
beside the ones still being served
([what an upgrade does](docs/DEPLOY.md#upgrades-rollbacks-and-read-models)).

### Operate the log (same binary, no server)

```sh
intraktible log                       # print the event log + a per-stream summary
intraktible replay                    # rebuild projections from the log into a fresh store
intraktible replay --as-of 42         # time-travel: rebuild as of seq 42 (read-only rollback)
intraktible export --flow credit --format mermaid   # export a flow: mermaid | mermaid-state | bpmn | dot | json
intraktible export --decision <id> --format dot      # export a recorded run: mermaid | dot | json
intraktible legacy                    # against a running server: what still runs on a retired path, and the step for each
```

### Docker (no Go/Node toolchain needed)

```sh
cd deploy
docker compose up                     # monolith → http://localhost:8080
docker compose --profile split up     # one container per module (:8081–:8084), shared SQLite log
                                      # authenticate with the key set in the compose file:
                                      #   curl -H 'X-Api-Key: split-profile-local-dev-key' localhost:8081/v1/me
docker compose --profile pg up        # add a Postgres projection store
```

**Production** — deploy on Kubernetes with the Helm chart in [`deploy/helm/intraktible`](deploy/helm/intraktible)
(API tier + scalable durable-worker tier + leader-elected scheduler tier,
`/healthz`+`/readyz` probes, HPA/PDB, hardened securityContext), or single-host
with [`deploy/docker-compose.prod.yml`](deploy/docker-compose.prod.yml).
Set `INTRAKTIBLE_ENV=production` and the server refuses to boot on insecure config. Full
runbook: [docs/DEPLOY.md](docs/DEPLOY.md); backups/DR: [docs/DR.md](docs/DR.md).

### Configuration (environment variables)

| Variable | Purpose |
| --- | --- |
| `INTRAKTIBLE_AI_BASE_URL` · `_API_KEY` · `_MODEL` · `_PROVIDER` | Use a real OpenAI-compatible AI provider. Without one, AI nodes/agents/copilot **fail loudly** |
| `INTRAKTIBLE_AI_STUB` | Opt in to the deterministic canned Stub provider (dev/tests only — never silently substituted) |
| `INTRAKTIBLE_AI_PRICES` | Per-model token prices (e.g. `gpt-4o=2.5/10`, USD per million input/output tokens) to derive AI run cost on the Observability page |
| `INTRAKTIBLE_SOURCE_URL` | Where the source of **your** build is published, if you run a modified version. `GET /source` and the page footer offer it to every user, as AGPL §13 requires; unset, they point at this build's commit in the upstream repository |
| `INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS` | The publishers whose signatures an external model artifact may carry, as `name=key,name=key` with base64url Ed25519 public keys. Unset, no external artifact can be registered. An artifact is promoted only after the platform fetches its bytes from the `https` location it was registered with and finds the registered hash. An artifact in the `intraktible-model-spec` format is also how a model that was not trained by a governed job gets the lineage an approval requires: the platform reads the model's spec from those bytes |
| `INTRAKTIBLE_MODELING_COMPUTE_UNIT_USD` | What you pay for one modeling compute unit, in USD. Without it the feature catalogue reports compute units and no cost |
| `INTRAKTIBLE_POSTGRES_DSN` | Postgres DSN for `--store=postgres` / `--log=postgres` |
| `INTRAKTIBLE_MONITORING_TOKEN` | Optional deployment-only bearer credential (at least 32 non-whitespace characters) for `GET /monitoring/observation`. The endpoint reports projection, event-log, scheduler/worker, and process evidence using `e6qu.monitoring/v2`; without a token it refuses every caller |
| `INTRAKTIBLE_NATS_URL` | NATS server URL for `--log=nats` (JetStream; the account must create/update the event stream, publish `intraktible.events` + `intraktible.events.claim.*`, and support multi-filter consumers) |
| `INTRAKTIBLE_CONNECTOR_ALLOW_PRIVATE` | Let HTTP connectors reach private/loopback hosts (off by default — SSRF guard) |
| `INTRAKTIBLE_OTEL_EXPORTER` · `_SAMPLE_RATIO` | OpenTelemetry tracing: `stdout` or `otlp` (off by default; OTLP endpoint via the standard `OTEL_EXPORTER_OTLP_*` vars) |
| `INTRAKTIBLE_AI_RATE_LIMIT_RPS` · `_BURST` | Per-provider AI rate limit (token bucket; off by default) |
| `INTRAKTIBLE_AI_GUARDRAIL_PII` · `_REDACT_FIELDS` · `_BLOCK_INJECTION` | AI guardrails: redact PII in prompts/output, mask structured fields (CSV), block prompt-injection (off by default) |
| `INTRAKTIBLE_LOGIN_RATE_LIMIT_RPS` · `_BURST` | Per-client login token bucket (defaults 10 requests/s, burst 30; RPS `0` disables). Invalid/negative values, or a zero burst while enabled, refuse startup |
| `INTRAKTIBLE_PROCESS_ROLE` | Background ownership: `all` (single-process default), `api`, `worker`, or `scheduler`. Production HA uses separate roles so API replicas never recover durable work |
| `INTRAKTIBLE_DECISION_RECOVERY_INTERVAL` | Positive worker scan cadence for interrupted decisions (default `1s`); malformed/non-positive values refuse startup |
| `INTRAKTIBLE_PACK_PUBLISHER_KEYS` | Comma-separated `publisher=<base64 Ed25519 public key>` entries: the publishers whose signed solution packs this deployment registers (`intraktible packs keygen` prints an entry). Empty means only the first-party packs in the binary can be installed; a malformed entry refuses startup |
| `INTRAKTIBLE_DELIVERY_INTERVAL` | Positive cadence at which durable deliveries are considered for their next attempt (default `15s`); malformed/non-positive values refuse startup |
| `INTRAKTIBLE_MONITOR_INTERVAL` · `INTRAKTIBLE_MODEL_DRIFT_WINDOW` | Scheduler cadence (e.g. `1m`) and optional recent model-drift window in non-negative days; malformed values refuse startup |
| `INTRAKTIBLE_DECIDE_EVAL_TIMEOUT` | Positive Go duration limiting expression/Code evaluation per decision (for example `2s`); malformed/non-positive values refuse startup |
| `INTRAKTIBLE_ENCRYPTION_KEY` · `_KEYS_PREVIOUS` | Encryption at rest for event payloads + projection store (base64/hex 32-byte key; previous keys retained for zero-downtime rotation; off by default) |
| `INTRAKTIBLE_KMS_PROVIDER` · `_KEY` | Seal connector credentials via an external KMS (`aws`\|`gcp`) so the key never leaves the provider |
| `INTRAKTIBLE_BOOTSTRAP_API_KEY` | Seed an operator-chosen admin key on **any** store (≥16 chars), so a self-hosted install can get its first credential without SSO. Re-added each boot; rotate to a managed key and unset it |
| `INTRAKTIBLE_SINGLE_REPLICA` | Declare that exactly one replica runs, permitting `--log=file` in production. Without it a production boot with the single-process WAL is **refused** — each replica would keep a divergent copy of the event log |
| `INTRAKTIBLE_DRAIN_DELAY` · `_SHUTDOWN_TIMEOUT` | Shutdown timing (defaults 5s · 30s). On `SIGTERM` the replica fails `/readyz` but keeps serving for the drain delay — so the load balancer depools it before the listener closes — then finishes in-flight requests within the timeout. Both are validated at startup |

Explicit boolean switches accept only `1/0`, `true/false`, `yes/no`, or `on/off`;
typos refuse startup rather than silently changing security or runtime behavior.

### See it end-to-end

```sh
./examples/demo.sh                    # seeds context + an agent, runs a flow, opens a case
```

A narrated walkthrough is in **[docs/EXAMPLE.md](docs/EXAMPLE.md)**. Quality gates: `make check` (fast)
or `make ci` (the full gate CI runs).

## License
**AGPL-3.0-or-later** — see [LICENSE](LICENSE). Every dependency must be AGPL-compatible
(MIT/BSD/ISC/Apache-2.0/MPL-2.0 or compatible copyleft); **SSPL, BUSL/BSL, Elastic License, Commons
Clause, and GPL-2.0-only are disallowed**, enforced in CI for Go and npm dependencies (`make licenses`). Every dependency is pinned and adopted only
after 72 hours in public (`make cooldown`).
Policy & vetted-deps table: [docs/LICENSING.md](docs/LICENSING.md). As a network service, AGPL §13
applies — hosted instances must offer their source.

> Independent reimplementation of the *concepts* — not affiliated with or derived from any vendor's
> code/assets. Research basis is in the parent directory (`../specs/`, `../docs/`).
