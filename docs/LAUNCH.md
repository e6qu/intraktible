<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# Launch / operations checklist

A practical pre-launch and day-2 reference for running intraktible. The single binary
serves the API and the embedded UI; everything is configured by flags + environment.
For the full production runbook (Kubernetes/Helm, TLS, HA topology) see
[DEPLOY.md](./DEPLOY.md); for backups and disaster recovery see [DR.md](./DR.md).

## Production preflight

Set `INTRAKTIBLE_ENV=production` (or `--env=production`) and the server **refuses to
start** on insecure config rather than booting unsafely: a non-durable store/log is
refused, a missing `INTRAKTIBLE_ENCRYPTION_KEY` is refused (unless
`INTRAKTIBLE_ALLOW_PLAINTEXT_AT_REST=1`), session cookies are forced `Secure` and HSTS
is emitted, and the well-known dev key is never seeded. It warns on a single-process
`--log=file` and on `INTRAKTIBLE_CONNECTOR_ALLOW_PRIVATE`. Behind a TLS-terminating
proxy, set `INTRAKTIBLE_SECURE_COOKIES=1` (production defaults it on) and
`INTRAKTIBLE_TRUST_PROXY=1` to honor `X-Forwarded-Proto`. The `/v1/login` endpoint is
per-IP rate-limited. A durable-store install seeds no key — bootstrap the first admin
credential with `INTRAKTIBLE_BOOTSTRAP_API_KEY` (a real secret, ≥16 chars) or via SSO.

## Durability (pick per environment)

| Concern          | Dev default                              | Production                                                                                         |
| ---------------- | ---------------------------------------- | -------------------------------------------------------------------------------------------------- |
| Projection store | in-memory (rebuilt from the log at boot) | `--store=sqlite` (single node) or `--store=postgres` (`INTRAKTIBLE_POSTGRES_DSN`) for shared/large |
| Event log        | file WAL                                 | `--log=postgres` (or `nats`) for more than one replica; `--log=sqlite` on one host. Back it up     |
| Process roles    | `all`                                    | separate `api`, `worker`, and `scheduler` processes (see [DEPLOY.md](./DEPLOY.md))                 |

A durable store keeps read models for each build of the program. At boot a build
**resumes** what it wrote itself; the first start of a new release builds its own
from the log, beside the ones still being served, and the old ones are deleted
after a retention window ([DEPLOY](./DEPLOY.md#upgrades-rollbacks-and-read-models)).
The in-memory store always rebuilds from the log.

## Security toggles (set before exposing the API)

- **API keys** — issue scoped, role-bound keys via `POST /v1/api-keys`. Scope (`sandbox`/
  `staging`/`production`/`*`) is **enforced** on the decide endpoints, and is preserved across
  the API-key→session login exchange (a session cannot widen a scoped key). A key is issued only
  to a member of the workspace, for no more than the membership's role; suspending or revoking
  the membership stops the key. The dev seed key
  (`--dev-api-key`) is seeded **only with the in-memory store**, so a durable (production)
  deployment never boots with it regardless of the flag; issue managed keys instead.
- **Connector egress** — SSRF-guarded at dial time by default; `INTRAKTIBLE_CONNECTOR_ALLOW_PRIVATE`
  opens private/loopback targets (logged loudly) — leave **off** unless connectors must reach
  internal hosts.
- **Connector secrets at rest** — `INTRAKTIBLE_CONNECTOR_SECRET_KEY` (+ `…_KEYS_PREVIOUS` for
  rotation) or an external KMS via `INTRAKTIBLE_KMS_PROVIDER` (AWS / GCP). Credential config
  fields (`token`/`secret`/`api_key`/`auth`/…) are sealed under this key and never served back
  unredacted. Connector config is validated at **define** time, so a bad endpoint/credential
  fails on save, not on the first decide.
- **Connector auth** — the `http`/`graphql` connectors take an `auth` block (`bearer` | `header` |
  `basic` | `query` | `oauth2`) plus custom `headers`; `oauth2` is the client-credentials grant
  (token fetched from `token_url`, cached by its expiry, sent as a bearer). `plaid` and `stripe`
  are first-class provider adapters (preconfigured base URL + auth scheme — supply only credentials
  - the request).
- **SQL connector files** — `ITK_SQL_CONNECTOR_DIR` confines sqlite-connector databases to a
  directory (always read-only).
- **PII erasure** — configure erasure fields so recorded decision PII is crypto-shreddable.
- **Request bodies** are capped at 8 MiB (JSON endpoints); the large-job path is
  `POST …/decide/stream` (NDJSON, unbounded, streamed).
- **AI provider** — `INTRAKTIBLE_AI_BASE_URL` / `_API_KEY` / `_MODEL` enable a real LLM for
  AI nodes and the copilot. Without one, AI operations fail loudly; the canned Stub is
  opt-in only (`INTRAKTIBLE_AI_STUB=1`, dev/tests) — never silently substituted.

## Health & introspection

- `GET /healthz` — **liveness** + projection/log/scheduler health (503 `degraded`
  if projection consumption, the live log, or any configured background sweep
  failed; a later successful tick clears only that scheduler's latched failure).
- `GET /readyz` — **readiness**: 503 (`starting`, then `rebuilding`) until this replica's
  projections have caught up to the log head, then 200 (`ready`); 503 again if another build
  takes over its read models. `/healthz` is 200 (`starting`) throughout a start, so wait on
  this one to know the process takes requests. Wire it as the readiness probe so a rolling deploy never
  routes traffic to a pod still rebuilding its read models. Reports `{applied, head}`.
- `GET /version` — build revision + Go toolchain (confirm what's deployed).
- `GET /metrics` — Prometheus exposition (unauthenticated, aggregate counters only): HTTP
  request rate/latency by route, projection freshness (`intraktible_projection_applied_seq`) +
  errors, scheduler ticks, Go runtime/process. Point a Prometheus scrape at it.
- `GET /openapi.json` + `GET /docs` — the served API contract; `GET /v1/flows/{slug}/openapi.json`
  is a per-flow contract for integrators.

## Observability

- Decisions are event-sourced and replayable; `GET /v1/decisions` filters by
  flow/environment/status/time, business reference, correlation id, entity, and
  top-level scalar metadata. `GET /v1/decisions/summary` reports running,
  retrying, abandoned, failed, suspended, and completed work plus recovery
  attempts that need attention.
- Flow monitors (`distribution_drift` etc.) + the immutable audit log (`GET /v1/audit`).
- **Model drift** — `GET /v1/models/{name}/drift` (PSI vs a captured baseline; `?window=Nd`),
  with a `POST …/monitor` PSI threshold.
- Optional schedulers: `INTRAKTIBLE_MONITOR_INTERVAL` (e.g. `1m`) drives every
  enabled timed sweep on that cadence: flow monitors, model drift, scheduled
  deployment activation/revert, case SLA reminders/breaches/retryable delivery,
  and retention policy. Monitor/drift notifications fire on state edges rather
  than every tick. `INTRAKTIBLE_MODEL_DRIFT_WINDOW` (days) narrows the drift
  window (default: all-time cumulative).
- Production process ownership: API replicas use `--process-role=api`, a
  horizontally scalable worker pool uses `--process-role=worker`, and the
  timed sweeps run in `--process-role=scheduler` replicas, one of which leads at a time. A local
  monolith uses `all`. Workers scan interrupted decisions on
  `INTRAKTIBLE_DECISION_RECOVERY_INTERVAL` (positive duration, default `1s`) and
  own asynchronous agent attempts through durable leases.

## Quality gate (CI parity)

`make ci` runs the complete Go gate locally: gofmt, vet, golangci-lint, gosec,
dupl, deadcode, govulncheck, AGPL licenses, and race tests. The `web` and `e2e`
CI jobs run Prettier, oxlint with the security rules, Svelte typechecking, Vitest, and
Playwright. The pre-push gate additionally runs the embedded-binary smoke.
`make check` is the fast Go subset.
`SHAUTH_SOURCE_DIR=/path/to/shauth make test-shauth-sso`
additionally builds a real Shauth + Ory Hydra + PostgreSQL stack and drives
direct login, app-catalog SSO, identity display, every logout surface, local
revocation, global provider logout, verified Back-Channel Logout delivery, and
protected-route re-entry in a browser. The exact pinned Shauth artifact supplies
the production Ory Hydra build, including its audited short-lived `exp` claim on
logout tokens; the relying party rejects missing and expired claims.
Pre-commit + pre-push hooks run the same project-local targets.
