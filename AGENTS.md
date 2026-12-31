<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# AGENTS.md — start here

Entry point for any agent (or human) picking up **intraktible**: an open-source,
AGPL-3.0-or-later, self-hostable decision platform. `CLAUDE.md` is a symlink to this file.

## Where to read, in order

1. **[STATUS.md](STATUS.md)** → **[DO_NEXT.md](DO_NEXT.md)** — what is in flight and what to pick up
   next. Always read these first.
2. **[PLAN.md](PLAN.md)** — architecture, locked decisions, what is delivered, the roadmap. Source of
   truth.
3. **[BUGS.md](BUGS.md)** — what is wrong right now.
4. **[docs/CONVENTIONS.md](docs/CONVENTIONS.md)** and **[docs/LICENSING.md](docs/LICENSING.md)** —
   how we express things, and the dependency allow/deny rules (CI-enforced).
5. Component guides: [decision-engine](decision-engine/README.md) ·
   [case-manager](case-manager/README.md) · [context-layer](context-layer/README.md) ·
   [agent-manager](agent-manager/README.md) · [platform](platform/README.md).

The research the design started from (`../specs/`, `../ENDPOINTS.md`, `../docs/`) is one level up.
It is research only — **do not** mix it into this repo.

## Status

intraktible is an event-sourced **decision platform with a governance layer**: a Decision Engine
(flow builder, deterministic execution, experiments, models), Case Manager, Context Layer, and Agent
Manager over a shared `platform/`, plus a credit-lending compliance vertical.

- **Real and tested:** the event-sourced core, decision execution, governed authoring and delivery,
  experiments and outcomes, case operations, context data and connectors, the modeling pipeline, the
  agent runtime, solution packs, SSO/SCIM/RBAC, the tenancy control plane (status, membership, and
  quotas govern requests and background work), encryption and erasure, the scheduler, backup and
  restore.
- **Converged:** agents, model intake, and traffic splitting each have one governed path
  ([PLAN.md](PLAN.md) §8b.9a, tranche E12). The older paths are retired, not removed from history:
  what already ran on them keeps serving and replays unchanged, and `GET /v1/legacy-dependencies`
  lists it with the step that replaces each.

Do not treat a document's claim as evidence. A previous round marked a tranche delivered when its
endpoints only recorded intent — check the code path that acts.

**The demo is the real backend.** The hosted demo boots the Go backend compiled to wasm
(`cmd/intraktible-wasm` in a worker; `web/src/lib/backend/` is the transport). There is no
TypeScript mock. The seeded history (`cmd/intraktible-seed` → `web/static/demo-seed.json`,
regenerate with `make demo-seed`) is a real event log replayed through `server.New` at boot. AI
responses in the demo are simulated and must be labelled as such.

## The design in one breath

- **Backend:** Go, functional core / imperative shell. A pluggable **append-only event log** (file
  WAL, SQLite, Postgres, NATS) is the source of truth; **JSONB projections** are rebuilt views. That
  gives exact replay and log-based rollback.
- **Shape:** a modular monolith that also splits into services, by module (`--modules`) and by
  process role (`api`, `worker`, `scheduler`). Everything is scoped to organization and workspace.
- **Frontend:** SvelteKit + Svelte Flow, embedded in the binary. Light and dark themes; self-hosted
  fonts, no runtime CDN.
- **Navigation:** the header groups a persona's destinations by job (build, operate, models,
  measure, govern, admin). The API client is `#lib/api`: `web/src/lib/api.ts` re-exports one module
  per job from `web/src/lib/api/`. The flow page keeps the canvas, the draft, and the test run;
  each tab's panel is a component beside it.
- **Personas:** a client-side "view as" switch re-prioritises navigation, home dashboard, and visual
  treatment for nine viewers (designer, developer, risk operator, team manager, product, modeler,
  model validator, executive, evaluator). It is a presentation preference, **not** RBAC — RBAC is
  five server-enforced roles. The Admin surface (the audit ledger) looks the same for every persona.
- **Keyboard and small conveniences:** a ⌘K command palette (`lib/CommandPalette.svelte`), a `?`
  shortcuts overlay, click-to-copy identifiers (`lib/Copyable.svelte`), live relative timestamps
  from one shared clock (`lib/time.ts`), shared table, empty-state, and skeleton styles, in-flight
  states on async actions.
- **Flow export:** Mermaid, BPMN, Graphviz DOT, and round-trippable JSON.

Details: [PLAN.md §3](PLAN.md#3-architecture).

## Non-negotiable conventions

See **[docs/CONVENTIONS.md](docs/CONVENTIONS.md)** for how we express things (named-type enums and
the wire-string boundary, when to use `platform/mo` vs idiomatic `(T, ok)`, `identity.New` at
external-input boundaries, publish-time flow validation, the projection store contract, and the
items deliberately left undone so they aren't "finished" by mistake).

- **Functional core / imperative shell**: pure logic in `domain/`; I/O only in `service/`.
- **Deterministic core** (prerequisite for replay): no wall clock or randomness in core except via
  injected, recorded effects.
- **Fail loudly** — no silent fallbacks, empty catches, or "log and continue" in logic (network
  retries are fine).
- **Make it real** — a surface that records an intent the system does not act on is a defect.
  Evidence the platform can produce itself (a delivery, a fetch result, a signature check) is never
  accepted from the caller.
- **Tenant scope in every fold** — a command that folds a tenant-scoped stream filters on the
  envelope's org and workspace.
- **License**: `AGPL-3.0-or-later`; SPDX header on every file
  (`SPDX-License-Identifier: AGPL-3.0-or-later`); dependencies must pass the license gate
  ([docs/LICENSING.md](docs/LICENSING.md)).
- **Announce external dependencies first**: before adding or replacing any library, runtime, build
  tool, service, or container-image dependency, tell the user what is proposed, why it is needed,
  who owns it, its license and security implications, and the in-repo alternative. Do not change
  dependencies until that announcement has been made.
- **Dependency cooldown**: a Go module, Go tool, npm package, GitHub Action, or container image
  is adopted only once it has been public for 72 hours, and every one is pinned to an exact
  version. `make cooldown` and `make image-pins` enforce it; CI runs the cooldown before any
  job installs anything. The only exception is an entry in `.dependency-cooldown.json` naming
  a HIGH or CRITICAL advisory that the version fixes
  ([docs/CONVENTIONS.md](docs/CONVENTIONS.md#dependency-cooldown)).
- **One open PR at a time**: never keep more than one pull request open on this repo. Land (or
  close) the current PR before opening the next.
- **Remote state is authoritative**: before editing or pushing, fetch the freshest `origin/main` and
  any existing remote PR head, compare them deliberately with the local branch and worktree, and
  reconcile or rebase without discarding uncommitted work. Never assume a local branch is current.
- **Fat PRs over anemic ones**: prefer one large PR that bundles substantial, related work over a
  trail of tiny PRs — explicitly fine even against the usual "small, focused PR" norm. Fold
  incidental changes (CI tweaks, doc lines, drive-by fixes) into the next substantial PR.
- **Docs cadence**: update [PLAN.md](PLAN.md) and [BUGS.md](BUGS.md) in the **same PR** that ends a
  phase. A tranche is delivered when its exit evidence is met, not when its PRs merge.
- **No phase/issue refs in source** — keep the "why" in commit messages, not code comments.
- Strict linting, **dead-code**, and **copy-paste** detection are CI gates.

## Per-component layout (every component)

`domain/` (pure) · `events/` (event payloads) · `command/` (validate → emit) · `projection/`
(events → JSONB) · `service/` (HTTP + wiring).

## Build / run

- `make build` — the Go binary (embeds whatever is in `platform/web/assets`: the committed
  placeholder, or the real UI if `make web` ran). `make web` — build the SvelteKit UI and copy it
  into the embed dir. `make dist` — the full self-contained artifact. `make dev` — API plus the
  Vite dev server with hot reload.
- `make check` — fast gate. `make ci` — everything CI runs.
- Run: `intraktible serve --modules=all` (monolith) or `--modules=decision-engine` (split). The
  projection store is `--store=memory` (default, ephemeral), `sqlite`, or `postgres`; the log is
  `--log=file`, `sqlite`, `postgres`, or `nats`. Projections rebuild from the log on boot.
- Operate: `intraktible log` prints the event log and a per-stream summary; `intraktible replay
  [--modules] [--as-of <seq>]` rebuilds projections into a fresh store (`--as-of` is a read-only
  log-based rollback); `intraktible backup` / `restore` move the log as NDJSON; `intraktible
  check-config` runs the production preflight. `GET /healthz` returns 503 when a projection or
  scheduler error has stopped work.
- Every command handler takes a `WithNow` clock override for deterministic tests.

## Testing and quality gates (enforced, not optional)

- **Test pyramid, per module:** pure **unit** tests (`domain/`, platform packages) → **integration**
  (command → event → projection → replay) → **API HTTP e2e** (`*_e2e_test.go` via the
  `platform/testutil.StartAPI` harness) → **UI e2e** (`web/e2e/*.spec.ts`, Playwright over the real
  Go API; `web/e2e-demo` over the wasm backend; `web/e2e-embedded` over the built binary).
- **A test must exercise the behaviour, not the ledger.** A lifecycle test that asserts an event was
  appended proves nothing about whether pausing a thing stops it.
- **Pre-commit pipeline** ([`.pre-commit-config.yaml`](.pre-commit-config.yaml)) — run
  `pre-commit install` once. Commit stage: autoformat, strict lint, typecheck, SAST, unit +
  integration + API-e2e tests. Push stage: race tests, dead-code, copy-paste, vulnerability,
  license, Playwright. Hooks call the same `make` targets and npm scripts as CI.

## Continuity files (read these before doing anything)

Long tasks outlive a session: context gets compacted, sessions end, a different agent picks the work
up. Four root-level files carry that state, and keeping them current is part of the work.

- **[STATUS.md](STATUS.md)** — the task, the user's standing rules, and what is and is not real.
  One screen. **Read this first.**
- **[DO_NEXT.md](DO_NEXT.md)** — the ordered live queue, each entry with enough evidence
  (`file:line`, the failure, the chosen fix) to be actioned cold, plus `CONFIRMED-OK` items so
  settled questions are not re-investigated.
- **[WHAT_WE_DID.md](WHAT_WE_DID.md)** — one line per merged PR with its commit.
- **[PLAN.md](PLAN.md)** — the plan of record (§8 delivered, §8b roadmap).

Update them **as you go**, not at the end. When a `DO_NEXT.md` item is finished, add its line to
`WHAT_WE_DID.md` and delete it from the queue. Keep all four short: detail belongs in PR
descriptions and commit messages, where it cannot go stale.

## Git / identity (this repo)

Author **Adrian Mârza**, committer email `2966430+e6qu@users.noreply.github.com`, pushes use the
**e6qu** SSH key (`core.sshCommand` is pinned to `~/.ssh/id_ed25519_e6qu`). Remote: `origin` →
github.com/e6qu/intraktible; work lands via PRs to `main` (one open PR at a time).
