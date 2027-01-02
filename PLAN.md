<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# intraktible — plan of record

> The architecture, what has been delivered, and what comes next. Source of truth for scope;
> updated in the same PR that ends a phase. **New here? Start with [AGENTS.md](AGENTS.md).**
> What is wrong right now is in [BUGS.md](BUGS.md); the live queue is [DO_NEXT.md](DO_NEXT.md).

`intraktible` is an independent open-source implementation of the _concepts_ of a commercial agentic
decision platform, not a copy of any vendor's code or assets. The research it started from lives one
level up (`../specs/`, `../docs/`) and is never mixed into this repository.

**License: `AGPL-3.0-or-later`** ([`LICENSE`](LICENSE), policy in [`docs/LICENSING.md`](docs/LICENSING.md)).
Every dependency must be AGPL-compatible; SSPL, BUSL/BSL, Elastic License, Commons Clause,
GPL-2.0-_only_, and proprietary licenses are disallowed and fail CI. As a network service, AGPL §13
applies: a hosted instance must offer its source to its users. `GET /source` and the footer of
every page carry that offer; a modified build sets `INTRAKTIBLE_SOURCE_URL`.

---

## 1. What the product is

A self-hostable, event-sourced **governed decision platform**, with a credit-lending compliance
vertical. Each product concept has one model, one governance path, and one place in the UI: a flow
is authored as a draft and delivered through review; an AI node outside the sandbox runs a reviewed
agent release; a model reaches production only with lineage; traffic is split by a governed
experiment. Four components carry the product:

| Dir                | Component           | One-liner                                                                |
| ------------------ | ------------------- | ------------------------------------------------------------------------ |
| `decision-engine/` | **Decision Engine** | Visual builder and deterministic runtime for versioned decision flows    |
| `case-manager/`    | **Case Manager**    | Governed queues, routing, evidence, and QA for human review              |
| `context-layer/`   | **Context Layer**   | Entities, events, point-in-time features, and connectors to outside data |
| `agent-manager/`   | **Agent Manager**   | LLM task agents: definitions, runs, evaluation, governed releases        |

Around them:

- **Core supporting contexts:** `modeling/` (schemas, dataset snapshots, training and evaluation jobs,
  artifact registry), `mrm/` (model-risk inventory), `tenancy/` (organizations, workspaces,
  memberships), `platform/` (shared infrastructure, §5).
- **Lending compliance vertical:** `fairlending/`, `reconsideration/`, `registers/`, `retention/`, and
  `decision-engine/preapproval`.
- **Core ecosystem contexts:** `providers/` (the governed name every connector call goes through)
  and `packs/` (signed bundles installed through governed authoring).
- **Vertical content that belongs in packs:** the lending vertical above is not core. It is
  compiled in today; whether and when it becomes installable pack content is §10, question 1.
- **Scaffolding:** `hello/`, the original vertical slice. It is not a product surface and is not
  part of `--modules=all`; it runs only when named (`--modules=all,hello`).

---

## 2. Locked decisions

- **Backend:** Go, **functional core / imperative shell** — pure domain logic, side effects only at the
  edges. Strict linting, dead-code detection, and copy-paste detection are CI gates.
- **Frontend:** SvelteKit + Svelte Flow (`@xyflow/svelte`), TypeScript; one SPA, built to static
  assets and embedded in the Go binary.
- **Architecture:** a **modular monolith that also splits into services** — one binary runs every
  module or any subset (`--modules`), and separately takes a process role (`api`, `worker`,
  `scheduler`, or `all`).
- **Data:** an **append-only event log** is the source of truth; current state is a **JSONB
  projection** rebuilt from the log. This gives exact replay and log-based rollback. Storage is
  pluggable on both sides.
- **Multi-tenancy:** every event and projection is scoped to `(org, workspace)` from day one.
- **AI:** a pluggable provider interface. One adapter ships — an OpenAI-compatible HTTP client — and
  there is no silent stub: without a configured provider, AI operations fail loudly.
- **Auth:** API keys with environment scopes, session login, OIDC and SAML SSO, SCIM provisioning,
  five RBAC roles (viewer < operator < editor < approver < admin).

### Engineering principles

- **Fail loudly** — no silent fallbacks, empty catches, or "log and continue" in logic. Retries for
  genuine network unreliability are fine.
- **Deterministic core** — decision execution is reproducible from recorded inputs. No wall clock or
  randomness in the core except as injected, recorded effects.
- **A surface acts or does not exist** — an endpoint, event, or control that records an intent the
  system does not act on is a defect (§8b.9a).
- Phase and issue references belong in commit messages and these docs, **not in source comments**.

---

## 3. Architecture

### 3.1 The event log (`platform/eventlog`)

An append-only, totally ordered log behind a small interface: `Append`, `Read`, `ReadPage`,
`ReadStream`, `ReadTenantStream`, and `Subscribe`. Backends: a segmented, self-archiving **file WAL**
(single-process), **SQLite** (shared across processes on one host), **Postgres** (the multi-replica
default), and **NATS JetStream**. Events are immutable JSON envelopes
`{id, org, workspace, stream, type, time, actor, seq, payload, unique?}`.

`unique` is an optimistic-concurrency claim the log enforces across the whole log: a second append
carrying the same key fails. It is what makes "fold, then append" safe across replicas, and every
backend passes one shared claim-contract test.

### 3.2 CQRS / hybrid event sourcing

- **Commands** validate against the pure domain, then append events.
- **Projections** consume the log and maintain JSONB read models in the store (memory, SQLite, or
  Postgres). A durable store keeps read models for each build of the program, with the last
  event each projector applied: the same build resumes, another builds its own from the log a
  page at a time beside the one serving, and a build's locked record is its single-writer lock
  across replicas and across processes split by module. Read models no process runs are retired
  after a retention window.
  Reads are eventually consistent, and commands return the sequence a client waits for.
- **Replay** rebuilds projections from the log, or re-runs a decision from its recorded inputs and
  effects.
- **Rollback** rebuilds the view as of an earlier sequence; the log is never mutated.

Every command-side fold over a tenant-scoped stream must filter on the envelope's org and workspace.

### 3.3 Decision execution as a logged stream

A decide call records `DecisionStarted`, a separate context snapshot (features, consent), one
`NodeEvaluated` per node, requested/succeeded/failed evidence for each external effect, and
`DecisionCompleted` or `DecisionFailed`. That stream is the decision history. Connect, AI, and Predict
effects are requested only when traversal reaches them; recovery reuses recorded results and never
repeats an indeterminate effect.

### 3.4 Functional core / imperative shell (per component)

```
<component>/
  domain/      # pure: types, decision logic, folds, validation — no I/O
  events/      # event payload definitions
  command/     # validate (pure) → append events
  projection/  # events → JSONB read models
  service/     # HTTP handlers, wiring, adapters
```

Cross-component calls go through a port declared by the consumer and an adapter wired in
`server/server.go`, the composition root. A component may fold another's published event types; it
does not reach into another's commands or projections.

### 3.5 Deployment shapes

- **Monolith:** one process, file or SQLite log, any store.
- **Split by module:** one process per component over a shared log.
- **Split by role (production):** API replicas, durable workers, and leader-elected scheduler
  replicas over Postgres. Helm chart, AWS ECS Terraform module, and compose files are in `deploy/`.
- **Browser:** the same backend compiled to WebAssembly runs in a worker for the public demo, over a
  seeded event log. There is no separate demo implementation.

---

## 4. Component scope

### 4.1 Decision Engine

- **Flow model:** a DAG of typed nodes with immutable, etag'd versions and a JSON Schema input
  contract per version.
- **Node types:** input, rule, split, assignment, scorecard, decision table (five hit policies plus
  aggregation), 2D matrix, code (Starlark), AI, connect, predict, manual review, reason, output — and
  an authoring-only subflow reference that is expanded before publication.
- **Authoring:** revisioned drafts, presence, reusable components, server-side semantic diff,
  changesets with independent review, canonical import/export.
- **Delivery:** sandbox, staging, and production deployments; four-eyes approval for production;
  scheduled activation; assertions and promotion gates; shadow evaluation; rollback.
- **Execution:** `POST /v1/flows/{slug}/{env}/decide` with idempotency, durable effects, recovery, and
  suspend/resume for human tasks; batch and durable population jobs.
- **Around it:** operational policies, governed experiments, decision-linked outcomes, model
  registry with drift and performance monitoring, monitors and SLOs, pre-approvals.

### 4.2 Case Manager

Cases open from a flow's manual-review node, an agent escalation, or directly. Immutable case-type
versions define fields, states, dispositions, evidence requirements, calendars, and role layouts.
Routing is by attribute, skill, capacity, and age with atomic claims. Bulk operations, saved views,
independent QA, validated outcomes, SLA sweeps with durable webhook delivery, and analytics.

### 4.3 Context Layer

Entities and events with durable ids, corrections, and retractions; windowed features computed
point-in-time (`as_of`) with versioning and a read-through cache; connectors (HTTP, GraphQL, SQL,
static, Plaid, Stripe, a bureau-shaped POST, in-process sanctions screening, an out-of-process
extension, and a labelled mock bureau) behind an SSRF egress guard with retry and circuit breaking.

### 4.4 Agent Manager

An agent is a configuration over the AI provider plus tools (connectors) and an optional
structured-output schema. Runs are recorded, so replay reads the recorded output. Asynchronous runs
are durable with leases, cancellation, and retry. A separate governed layer adds reusable templates,
immutable releases, evaluation campaigns, reviewed environment deployments, case assists, tool
approvals, and safety incidents. A flow's AI node names either a governed template or a registry
draft: outside the sandbox it is answered by the release deployed in the decision's environment,
and a flow version goes live there only on templates with an active release. A registry draft is
for sandbox drafting, and is released into governance with its cases as the suite it is reviewed
on.

---

## 5. Cross-cutting (`platform/`)

`eventlog` · `projection` · `store` · `identity` · `auth` (keys, sessions, OIDC, SAML) · `scim` ·
`httpx` (server, middleware, route authorization, browser gate) · `ai` · `effect` · `scheduler` and
`leader` · `secretbox` and `kms` (AWS, GCP) · `erasure` (crypto-shred, holds, retention) · `privacy`
(masking) · `consent` · `sharing` · `jurisdiction` · `audit` · `comments` · `notifications` ·
`metrics` · `monitoring` · `telemetry` (OpenTelemetry) · `openapi` · `schema` · `stats` · `web`
(embedded UI) · `testutil`.

---

## 6. Technology

Go: `expr-lang/expr` (expressions), `starlark-go` (Code node), `pgx`, `modernc.org/sqlite` (no CGO),
`nats.go`, `crewjam/saml`, `go-jose`, OpenTelemetry, the standard `net/http` mux. Frontend: SvelteKit,
`@xyflow/svelte`, TypeScript, Vitest, Playwright. Gates: `golangci-lint`, `gosec`, `deadcode`, `dupl`,
`govulncheck`, `go-licenses` for Go and `cmd/npmlicenses` for npm (`make licenses`), and a 72-hour dependency
cooldown (`make cooldown`, `docs/CONVENTIONS.md`). The dependency
table is in
[`docs/LICENSING.md`](docs/LICENSING.md). A new dependency is announced before it is added.

---

## 7. Repository layout

```
intraktible/
  AGENTS.md  STATUS.md  DO_NEXT.md  WHAT_WE_DID.md  PLAN.md  BUGS.md  README.md
  cmd/intraktible/         # the binary: serve, check-config, log, replay, backup, restore, export, …
  cmd/intraktible-wasm/    # the same backend for the browser demo
  cmd/intraktible-seed/    # generates the demo's seeded event log
  server/                  # composition root
  platform/                # shared infrastructure (§5)
  decision-engine/  case-manager/  context-layer/  agent-manager/
  modeling/  mrm/  tenancy/  fairlending/  reconsideration/  registers/  retention/
  providers/  packs/  hello/
  client/                  # Go SDK
  web/                     # SvelteKit SPA, TypeScript SDK, browser tests
  deploy/                  # compose, Helm chart, Terraform (AWS ECS)
  docs/  examples/  scripts/  pages/
```

---

## 8. Delivered

**MVP (phases 0–5).** The event log, projections, identity, and auth; the Decision Engine end to end;
the Case Manager with SLA tracking; the Context Layer with features and connectors wired into
decisions through ports; the Agent Manager with recorded runs and human escalation; replay and
rollback tooling and the split-services profile.

**Regulated lending and production (phases 6–11).**

| Phase | Delivered |
| --- | --- |
| 6 — Fair lending and adverse action | Disparate-impact (four-fifths) report from decision history; per-flow configuration; ECOA/Reg B notices from recorded reason codes, with the exact issued bytes retained. |
| 7 — Model governance | Model versions, four-eyes approval, independent validation evidence; Predict refuses an unapproved model outside sandbox. |
| 8 — Production hardening | Multi-replica-safe projection apply and bootstrap; log segmentation and archival; decide benchmark, resilience, and soak tests. |
| 9 — Connector resilience | Retry budget and per-connector circuit breaker. Breadth of maintained providers is not code and remains open. |
| 10 — Command-path performance | Tenant-stream indexes for command folds; indexed, paged decision history. |
| 11 — Regulatory data lifecycle | Legal hold, policy-driven retention, consent ledger with evidence, GLBA sharing opt-out, human reconsideration and contest, compliance registers, statutory retention clocks. |

**Also delivered outside a numbered phase:** OIDC and SAML SSO with front- and back-channel logout;
SCIM; AES-256-GCM encryption at rest with AAD binding and key rotation; external KMS for connector
credentials; PII masking; an indexed audit projection; OpenAPI 3.1 with Go and TypeScript SDKs; the
persona-aware UI; the WebAssembly demo; the AWS ECS Terraform module and Helm chart; the SR 11-7
model inventory.

The enterprise tranches E1–E8 are summarized in §8b. Per-PR history is in
[WHAT_WE_DID.md](WHAT_WE_DID.md).

---

## 8b. Roadmap

### 8b.1 Delivery shape — one serialized large PR per complete outcome

Work is carved into **large vertical pull requests**, strictly serialized: only one may be open at a
time. After it merges, fetch and reconcile `origin/main`, regenerate derived artifacts, then begin the
next. Every PR must:

- deliver its journeys through every layer that participates — domain, events, projections, HTTP,
  OpenAPI and SDKs, workers, UI, permissions, audit, replay, deployment configuration;
- preserve deterministic replay; recorded effects are explicit data, never hidden I/O during replay;
- carry unit, integration, HTTP, multi-replica or failure-injection, native browser, real-Wasm, and
  embedded-artifact coverage proportional to the slice;
- migrate old event and projection shapes deterministically or fail with an explicit error;
- update `PLAN.md`, `BUGS.md`, and `docs/JOURNEYS.md` in the same PR, so documentation never
  describes an aspirational contract as shipped; and
- announce any new dependency — owner, license, security posture, in-repo alternative — before
  introducing it.

A tranche may grow as cross-layer defects are found. It may not shed a required layer to reduce its
diff, and **it is not delivered until its exit evidence is met** — merging the PRs is not the test.

Market context and a feature-by-feature comparison are in
[docs/COMPETITIVE.md](docs/COMPETITIVE.md); competitor entries there are vendor claims, not tested
facts.

### 8b.2 – 8b.7 Tranches E1–E6 (delivered)

These were not re-audited on 2026-12-30; nothing read during that audit contradicts them.

| Tranche | PR | What it delivered |
| --- | --- | --- |
| **E1** — durable execution integrity (§8b.2) | #160 | Effects requested only when reached, with recorded evidence; decision idempotency and caller tracking; lease-owned cross-replica recovery; durable asynchronous agent runs; crash-idempotent side effects; API, worker, and scheduler process roles. |
| **E2** — experimentation, outcomes, population (§8b.3) | #161 | Experiments with exact-version arms, stable salted assignment, reached exposure, launch review, and guarded statistics; decision-linked outcomes with corrections and derived lineage; durable decision and backtest population jobs. |
| **E3** — enterprise case operations (§8b.4) | #162 | Immutable case-type versions; ordered routing with atomic claims; search, saved views, duplicates, bulk manifests, QA, analytics; evidence requirements gating outcomes; durable webhook attempts. |
| **E4** — collaborative authoring (§8b.5) | #163 | Revisioned drafts with conflicts and presence; changesets pinning exactly what was reviewed; reusable components with pins, cycle rejection, and consumer impact; canonical import that produces drafts, never publications. |
| **E5** — governed agentic operations (§8b.6) | #164 | Templates and immutable releases; repeated and adversarial evaluation with adjudication; reviewed environment deployments; failure-rate circuits and safety incidents; evidence-cited case assists with reviewer accountability. |
| **E6** — model and context data science (§8b.7) | #165, #166 | Governed source schemas and quality contracts; event-time corrections and backfills; point-in-time dataset snapshots; reproducible training jobs with signed artifacts; evaluation, lineage, and dependent-aware retirement. |

Limits of this work that the corrective program (§8b.9a) closed: flow AI nodes bypassed the E5
governed layer, the E6 lineage path was optional because simpler ways to create a model remained,
and the deployment-level challenger predating E2 still routed traffic (all three, E12); external
artifact registration in E6 had no trust anchor (E11).

### 8b.8 Tranche E7 — production scale, tenancy, and disaster recovery

**Status: PARTLY DELIVERED** (PRs #167, #168, #169).

- **Holds:** leader-elected scheduler replicas (one leader per epoch through event-log claims);
  bounded bulk ingestion; portable `backup` / `restore` with replay verification; IP allowlist;
  projection-lag backpressure; `/capacity`; cursor pagination; the published consistency model
  (`docs/DR.md`). These were spot-checked, not exhaustively re-verified.
- **Did not hold, corrected by E11 (§8b.9a):** the tenant administration control plane was a
  provisioning record that nothing outside `tenancy/` read. It now governs access: organization,
  workspace, and membership status are checked on every authenticated request and by every
  background loop, the decision and artifact quotas are metered, and the fields with no behaviour
  behind them (residency region, plan, spend, retention days, feature flags) are removed.
- **Never built, though in the original scope:** identity domains and service accounts per tenant,
  environment placement and residency, per-tenant network policy, tenant export, and measured
  capacity and availability profiles. They are not scheduled.

### 8b.9 Tranche E8 — ecosystem and regulated solution packs

**Status: NOT DELIVERED — lifecycle ledgers only.** PRs #170–#175 merged and this section was marked
delivered, but a code audit on 2026-12-30 found that four of the five verticals record lifecycle
events without the behaviour the events describe.

| Vertical | What exists | What does not |
| --- | --- | --- |
| Provider lifecycle | Versioned manifests, ordered lifecycle events, four-eyes approval, UI/SDK/CLI | Nothing in the connector or decision path reads provider state, so pause/retire/undeployed never blocks a fetch. The conformance contract is never enforced; the test is one fetch that passes on any valid JSON and marks all environments tested. Health counts only manual fetch successes — `errors` is structurally zero. |
| Solution packs | Manifest versions, install/upgrade/rollback/retire events, dependency check, UI/SDK/CLI | `Install` creates no artifact. The signature is any non-empty string. Reinstall after retire fails permanently. |
| Extension connector | A working HTTP POST connector carrying the tenant identity | A published contract, SDK, or conformance harness. |
| Communication channels | Channel lifecycle events and an endpoint that stores caller-authored "delivered" evidence | Any sender. No tests, SDK, CLI, or UI. |
| Regulatory boundaries | An `EvidenceSource` enum and one field | Any validation, enforcement, projection, or display of it. |

The command folds for packs, providers, and comms also ignore the envelope's org and workspace, so
one tenant's state is visible to another's commands.

**Original intent that §8b.9a does not pick up, and that is therefore unscheduled:** subject-access
and portability exports; AML investigation and regulatory-report preparation; governed notice
templates and localization; reference packs beyond the first; pack-level evaluation suites; a
provider SDK beyond the extension contract.

**Standing non-goals.** Pack policies and templates are governed starting points, not legal advice or
a claim of suitability for any institution or jurisdiction. Commercial provider access, production
credentials, and regulator submission agreements are the adopting organization's prerequisites;
sample and sandbox paths must be labelled as such. Nothing is called "filed" or "delivered" unless a
real integration recorded external acceptance.

### 8b.9a Corrective tranches E9–E12 — make it real or remove it

**Why this exists.** A 2026-12-30 audit read the code behind every surface merged since E7. The
event-sourced core, decision execution, authoring, experiments, case operations, and the modeling
pipeline are real. The control-plane additions of E7 and E8 are not: they record that something
happened without making it happen. A second pass over the product's concepts found the same root
cause behind most of them — each was built *beside* an existing working subsystem instead of *on*
it, so the product now has two of several things, one real and one ceremonial.

**Order.** E9, E10, E11, E12, strictly serialized. No new capability tranche starts before E10
merges.

**The rule for every item below:** a surface either changes system behaviour and is tested doing
so, or it is deleted along with its routes, UI, SDK methods, and documentation. "Records the
intent" is not a third option. Evidence the platform can produce itself (a delivery attempt, a
fetch result, a signature check) is never accepted from the caller.

**Decisions (delegated by the owner, 2026-12-30).** Build where an existing subsystem already does
most of the work; cut where it does not.

| Question | Decision | Reason |
| --- | --- | --- |
| Solution packs | Build, on the E4 governed import | The import, preflight, and changeset path already work; a pack is a signed bundle of what they accept. |
| Communication channels | Delete `comms/`; extend `decision-engine/notify` | One real delivery path beats two models of it. |
| Email and SMS | Not in this program; webhook channels only | An SMTP relay accepting a message is not delivery, so it would recreate weak "delivered" evidence. The adopting organization's delivery provider receives the exact artifact and returns a signed receipt. A first-party sender is a later, separately announced addition. |
| Unenforced tenancy fields | Remove residency region, plan, spend, feature flags, retention days; build meters for decision and artifact quotas | A label that implies behaviour is the defect this program exists to remove. Decisions and artifacts already have countable events. |
| E12 convergence | In the program, last | It tightens working behaviour, so it follows the corrections and carries an explicit migration rule. |

#### E9 — truth and isolation

*Outcome:* no tenant can observe or act on another tenant's packs, providers, or channels, and no
document, UI label, or seeded record claims behaviour that does not exist.

- **Tenant isolation.** Every command fold in `packs/`, `providers/`, and `comms/` filters on the
  envelope's org and workspace, like the older handlers. Add one cross-tenant regression per
  command per context, and a repository-wide test that fails when a fold over a tenant-scoped
  stream reads an envelope without checking its tenant. Check every other handler added since E6
  for the same omission.
- **Pack claim keys.** Install, upgrade, and rollback claims must allow a legitimate repeat (retire
  then reinstall, roll back then upgrade again) while still fencing concurrent replicas.
- **Seeded demo AI.** The seeder's scripted provider reports its real name, seeded model names
  carry the same `simulated-` prefix live demo runs already use, and the demo banner states that
  AI responses are simulated. Regenerate the seed; the round-trip test asserts no unprefixed model
  name and no real vendor name as provider.
- **Source offer.** AGPL §13 requires a hosted instance to offer its source. Add a `/source`
  endpoint and a persistent UI link reporting the repository and the exact build revision
  (`/version` already knows it); today only the demo banner links the repository.
- **Invented numbers.** Remove the hard-coded modeling compute rate. Cost is shown only when an
  operator has configured a rate, following the existing AI-pricing rule (omit rather than show a
  misleading figure).
- **Canned UI submissions.** The Providers page stops sending a fixed approval reason, an empty
  configuration, and a preset test result; the Packs page stops submitting placeholder artifact
  content. Each asks the operator for it instead, and the conformance-test endpoint takes no
  result from any caller.
- **Documentation and its tooling.** The documents were rewritten on 2026-12-30 to state what the
  code does. Remaining: the docs-site build rewrites links to unpublished files into dead pages and
  skips a missing page instead of failing; the erasure routes are absent from the OpenAPI document.
- **License gate for the web.** Every npm package, development tools included, must declare an
  allowlisted license (`cmd/npmlicenses`, part of `make licenses`), replacing a CI step that
  downloaded an unpinned checker and looked at production packages only.
- **Supply chain.** Every dependency is pinned and adopted only after 72 hours in public
  (`make cooldown`, `make image-pins`; `docs/CONVENTIONS.md`), with an override that a HIGH or
  CRITICAL advisory must justify. Terraform providers are locked by committed
  `.terraform.lock.hcl` files, and the Terraform and Node.js releases CI installs are exact pins;
  the cooldown reads all three.

*Exit evidence:* the cross-tenant suite passes on the file, SQLite, and Postgres logs; the
regenerated seed passes its labelling assertions in native and real-Wasm journeys; a reviewer
reading only the docs cannot find a capability the code does not have.

*Delivered 2026-12-30 (PR #193, `8ed0804`).* The cross-tenant suite
(`platform/eventlog/tenant_isolation_test.go`) passes on the memory, file, SQLite, NATS, and
Postgres logs, locally and in the `go` and `postgres` CI jobs. The regenerated seed passes its
labelling assertion in the seeder, in `TestSeedAssetReplays`, and in the real-Wasm journeys
(`web/e2e-demo`, the `demo` CI job). Found and fixed along the way: the provider conformance
endpoint accepted the caller's own result, and the CI Node.js release floated within a major
version.

#### E10 — the ecosystem made real

*Outcome:* a provider governs the connector it names, a delivery is something the platform did,
and installing a pack produces governed artifacts.

- **Providers become the governance layer of connectors, not a parallel registry.**
  - A provider version binds one connector definition per environment. The connector fetch path
    (manual fetch, Connect node, agent tool, conformance test) resolves the binding for the
    decision's environment. Undeployed, paused, or retired means the fetch fails loudly with a
    typed error. This also gives connectors the environment dimension they lack today: a sandbox
    decision currently calls the same endpoint with the same credentials as production.
  - The conformance contract is enforced by the existing resilience layer (timeout, retry bound,
    circuit threshold, idempotency header) and the declared schema validates every response.
  - The conformance test runs the provider's sandbox fixture per environment, checks the response
    against the schema, and records evidence for that environment only.
  - Every fetch attempt, including failures and Connect-node traffic, emits one recorded outcome;
    health, error rate, latency, and cost are projected from those.
  - Unbound connectors remain usable in sandbox only. Staging and production require a deployed
    provider binding.
- **One outbound delivery subsystem.** `decision-engine/notify` already performs egress-guarded
  webhook delivery and records each attempt. Delete `comms/` and extend the notifier instead:
  durable attempts with retry, dead-letter, and status; named channels with pause and retire that
  actually stop delivery; adverse-action notice delivery with the exact retained artifact and
  hash; and provider-receipt callbacks verified by signature. Channels are webhooks only: the
  email, SMS, and in-app kinds are removed (in-app is the existing notifications inbox). "Delivered"
  is recorded only from a verified provider receipt; a successful POST is recorded as "accepted".
  The delivery-evidence endpoint that accepts caller-authored outcomes is removed.
- **Packs install through governed authoring.** The E4 canonical import already resolves, compiles,
  and preflights a bundle into validated drafts. A pack is a signed bundle of those canonical
  sources.
  - Install runs the import and opens changesets; nothing reaches staging or production without
    the normal review.
  - The signature is Ed25519 over the canonical manifest bytes, verified against
    operator-configured trusted publisher keys; an untrusted or missing key refuses the install.
  - Artifact kinds without a real import path are rejected at define time until they have one.
  - Upgrade shows the semantic diff against local edits; retire leaves historical lineage intact.
  - The in-browser template gallery becomes first-party packs, so there is one way to start from
    a template. Ship one reference pack that installs into an empty workspace and runs.
- **Evidence boundaries.** A case evidence requirement's source is validated at type publication
  and enforced at disposition: it is satisfied only by evidence whose provenance the platform
  derived (decision trace, recorded human action, verified external receipt). The source is shown
  on the case. If that enforcement is not built, the field is removed.
- **Extension contract.** Publish the request/response schema, the error taxonomy, and a
  conformance fixture set the extension author can run; the connector validates responses against
  the provider's declared schema like any other.

*Exit evidence:* a paused provider fails a production decision's Connect node and the failure is
visible in health; a failing endpoint increments the error count; a notice delivery survives a
worker crash and dead-letters after its retry bound; the reference pack installs into an empty
workspace through changesets and its flow decides; a pack signed by an untrusted key is refused.

*Delivered 2026-12-31 (PR #194, `b2aa8bf`).*
`TestAProviderGovernsAProductionDecisionsConnectNode` (`cmd/intraktible/integration_test.go`):
a paused provider fails the production Connect node and health counts the failure.
`decision-engine/notify/delivery_test.go`: a delivery whose worker is lost is retried after its
lease and dead-letters at the channel's attempt bound. `packs/command/command_test.go`:
`TestTheReferencePackInstallsThroughChangesetsAndItsFlowDecides` and
`TestAPackSignedByAnUntrustedKeyIsRefused`. Decided in the build: packs carry flows only and
depend only on other packs (a provider version is a workspace-local counter, so a pack cannot pin
one); the evidence-source field is removed, not enforced, because the case handler cannot derive
provenance — which exposed that evidence links are unchecked (BUGS F-21, scheduled into E11).

#### E11 — tenancy that governs access, and attestations with a trust anchor

*Outcome:* the tenancy control plane is the authority for who can act where, and a "verified"
artifact is verified against something the caller does not control.

- **Status is enforced.** The authenticated chain rejects every request for a suspended or deleted
  organization or workspace; background workers skip their work and say so.
- **Membership is the access record.** API keys and SSO/SCIM sessions resolve to a membership;
  revoking or suspending a membership ends the access it granted, and granting one is how access
  is given. Organizations created at runtime can bind an SSO provider without redeploying
  environment configuration. API-key scope gains the staging environment.
- **Quotas have meters or do not exist.** Decision and artifact quotas are enforced at admission
  against counters projected from the decision and artifact events, per calendar month in UTC so
  replay is deterministic. Residency region, plan, spend, feature flags, and retention days are
  removed from the configuration surface, SDKs, CLI, and UI; events already recorded with those
  fields still decode and replay.
- **Model artifact trust.** External registration verifies the signature against
  operator-configured trusted publisher keys, and the stage transition to validated fetches the
  referenced bytes and checks the hash. Caller-supplied scanner results are stored and displayed
  as unverified attestations, and cannot alone satisfy a production gate.
- **Case evidence names a real record.** Linking a decision, entity, agent run, connector, case,
  or alert to a case resolves it in the caller's tenant first; a link to a record that does not
  exist is refused, so a required evidence requirement cannot be satisfied by an invented id.

*Exit evidence:* a suspended workspace's valid key receives a typed refusal on every route class
and its queued work does not run; a revoked member's session and key stop working; a quota
refusal is observable and replay-stable; an artifact signed by an unknown key is refused; a case
with required decision evidence cannot be closed on a link to a decision that does not exist.

*Delivered 2026-12-31 (PR #195, `ae43669`).*
All in `server/`, over the assembled server:
`TestASuspendedWorkspaceRefusesItsValidKeyOnEveryRouteClass` and
`TestASuspendedWorkspacesQueuedWorkDoesNotRunAndSaysSo`;
`TestARevokedMembersKeyAndSessionStopWorking` and
`TestDeactivatingAPersonInTheIdentityProviderStopsTheirSessionAndTheirKey`;
`TestAnExhaustedQuotaRefusesObservablyAndReplaysTheSame`;
`TestAnArtifactSignedByAnUnknownKeyIsRefused`;
`TestACaseRequiringADecisionIsNotClosedOnALinkToOneThatDoesNotExist`. In the browser:
`web/e2e/tenancy.spec.ts` (a membership suspended in the page stops its key; a signed-in member of
a suspended organization is told why) and `web/e2e-demo/tenancy.spec.ts`.

How it is built, and what was decided in the build:

- **One authority, two gates.** `tenancy/access.Directory` answers every question about a tenant.
  `httpx.TenantGate` sits between authentication and the role check and refuses with a typed 403
  (`organization_suspended`, `workspace_deleted`, `membership_revoked`, …). `platform/tenantgate`
  gives every scheduler sweep, worker, and delivery loop the same answer; the server refuses to
  boot a loop that is not gated. A long-lived stream is checked when it connects.
- **Effective role is the lower of the credential's and the membership's.** A key is minted only
  for an active member, for no more than the membership grants. The deployment's own key (the
  operator) needs no membership. On first boot the existing dev key, sign-on providers, SCIM
  tenant, and stored keys are adopted into organizations, workspaces, and memberships.
- **Sign-on bindings** route a provider's verified email domain to a workspace with a default
  role, so an organization created at runtime needs no redeploy. **SCIM** deactivation,
  reactivation, and deletion suspend, resume, and revoke that person's memberships across the
  organization; a membership the directory revoked is re-granted by an administrator, not by the
  next sign-on.
- **Quotas** (`tenancy/usage`): decisions per UTC month and model artifacts, per workspace and per
  organization, refused at admission with 429 `quota_exhausted`; the first refusal at each limit
  in a period is one recorded event. An API-key scope `staging` exists.
- **Artifact trust.** `INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS` lists the publishers whose
  signatures are accepted; with none listed, no external artifact registers. The plan said the
  bytes are fetched at the transition to validated; they are fetched and hashed at **every**
  promotion (validated and production), because an artifact validated before this change would
  otherwise reach production on a hash nobody checked. `storage_ref` is `https` only. Scanner
  results are shown as an unverified declaration.
- **Case evidence** resolves its subject in the caller's tenant streams of the log, which is the
  only thing a `--modules=case-manager` process is guaranteed to share. `subject_type` must equal
  the evidence kind; an `alert` is a monitor that alerted.
- **Known window.** Access state is a projection: a suspension or revocation takes effect when it
  is applied, typically within milliseconds of the command's acknowledgement, not atomically with
  it. A quota can be overshot by the requests admitted inside the same window.

#### E12 — one of each

*Outcome:* each product concept has one model, one governance path, and one place in the UI.

- **Agents.** Flow AI nodes call the original agent registry by pinned version, while release
  review, evaluation campaigns, safety circuits, and budgets exist only on the separate
  template/release/deployment system that case assists use. AI nodes outside sandbox resolve a
  governed release through its environment deployment; the direct registry remains for sandbox
  drafting; the two evaluation systems merge.
- **Model intake.** Four doors create a servable model — hand-authored, synchronous train from a
  posted dataset, governed training job, external artifact — and only the last two carry lineage.
  Models without lineage are sandbox-only; production approval requires the lineage path.
- **Traffic splitting.** New deployment-level percentage challengers are refused in favour of
  governed experiments; existing ones keep replaying.
- **Migration rule for all three.** Nothing already deployed stops serving, and every recorded
  decision replays unchanged. The stricter rule applies at the next publish, deployment, or
  approval. Each affected flow and model is listed for its owner with the specific step needed
  (bind a governed release; re-register with lineage; convert the challenger to an experiment).
- **Surface.** Group the navigation by job rather than listing twenty-one peers; give Models,
  Modeling, and Model risk one entry point; remove the `hello` scaffolding module from the default
  module set; split the 7,000-line flow page and the 8,700-line API client along the same seams.
- **Product statement.** `README.md` and §1 described "MVPs of four components". They state what
  the product is now: a governed decision platform with a credit-lending compliance vertical, and
  §1 says which root-level contexts are core and which are vertical content that belongs in packs.

*Exit evidence:* an AI node in a production flow cannot run an unreviewed agent; a hand-authored
model cannot be approved for production; one journey per persona reaches its work in at most two
navigation steps.

*Delivered 2026-12-31 (PR #197, `6c40498`).*

How it is built, and what was decided in the build:

- **Agents.** An AI node names exactly one of `template` (governed) or `agent` (registry draft).
  A template node is answered by the release with an active deployment in the decision's
  environment, admitted against that deployment's incidents, circuit, and period budget, and
  recorded as a node run on it. Deploying, requesting, approving, promoting, scheduling,
  shadowing, or adding an experiment arm outside the sandbox is refused for a version whose AI
  nodes do not all resolve that way. A release that requires a human gate, citations, a remote
  agent, or a human-approved tool cannot back a node: a decision has nobody to ask.
  `POST /v1/agents/{name}/release` carries a draft version and its cases into governance; draft
  checks and campaigns share one grader.
- **Model intake.** Approval is refused for a model version with no lineage. Lineage is a governed
  training job or a registered, signed artifact; a model defined by hand or fitted from a posted
  dataset serves the sandbox only.
- **Traffic splitting.** A deployment carries no challenger. A request that sends one is refused,
  and a pending request that has one cannot be approved.
- **Migration.** `GET /v1/legacy-dependencies` and the Retired paths page list, per owner, every
  deployment split, live AI node on a registry draft, and model without lineage, with what keeps
  working, what the next deployment or approval will be refused, and the step that replaces it.
  Nothing listed stops serving, and recorded decisions replay unchanged.
- **Surface.** The header groups a persona's destinations by job (build, operate, models, measure,
  govern, admin); Models is one entry with the registry, modeling, and model risk as sections.
  `hello` runs only when named. The flow page is the canvas, the draft, and the test run, with
  each tab's panel a component beside it; the API client is one module per job behind the one
  `#lib/api` entry point.
- **Evidence.** `server/agent_node_test.go`, `server/agent_release_test.go`,
  `server/model_intake_test.go`, `decision-engine/deploy_test.go`,
  `decision-engine/legacy_e2e_test.go`, `server/modules_test.go`, `web/e2e/agent-node.spec.ts`,
  `web/e2e/navigation.spec.ts`.

### 8b.9b Tranche E13 — credit modeling depth

**Why this, and why now.** The corrective program is complete, and the three thinnest places a
credit-risk team meets first are all in model building ([docs/GAPS.md](docs/GAPS.md), thin areas
3, 6, and 7): training fits logistic regression only, although gradient-boosted trees are already
served; a probability is never calibrated or expressed on a points scale; and input drift is a
mean and variance shift rather than the population stability index the field reports. All three
are pure, deterministic computation over data the platform already governs, so they need no new
dependency. The owner left the choice of next work to the builder (2026-12-31).

*Outcome:* a risk team can train a challenger tree model through the same governed job as the
logistic champion, read a calibrated probability and a score in points from either, and see which
input has drifted by the measure its validators ask for.

- **Gradient-boosted training.** A second training runtime fits boosted regression trees on the
  logistic loss: histogram splits over quantile bins, Newton leaf values, shrinkage, depth and
  leaf-size limits, and early stopping on the validation partition. It is deterministic — no
  sampling, ties broken by feature order — so the same snapshot and parameters give the same
  artifact hash. The job, artifact, signature, lineage, evaluation, and approval path are the ones
  the logistic runtime uses; the served spec is the existing `gbm` kind.
- **Calibration and score scaling.** A model spec may carry a calibration (a fitted monotone map
  from raw score to probability) and a scaling (base points, base odds, points to double the
  odds). The training job fits the calibration on the validation partition when asked, and the
  evaluation reports calibration error before and after. A prediction then carries the calibrated
  probability and, where scaling is set, points. Both are part of the hashed, signed spec.
- **Population stability for inputs.** The drift projection keeps a bounded, data-independent
  sketch of each input's distribution, so capturing a baseline snapshots it and drift is the
  population stability index over the baseline's deciles — for the whole history or a recent
  window — beside the prediction index that already exists. The mean and standard deviation stay
  as description, not as a second measure of drift.

*Exit evidence:* a boosted model trained twice from one snapshot has one artifact hash and
separates a non-linear dataset the logistic runtime cannot; a calibrated model's reliability error
on held-out rows is lower than the uncalibrated one's, and doubling the odds moves its points by
exactly the configured amount; an input whose live distribution shifts shows a population
stability index above 0.25 while an unshifted one stays below 0.1.

*Built, and met by test:* `modeling/service/worker_gbm_test.go` (one hash twice; the boosted fit
scores an AUC of 0.97 or more on the test partition where the logistic fit stays at 0.7 or less;
a calibrated fit halves its held-out calibration error), `decision-engine/models/explain_test.go`
(doubling the odds adds exactly the configured points; contributions and baseline sum to the
log-odds of the probability), and `decision-engine/models/inputs_test.go` (the shifted input
reads 1.30, the unshifted one 0.012). Delivered by PR #198 (`22dcd74`, 2026-12-31).

What the build added to the design:

- **A fit is evaluated only on rows it did not read.** A boosted fit and a calibration both read
  the validation partition, so their evaluation scores the test partition alone and the job fails
  if there is none. Which partitions were read belongs to the request, not the runtime.
- **Every prediction that can be attributed records why.** A logistic model is explained against
  a reference (the training means), a boosted one along its decision path; contributions and
  baseline sum to the log-odds of the probability the decision was made on. The decision page
  shows them. The logistic runtime's contract had named this explanation before anything computed
  it.
- **An index is read against sampling noise.** With a handful of observations a group is empty by
  chance and the index is large: the demo's nine predictions in a week read 2.7. Each index now
  comes with the level sampling alone reaches one time in twenty for the counts behind it
  (`platform/stats.StabilityNoise`, checked against simulation), inputs are cut into fewer groups
  when there are few observations, and nothing under that level is called drift or fires an
  alert. This applies to a model's prediction index and its alerts and to a flow's
  `distribution_drift_psi` and `distribution_drift_kl` rules, which had the same flaw.
- **Input distributions are stored apart from the stats document** the scheduler reads for every
  model, on a fixed logarithmic grid so that days add up and a replay lands every value where it
  landed before. The grid's resolution, about 4% of a value's size, is the stated limit.
- **Artifacts published before this change still verify.** Verification serializes the stored
  content again, so every field added to it is omitted when empty, and a test holds an artifact
  serialized by the previous release.

Not done here: the sandbox quick fit (`POST /v1/models/train`) stays logistic-only; no alert is
sent on an input's index. A projection store kept the documents the previous build wrote, so a
baseline captured before this change carried no input distributions; E14 (§8b.9c) rebuilds every
read model at the first start of a release, which ends that.

### 8b.9c Tranche E14 — read models that stay true

**Delivered by PR #199** (merged 2027-01-01 as `2c70fe4`).

**Why this, and why now.** E13 left one follow-up that turned out not to be about modeling: a
projection store that resumes from its checkpoint never rebuilds for a changed projector. Reading
the runtime showed the fault is wider, and every shipped production path has it, because every
one of them runs `--store=postgres`. Three defects, each shown by a test before any fix
(2026-12-31):

- **An upgrade leaves read models stale.** A durable store resumes from one checkpoint for all
  projectors. A projector added by a release starts at that checkpoint and never sees the history
  before it; a projector whose logic changed keeps the documents the old logic wrote. Shown: three
  events, then a restart with a second projector, leaves the new projection empty. The README
  said projections always rebuild from the log on boot; that was true of the memory store only.
- **Processes split by module lose each other's events.** The split profile shares one
  projection store and one checkpoint among processes that run different projectors. Whichever
  process applies an event first advances the checkpoint, and the others skip the event, so a
  module's projection misses every event another process reached first. Shown: forty events, two
  processes with one projector each, and one projection stays empty.
- **The SQLite store is single-writer only inside one process.** Its transaction takes the write
  lock at the first write, not at the start, and what excludes a second writer is a mutex in the
  process. Two processes on one file both read the checkpoint and one then fails with
  `SQLITE_BUSY`, which stops its consumer. Shown by the same test.

The owner left the choice of next work to the builder (2026-12-31). This comes before any new
capability because it is the store every production deployment reads from.

*Outcome:* after any upgrade, rollback, or change of `--modules`, every read model a process
serves was built from the whole log by the code that process runs, with nothing for a developer
or an operator to remember.

- **Progress is kept for each projector.** One locked document in the store records, for every
  projector, the last event it applied and the build that applied it. A process applies an event
  to those of its projectors that are behind and leaves the rest alone, so processes with
  different projectors share a store without skipping or repeating anything, and the cost of an
  event stays one locked read and one write.
- **A build owns what it built.** The build is the digest of the running program's own file, so
  no version number has to be bumped and nothing can be forgotten. At boot a projector recorded
  under another build, or not recorded at all, has its collections cleared and is replayed from
  the first event, in the same transaction that catches the others up. A release therefore
  rebuilds every read model once, on the first process that boots.
- **A process that has been replaced says so and stops projecting.** When a running process
  finds one of its projectors now owned by another build, it stops applying events and reports
  not ready with the reason, and stays alive: restarting it would rebuild the store backwards and
  the two builds would take turns. In a rolling upgrade the new process rebuilds, the old ones go
  unready, and the rollout removes them.
- **A release from before this change cannot write to the store.** It reads the old checkpoint;
  that document is replaced with one it cannot decode, so such a process fails loudly at its next
  event or its next boot instead of applying events a second time with old logic.
- **A projector touches only its own collections,** enforced at run time. Rebuilding one
  projector alone is exact only if it reads nothing another projector wrote; the whole seeded
  history (10,488 events) was checked and no projector does. Two projectors claiming one
  collection, or one name, is refused at start.
- **SQLite takes the write lock when a transaction begins,** so the lock that serializes
  projection writers holds across processes.

Running the result on a real Postgres and as real processes showed three more defects in the same
path, none of them new, each shown failing before its fix:

- **The Postgres store could not hold what the other stores hold.** A Postgres key cannot contain
  a NUL byte, and the consent read model joins subject and purpose with one: on a server with its
  read models in Postgres, the first consent recorded stopped every read model for good. A JSONB
  document cannot hold a string with a NUL in it, an unpaired surrogate escape, or a number
  outside its numeric range; a decision's read model keeps the data the request sent, so one
  decide request carrying `"\u0000"` did the same, and the event stays in the log. The store now
  writes those few keys and documents in another form and returns them as written; the same
  encoding had already been needed for the Postgres event log's claims. One contract test holds
  memory, SQLite, and Postgres to the same keys and documents.
- **A process said nothing while it rebuilt.** `serve` reserved its port, assembled the backend,
  and only then answered. With a rebuild at the first start of every release, a liveness probe
  would kill the process partway and it would start again. It now answers from the start:
  `/healthz` 200 and `/readyz` 503, both `starting`, and 503 with `Retry-After` for anything else.
- **A SQLite writer waited five seconds for another process, then failed.** A process rebuilding
  its read models holds the write lock for as long as that takes, so starting one beside running
  processes stopped their projections. A writer now waits its turn between processes as it does
  inside one, until its caller gives up.

*Exit evidence:* a durable store restarted with an added projector holds that projector's full
history; restarted under another build, every projection is rebuilt and nothing is counted
twice; two processes with different projectors on one store each hold every event; a process
whose store another build takes over stops projecting and reports the reason on `/readyz` while
`/healthz` stays healthy; a store written by this release makes the previous release's runtime
fail instead of write; and two real `intraktible serve` processes with different `--modules` on
one SQLite log and store each serve what the other recorded. All of it is met, on SQLite and on
Postgres (`platform/projection/ownership_test.go`, `server/replaced_test.go`,
`cmd/intraktible/split_test.go`); the last of these fails on the code before this tranche at its
first decision, because the other process had taken the flow's events. For the three defects
found on the way: a whole server on Postgres records a consent and a decision whose data holds a
NUL through its API and goes on serving them (`server/postgres_test.go`); the compiled program,
started on a log of 40,000 events, is seen alive and not ready throughout its rebuild and never
silent; and a SQLite write waits out a seven-second transaction in another handle
(`platform/store/sqlite_test.go`).

*Limits to state, not to fix here:* the rebuild reads the whole log into memory and runs in one
transaction, so the first boot of a release takes time and memory in proportion to the history,
as a new store always has. The seeded history of 10,488 events rebuilds in 0.6 s into SQLite and
2.8 s into a Postgres on the same laptop; nothing larger has been measured. Processes that share
a store must run one build; two different builds of the same source take the store from each
other, and a replaced process that something restarts takes it back
([DEPLOY](docs/DEPLOY.md#upgrades-rollbacks-and-read-models) says what to do then). A document
the Postgres store had to envelope is opaque to a query written against the JSONB column.

### 8b.9d Tranche E15 — upgrades that do not stop the read side

**Delivered by PR #200** (2027-01-01); exit evidence below is met, with one item proven one level lower
than it was planned (see *What the evidence is*).

**Why this, and why now.** E14 made an upgrade correct and left it expensive. The first process
of a new build reads the whole event log into memory and replays it in one transaction that
holds the lock every projection writer takes. Measured on 2027-01-01: the heap a rebuild needs
grows in step with the log (40 MB at 50,000 small events, 164 MB at 200,000), and the seeded
history replays at 57 µs an event into SQLite and 267 µs into Postgres. A deployment whose
recovery once read 345,970 events would hold all of them in memory and stop applying events to
its read models for a minute and a half at every release; at ten million events that is most of
an hour and several gigabytes. While it lasts the replicas still serving cannot apply an event,
so a decision just made is not yet in the read model it is read from, and when it ends they are
replaced all at once. The owner left the choice of next work to the builder again (2027-01-01);
this is E14's own stated limit, and it is the one an operator meets at every release.

*Outcome:* a release starts beside the one it replaces without stopping it. Its rebuild uses
memory and transactions of a fixed size whatever the length of the history, survives being
interrupted, and the replicas of the old build go on applying events and serving until the
rollout removes them.

- **Each build keeps its own read models.** A projector's documents live in collections named
  for the build that wrote them, and each build has its own progress document and its own lock.
  Two builds on one store no longer take it from each other: each applies every event to its
  own copy. What a process serves is still what its own code folded from the whole log.
- **A rebuild is paged and resumable.** The log is read a page at a time and applied in bounded
  transactions that each record progress, so memory and lock time do not grow with the history,
  and a process killed partway resumes where it stopped. The process is not ready until it has
  caught up.
- **Read models nobody runs are retired.** A process marks its build alive at a fixed interval.
  A build whose mark has not moved between two looks, and is older than a retention window the
  operator sets (an hour by default), has its read models deleted, one collection at a time.
  Within the window a rollback finds its read models where it left them and replays only what
  it missed; after it, a rollback rebuilds, beside the running release.
- **The layout of earlier releases is one more set to retire.** Their read models sit in the
  unnamed collections and are left alone, so replicas of the earlier release keep working
  through the rollout; once their progress has not moved for the retention window the
  collections are cleared and their checkpoint is replaced with one they cannot read.
- **The log is read in pages everywhere it was read whole.** Every log backend answers a bounded
  read, and the runtime's catch-up after a gap and the two service cursors use it.
- **"Replaced" goes away.** A process whose read models are deleted under it has been left
  running past its retention window with no sign of life; that is a failure, it reports one, and
  a restart rebuilds.

*Exit evidence:* a rebuild never asks the log for more than a page, whatever the length of the
log; a rebuild stopped partway resumes and applies each event once; while one build rebuilds,
a running process of another build applies new events and serves them, and afterwards both
hold every event; a build not seen for the retention window is retired and its documents are
gone, while a build still alive is not, whatever the clocks say; a rollback inside the window
replays only the tail; a store in the earlier layout is served through the upgrade and then
cleared; two differently built copies of the compiled program run on one SQLite log and store,
and the first stays ready and current while the second rebuilds; and a rebuild of a million
events is timed on SQLite and on Postgres with its peak memory.

*What the evidence is.* The runtime tests run on SQLite and, gated, on Postgres
(`platform/projection/ownership_test.go`); every log backend is held to the same pages
(`platform/eventlog/page_test.go`). `TestAReleaseStartsBesideTheOneItReplaces`
(`cmd/intraktible/split_test.go`) compiles the program twice and starts the second build on a
log of 150,000 events while the first serves: the first stayed ready and served thirteen events
recorded during the rebuild, and afterwards both served everything. The same test on the code
before this tranche fails with the first build out of the pool (`/readyz` 503). Retirement is
proven in the runtime, with a clock the test moves, not with two compiled programs: a process
looks for abandoned builds once a minute, so that test would sit for minutes to show what the
runtime test shows exactly.

*Measured* (2027-01-01, one laptop, log in SQLite): a rebuild of 1,000,000 small events took
9.8 s into SQLite and 57.7 s into a local Postgres, with a peak heap of 7 MB in both; before,
the heap was 164 MB at 200,000 events and grew with the log. The seeded history (10,487 events
through every projector) rebuilds in 0.65 s into SQLite and 2.7 s into Postgres. Applying a
live event costs what it did (59 µs for one projector, 66 µs for the full set, against 58 and
71 before).

*Found on the way and fixed* (BUGS F-29 to F-31): a SQLite writer was starved by another
process writing back to back, because SQLite's own wait polls ten times a second at most; the
cache of computed feature values was shared by every build, so a release that changed a feature
went on serving what the old code computed; and the `log` and `backup` commands, the case
manager's opened-case fold, and the assist recovery scan each read the whole log into memory.

*Limits to state, not to fix here.* While two builds run, the store applies every event twice
and holds two copies of the read models until the retention window passes. On SQLite a
rebuilding process and the serving ones take turns at one write lock, so the serving ones
apply events more slowly for as long as it lasts. A build is retired no sooner than a minute
or two after its window, because that is how often a process looks. The thirty-second interval
at which a build marks itself alive is fixed, since every build on a store must agree on it. A
record of a build from a release this one cannot decode is left alone. A query written against
the store directly must name a build's collections (`<collection>@<build>`); the bare names
hold nothing once the earlier layout is cleared.

### 8b.10 Parallel organisational release track

No code PR can manufacture customer trust or regulatory evidence. A production offering also requires
SOC 2 Type II and ISO 27001 programs, independent penetration tests, threat-model and
incident-response exercises, on-call and support processes, privacy and legal review,
model-validation staffing, data-provider agreements, recovery exercises, and reference deployments.
Marketing and enterprise-readiness claims must distinguish implemented controls from audited
certifications and operating history.

---

## 8c. Deployment-neutral application observation

`GET /monitoring/observation` publishes one authenticated `e6qu.monitoring/v2` resource: projection
position, event-log head, scheduler and worker health, drain state, and Go process metrics. The
deployment supplies a bearer credential; startup validates it and keeps only a digest, and an
unconfigured endpoint refuses every request. The application does not infer infrastructure cost;
deployment-owned observers remain the source for priced resources.

## 9. Scope boundaries

- **Not a goal:** multi-tenant billing; exact API or UX parity with any commercial product;
  Camunda-class process orchestration (parallel gateways, sagas, timer-driven resume — see
  [docs/GAPS.md](docs/GAPS.md)); an in-process ONNX or other external model runtime (models are
  served in pure Go, and an external model is called over HTTP).
- **Not code:** certifications, penetration tests, data-provider relationships, model-validation
  staffing (§8b.10).
- **Possible, unscheduled:** neural-network training and hyperparameter search; fitting the
  Scorecard node's bands from data; alerts on an input's stability index; a MySQL connector;
  message- or signal-driven resume; email and SMS delivery.

## 10. Open questions

1. Whether the lending compliance vertical (`fairlending/`, `reconsideration/`, `registers/`,
   `retention/`) should become installable pack content once packs are real (E10), or remain built
   in.
2. Whether the module split (`--modules`) is still worth supporting alongside the role split, given
   that production uses the role split. Until E14 it did not work on a shared store; it now does,
   and a test runs it as two processes (§8b.9c). What it costs to keep is that test.
