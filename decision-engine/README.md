<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# Decision Engine

A component of **intraktible** (see [../PLAN.md](../PLAN.md) §4). New here? Start at [../AGENTS.md](../AGENTS.md).

Layout (functional core / imperative shell):
```
domain/      # pure types + logic (no I/O): graph validation, etag, deterministic execution
events/      # event payloads: flow data model + the decision run stream
command/     # validate (pure) -> emit events; decide loads a version, runs the core, emits the run
flows/       # events -> JSONB read model (flow registry: metadata + published versions)
history/     # events -> JSONB read model (decision history: request, node trace, response)
service/     # HTTP handlers + wiring (imperative shell)

authoring/   # drafts, changesets, reusable components, canonical import/export, semantic diff
experiments/ outcomes/ population/   # governed experiments, decision-linked outcomes, durable jobs
policy/ preapproval/ grants/         # operational policies, pre-approval grants, per-flow access
assertions/ backtest/ shadow/        # pre-deploy tests, record-nothing replay, shadow comparison
models/      # model registry, training, serving, drift and performance
monitor/ notify/ analytics/ schedule/   # monitors, webhook delivery, metrics and SLOs, timed deploys
export/ layout/                      # Mermaid, BPMN, DOT, JSON export and canvas layout
```

This guide covers the flow model, the node types, and the execution runtime. The surrounding
packages are summarized in [../PLAN.md](../PLAN.md) §4.1 and §8b.

Flow model and versioning:
- Flow = versioned DAG of typed nodes/edges; each `FlowVersionPublished` is immutable, numbered
  monotonically (1, 2, …) and stamped with a content `etag` over `(graph, input_schema)`.
- `ValidateGraph` fails loudly: unique node IDs of known types, exactly one Input + ≥1 Output,
  edges reference existing distinct nodes, acyclic (Kahn).
- A version may carry an `input_schema`; `decide` validates the caller's input against it before
  recording — a contract violation is a 400, not a recorded decision. The validator (shared
  `platform/schema`) covers a broad JSON-Schema subset: `type`, `required`, `properties`,
  `additionalProperties`, `enum`, `const`, the combinators `allOf`/`anyOf`/`oneOf`/`not`, numeric
  bounds (`minimum`/`maximum`/exclusive/`multipleOf`), string `minLength`/`maxLength`/`pattern`/
  `format`, array `items`/`minItems`/`maxItems`/`uniqueItems`, nested object schemas, and local
  `$ref`. Unknown keywords stay lenient.
- HTTP (under `/v1/`, X-Api-Key / session auth, org+workspace scoped):
  - `POST /v1/flows` — create `{slug, name}` → `{flow_id}`
  - `POST /v1/flows/{flow_id}/versions` — low-level immutable sandbox publication
    `{graph, input_schema}` → `{version, etag}`; it never deploys production. Team and repository
    authoring uses `/v1/authoring/drafts` + changesets instead.
  - `POST /v1/authoring/import` · `…/import-bundle` — idempotently import
    `intraktible.authoring/v1` into recoverable governed drafts. The retired
    `/v1/flows/import*` direct-publication routes return 410 with this migration.
  - `GET /v1/flows` · `GET /v1/flows/{flow_id}` — registry read model
  - `POST /v1/flows/{flow_id}/backtest` — replay `{version?, compare_version?, dataset}` → outcome diff
  - **Decision intelligence (re-run the pure evaluator):** `GET /v1/flows/{flow_id}/node-stats` —
    per-node traversal counts over recorded decisions (the builder heatmap); `POST
    /v1/decisions/{id}/counterfactual` — the minimal single-field input change that flips a
    non-favorable decision (binary-searches each numeric field); `POST /v1/flows/{flow_id}/coverage`
    — fuzz synthetic inputs through the graph → node/branch coverage, failed-run
    count, disposition spread, and dead branches. Effectful graphs require
    explicit record-free dependency mocks; Coverage never calls a provider. A
    copilot turns a natural-language requirement into a validated graph
    via `POST /v1/copilot/generate` (with `…/explain` and `…/suggest`).
  - `POST /v1/flows/{slug}/{env}/decide` · `…/decide/batch` — decide one input / an array of rows;
    the API key's `Scope` (`sandbox`/`staging`/`production`/`*`) must permit `{env}` (else 403)
  - `GET /v1/flows/{slug}/openapi.json` — a generated, flow-specific OpenAPI 3.1 contract (the flow's
    published `input_schema` as the request data schema) for codegen / Swagger
  - `POST /v1/models` · `GET /v1/models[/{name}]` — the predictive-model registry (models hosted as
    **data** and evaluated deterministically: `logistic` regression, a `gbm` tree-ensemble, an
    `expression` score, or an `external` BYO model served over an egress-guarded HTTP endpoint).
    `POST /v1/models/train` **fits** a logistic model from a labelled dataset (deterministic gradient
    descent + k-fold cross-validation + feature importance) and defines it — a servable model from data,
    not hand-authored coefficients. A governed training job also fits gradient-boosted trees
    (`intraktible-gbm/v1`: histogram splits, Newton leaf values, early stopping on the validation
    partition, nothing sampled), and can calibrate either kind and put it on a points scale. Both doors produce a model with **no lineage**: it serves the
    sandbox only, and requesting or granting its approval is refused. A model reaches other
    environments from a governed training job (`POST /v1/modeling/training-jobs`) or from a signed
    artifact in the `intraktible-model-spec` format, whose bytes the platform fetches, checks against
    the registered hash, and reads the spec from (`POST /v1/modeling/artifacts/{artifact_id}/model`).
    A version approved before this rule keeps serving until it is redefined. A
    **Predict** node references one by name; when graph traversal reaches it, the
    interpreter yields the exact current record to the shell, which evaluates
    (or, for `external`, calls) it and records the result before resuming under
    `predict.<output>` ({score, probability}). A logistic or logit-link `gbm` spec may carry a
    `calibration` ({slope, offset} on the log-odds) and a `scaling` ({base_points, base_odds, pdo}),
    which adds `points`. Where the model can attribute its score, the prediction also records
    `contributions` and a `baseline` in log-odds, summing to the log-odds of the probability: a
    logistic model against its `reference`, a boosted model along its decision path (trained trees
    carry the `cover` that needs; a tree written by hand without it is not explained). The
    in-process kinds need no external runtime (the §9 ONNX-at-scale non-goal stands);
    `external` is the bring-your-own-serving escape hatch. **Drift:** `GET /v1/models/{name}/drift`
    reports the model's predicted-probability distribution (deciles) + the PSI vs a captured baseline
    (`POST …/baseline`) — `<0.1` stable, `0.1–0.25` moderate, `>0.25` significant — **and each
    input's PSI** over groups of about equal baseline share, with each group's share then and now.
    Inputs are counted on a fixed logarithmic grid (`decision-engine/models/inputs.go`), all-time,
    per day, and as a snapshot taken with the baseline. Every index comes with `psi_noise`, what
    sampling alone reaches one time in twenty for the counts behind it; an index under it, or from
    too few observations to judge, is not drift and fires no alert.
    **Performance:** generalized `POST /v1/outcomes` records an idempotent,
    decision-linked binary or continuous business fact with event/source/label-version
    lineage; `POST /v1/outcomes/{id}/corrections` supersedes its current value without
    erasing history. `GET …/performance?outcome_key=…[&node_id=…]` derives the exact
    probability/model version and experiment cohort from immutable decision evidence
    and reports current-version calibration, accuracy, Brier score, and realized AUC.
    The model-specific `POST …/outcomes` route remains a deprecated compatibility path.
    `?window=Nd` measures only the most recent N day-buckets (a windowed view a cumulative one would
    dilute); `POST …/monitor {threshold}` sets a PSI alert, and the report's `firing` flag trips when PSI exceeds it. A
    `models.Scheduler` (started on `INTRAKTIBLE_MONITOR_INTERVAL`, the same cadence as the flow
    monitor) sweeps every tenant's models and **pushes the ok→firing PSI edge to webhooks** — deduped
    via `drift_alerted`/`drift_resolved` events (the report's `alerting` flag), so a steadily-drifting
    model is sent once; `INTRAKTIBLE_MODEL_DRIFT_WINDOW` narrows the firing window.
  - `GET /v1/decisions` — history; filter by `flow`/`env`/`status`, business
    reference, correlation id, entity, exact top-level scalar metadata, `q`, an
    RFC3339 range (`start_time`/`end_time`), and
    `include_node_results=false` to omit the per-node trace
  - `GET /v1/decisions/summary` — durable-execution status and recovery-attempt
    roll-up with bounded attention items
- Run it: `intraktible serve --modules=decision-engine`.

Execution runtime, decide API, and decision history (the decision event stream, PLAN.md §3.3):
- `domain.Execute` is a **pure, deterministic** DAG traversal (input → … → output) over a published
  graph. Node engines: **Input, Assignment, Rule, Split, Scorecard, Decision Table, 2D Matrix, Code,
  Connect, AI, Predict, ManualReview, Reason, Output** (a ManualReview node escalates to the Case Manager — opens a case;
  a **Reason** node emits structured adverse-action `{code, description}`s into the reserved
  `reason_codes` field — always surfaced by Output — which the history projector lifts to a first-class
  `reason_codes` field on the decision record for ECOA/Reg B + insurance explainability).
  The **Decision Table** resolves rows under a DMN-style hit policy — `first` (default), `unique`
  (one match else conflict), `any` (matches must agree), `rule_order` / `collect` (every match, per
  target, with an optional `sum`/`min`/`max`/`count` aggregate).
  Conditions/expressions use **expr-lang**; the **Code** node runs **Starlark** (no
  clock/random/IO, recursion off, bounded by a step limit) with the context as a `data` dict and its
  top-level assignments merged back. Both surfaces are a stable, versioned contract — see
  [docs/EXPRESSIONS.md](../docs/EXPRESSIONS.md). A **Connect** node calls a
  Context Layer connector and an **AI** node runs an Agent Manager agent. The
  pure interpreter yields each reached effect with the current upstream-mutated
  record; the shell records requested/succeeded/failed evidence and resumes
  under `connect.<output>` / `ai.<output>` (see below). Untaken branches perform
  no authorization or provider call.
- Each `/decide` records a stream — `DecisionStarted` →
  `DecisionEffectRequested` / `DecisionEffectSucceeded` /
  `DecisionEffectFailed` and `NodeEvaluated` steps → `DecisionCompleted` /
  `DecisionFailed` / `DecisionSuspended` — so a run is replayable node-by-node.
  A flow-logic error is a recorded **failed** decision (HTTP 200,
  `status: "failed"`), not a swallowed error. Interrupted runs are claimed by
  one worker at a time; recorded successes are reused, providers receive the
  stable effect idempotency key where supported, and an indeterminate
  at-least-once effect is explicitly abandoned rather than silently duplicated.
- **Versioning / rollout:** `POST /v1/flows/{flow_id}/deployments` pins which
  version is live per environment. A deployment carries no challenger: a body
  that sends `challenger_version` or `challenger_pct` is a 400, and versions are
  compared in the experiment aggregate below. A split recorded before that keeps
  routing until its environment is next deployed (`GET /v1/legacy-dependencies`
  lists it). With no deployment, decide falls back to the latest version.
- **Governed experiments (`decision-engine/experiments`):** `/v1/experiments`
  owns hypothesis, owner, stable subject-key/eligibility expressions, exact version
  arms and basis-point allocation, salt, primary KPI, minimum sample/effect,
  guardrails, time windows, and lifecycle. Assignment is deterministic across
  retries/replicas/restarts and exposure is recorded only after a reached treatment
  completes. Production start uses an independent launch approval. Analysis reports
  binary/continuous estimates, confidence intervals, effect size, sample-ratio
  mismatch, guardrail regressions, and collecting/underpowered/invalid/inconclusive/
  winner states; promotion opens the normal governed deployment request.
- **Change governance (maker-checker / four-eyes):** a direct deploy is allowed only for non-production
  environments. A **production** deployment must be *proposed* by one user
  (`POST /v1/flows/{flow_id}/deployment-requests`) and *approved by a different user*
  (`POST …/deployment-requests/{req_id}/approve`, or `…/reject`) — the approval is what actually
  deploys. The proposer cannot approve their own request; **approve and reject both carry an explanation**
  (a reason recorded on the request), and every request + decision is kept on the flow — pending and
  decided alike stay visible (an auditable approval trail with who/why). Combined with RBAC, proposing
  needs the `editor` role and approving needs `approver`.
- **Flow assertions (`decision-engine/assertions`):** stored input→expected test cases per flow, run
  through the **pure execution core** (no I/O, no recorded decision — reuses the backtest runner). A case
  passes when every field in its `expect` map equals the flow's output. API: `PUT /v1/flows/{id}/assertions`
  (`editor`), `GET …/assertions`, `POST …/assertions/run[{version}]` → a pass/fail report. They double as
  a **pre-promote gate**: a promote is blocked (409) when assertions fail on the version being promoted
  (alongside the firing-monitor gate; `force` overrides). UI: an **Assertions** panel in the builder.
- **Discussion threads:** deployment requests (the approve/reject/promote subject), flows, policies, and
  decisions carry a comment thread via the platform's `platform/comments` capability
  (`GET/POST /v1/comments/{type}/{id}`, e.g. `deployment_request` / `flow` / `policy` / `decision`; a post
  may carry a `parent_id` for one level of threaded replies) — an explanation trail surfaced in the
  builder (approvals queue + a flow-level Discussion section), on the policy editor, and on the decision
  detail page.
- **Promotion (`POST /v1/flows/{flow_id}/promote {from,to}`):** three environments in order —
  **sandbox → staging → production** — and a promote action that ships the version currently live in
  `from` up to `to`, carrying the champion only. A non-production target deploys directly; promoting into
  **production** opens a maker-checker request (the same four-eyes gate), so the chain can't be
  short-circuited. A per-stage **promotion policy** (`GET/PUT
  /v1/flows/{flow_id}/promotion-policy`) controls whether each target requires passing assertions,
  no firing monitors, a review request, and whether `force:true` may override failed gates. Defaults
  preserve the normal chain (assertions + monitors, force allowed; production review mandatory).
  Surfaced in the builder's Deployment panel; requires the `approver` role.
- **Backtesting (`decision-engine/backtest`, pure):** `POST /v1/flows/{flow_id}/backtest` with
  `{version?, compare_version?, dataset}` replays a dataset of inputs through a published version —
  and optionally diffs it against another version — over `domain.Execute` only. It records **no**
  decision and performs **no** I/O, so it is a safe pre-deploy confidence check; the report gives an
  exact outcome summary (completed/failed/changed counts) plus the changed records. The builder UI
  exposes it as a panel. Datasets are capped (2000 inputs; 200 returned records).
- **Operational analytics:** a metrics projection folds the decision stream into per-flow counters
  (volume, completed/failed, average duration, and breakdowns by environment, version, and
  **variant** — so champion vs challenger outcome rates are directly comparable). `GET
  /v1/flows/{flow_id}/metrics`.
- HTTP: `POST /v1/flows/{slug}/{env}/decide` accepts an `Idempotency-Key`
  header plus `business_reference`, `correlation_id`, bounded `metadata`, and a
  positive `control.timeout_ms`, then returns `{decision_id, status, data}`;
  `GET /v1/decisions` · `GET /v1/decisions/{decision_id}` — history with the full node trace + variant.
  These reads honor the workspace's **PII masking** config (`platform/privacy`): fields named in
  `GET/PUT /v1/privacy` are redacted in the returned input/output/node-traces and in JSON exports, at the
  read boundary — the stored event log keeps the real values.
- **Batch decisioning:** `POST /v1/flows/{slug}/{env}/decide/batch` with `{dataset:[…], entity_type?,
  entity_id?}` runs each input through the **same recorded decide path** — every row is a real decision
  (in history, metrics, and the audit log), unlike backtest which records nothing. Returns a summary
  (completed/failed/rejected) + per-row results; a row that fails input validation/lookup is `rejected`
  (no decision), a row whose flow logic errors is a recorded `failed`. Dataset capped at 500. Surfaced as
  a builder panel. For **very large jobs**, `POST /v1/flows/{slug}/{env}/decide/stream` takes the dataset
  as **NDJSON** (one input per line) and streams NDJSON results back one per line — constant memory, no
  row cap (`entity_type`/`entity_key` are query params) — the same recorded decide path, just streamed
  (a dependency-light alternative to a gRPC/Arrow batch wire).
- **Durable population jobs (`decision-engine/population`):** `POST
  /v1/population-jobs` creates a decision or backtest job with an immutable manifest,
  per-item idempotency, exact version/experiment assignments, bounded concurrency,
  and retention. `GET /v1/population-jobs[/{id}]` reports item attempts, progress,
  worker ownership, and partial failure; pause/cancel/resume/retry actions are durable.
  Expiring claims allow another worker replica to recover a killed worker without
  duplicating a logical item. `GET …/{id}/results` downloads the retained NDJSON
  result manifest. The synchronous batch and streaming routes remain convenience
  transports rather than the durable job contract.
- **Policies (`decision-engine/policy`):** the operational disposition layer over a flow — a first-class,
  versioned, governed artifact (create/publish like flows; authoring needs `editor`) that maps a flow's
  output to a **disposition** (`approve` / `decline` / `refer`) via ordered expr-lang bands + a default.
  Sandbox resolves the latest published version. Staging and production resolve only a four-eyes-approved
  version: the maker requests review and a different actor from both requester and version author approves
  or rejects with a reason; publishing an unapproved version never displaces the prior serving version.
  The decide path snapshots that exact policy before execution and records it on `DecisionStarted`, so a
  suspended decision resumes under the same immutable policy even if governance changes while it waits.
  It records the disposition + policy version on completion (replay-stable; lifted first-class onto the
  history record and returned by `decide` / `decide/batch`). It is the shared brain for real-time
  (faster/STP), bulk, and pre-approval decisioning. A policy that can't evaluate
  refers (routes to a human) rather than failing a completed decision. The completed disposition rolls up
  into analytics (`by_disposition` → an automation rate). **Disposition backtest**: `POST
  /v1/policies/{id}/backtest` `{spec?, compare_version?, flow_version?, dataset}` replays a dataset through
  the bound flow + the (draft or published) bands and reports the disposition distribution — and, vs a
  compare version, the rows that flip — recording nothing (safe tuning). API: `POST /v1/policies`,
  `POST /v1/policies/{id}/versions`, `POST /v1/policies/{id}/approval-request`,
  `POST /v1/policies/{id}/approve|reject`, `GET /v1/policies[/{id}]`. UI: `/policies` authors and
  backtests bands and carries the complete notification → exact Governance panel → checker decision handoff.
- **Pre-approvals (`decision-engine/preapproval`):** durable, time-boxed pre-decisions for an entity —
  granted with the offer **terms** + provenance (policy/flow) + a validity window, and **honored
  instantly at decide** time: a `decide` request that names a pre-approved entity (`entity_type` +
  `entity_id`) is completed straight from the grant — the stored disposition + terms become the result
  and the flow is skipped, recorded with `preapproval_id` for provenance (the honor also increments the
  grant's honored count via its own stream event, so replay stays exact). A grant supersedes the entity's
  prior one; revoke or expiry invalidates it (expiry checked at read time, so the projection stays
  clock-free). API: `POST /v1/preapprovals` (grant, `editor`), `GET /v1/preapprovals[/{type}/{id}]`,
  `POST /v1/preapprovals/{type}/{id}/revoke`. UI: a `/preapprovals` page grants, lists (with live
  active/expired/revoked status + honored count), and revokes.
- **Promote a batch to pre-approvals** (`POST /v1/flows/{slug}/{env}/preapprove/batch`, `editor`): the
  bridge from bulk decisioning to durable pre-decisions. A population (`{dataset, entity_type,
  entity_key, disposition?, valid_days, note?}`) runs through the recorded decide path (applying the
  flow's bound policy), and every row the policy disposes to the target disposition (default `approve`)
  is granted a time-boxed pre-approval keyed by the row's `entity_key` field — its decision output
  becomes the stored offer terms. Returns a per-row tally (granted / skipped / failed / rejected). The
  builder's **Promote to pre-approvals** panel drives it over the batch dataset. This is the "policy
  informs bulk decisions" loop: decide a population once, pre-approve the winners, honor them instantly.
- **Monitors (`decision-engine/monitor`):** thresholds over a flow's live metrics — `failure_rate`,
  `refer_rate`, `automation_rate`, `approve_rate`, `decline_rate`, `avg_latency_ms`, `volume`, and
  **`distribution_drift`** (and its `_psi` and `_kl` forms) — each a rule
  `{metric, op (gt|lt), threshold}` that **fires** when breached. A `distribution_drift_psi`
  or `distribution_drift_kl` rule fires only when its value is also past what sampling alone would
  show for the decisions in the baseline and since; under that its status reads `within_noise`.
  The evaluator is a pure function of a snapshot (metrics + an optional baseline); status (`actual` /
  `computable` / `firing`) is computed at read time, never stored, so it stays correct as decisions
  accrue (a metric with no data reads "no data", not a false 0). **Distribution drift** measures the
  largest shift of any disposition share from a **captured baseline**: `POST /v1/flows/{id}/baseline`
  snapshots the current approve/decline/refer mix; `GET /v1/flows/{id}/drift` reports per-bucket
  baseline→current deltas + the max drift; a `distribution_drift` monitor alerts on it like any other.
  API: `POST /v1/flows/{id}/monitors` (`editor`), `GET /v1/flows/{id}/monitors` (rules + live status),
  `DELETE /v1/flows/{id}/monitors/{monitor_id}`, and `POST /v1/flows/{id}/monitors/check` (evaluate +
  push firing rules to webhooks). UI: a **Monitors** panel defines rules, captures a baseline, and shows
  firing/ok/no-data + the live drift readout.
- **Monitor scheduler (`monitor.Scheduler`):** an optional background sweep — set
  `INTRAKTIBLE_MONITOR_INTERVAL` (e.g. `1m`) and the server evaluates every monitor on that cadence,
  delivering to webhooks only on the **ok→firing edge** (recording an `Alerted` event) and resetting on
  `firing→ok` (a `Resolved` event), so a steadily-firing monitor is not re-sent each tick. Off by default
  (the `…/monitors/check` endpoint is the on-demand alternative). `Tick` does one tenant-wide sweep;
  `Run` wraps it on a ticker.
- **Outbound delivery (`decision-engine/notify`):** the platform's one sender. A **channel** is an
  http(s) endpoint (`POST /v1/webhooks`, `editor`) with an optional unique `name`, an optional
  `receipt_key`, and a `max_attempts` bound; it is active, paused
  (`POST /v1/webhooks/{id}/pause|resume`, `operator`), or retired (`DELETE`, final). It sends two
  ways:
  - **Alerts** are broadcast. A monitor check or a scheduler sweep POSTs the payload once to every
    active channel that subscribes to the reason, and records a `Delivered` event with the result.
    A failed alert is not queued: the scheduler that raised it re-fires on its next sweep.
  - **Durable deliveries** carry a retained artifact to one named channel
    (`decision.deliveries` stream). The platform feature that retains the artifact opens the
    delivery — fair lending does, when a notice is issued with method `channel`; no endpoint
    accepts one from a caller. The dispatcher claims each attempt in the log before sending,
    POSTs the exact bytes with `Intraktible-Delivery-*` headers and their SHA-256, retries a 5xx,
    429, or transport error with doubling backoff, treats an attempt with no recorded result after
    two minutes as lost and repeats it, and dead-letters at the bound, on any other 4xx, when the
    channel is retired, or when the retained bytes no longer match the hash the delivery was
    opened for. A paused channel holds its deliveries. `accepted` means the endpoint answered 2xx;
    `delivered` and `failed` are recorded only from a receipt
    (`POST /v1/deliveries/{id}/receipt`) whose Ed25519 signature verifies against the channel's
    `receipt_key`. `POST /v1/deliveries/{id}/redrive` reopens a dead-lettered or failed delivery
    once. The sweep runs on scheduler replicas every `INTRAKTIBLE_DELIVERY_INTERVAL` (default 15s).

  Both paths use the connector **egress guard** (`connectors.EgressPolicy.Client`, SSRF-safe at
  dial time), injected as a plain `*http.Client`. UI: the **Deliveries** page (channels, attempts,
  receipts, redrive), the webhook list in a flow's Monitors panel, and the notice section of a
  declined decision.
- **Flow export** (`decision-engine/export`, pure): a flow version renders to **Mermaid**
  (`flowchart`, `stateDiagram-v2`), **BPMN 2.0 XML with BPMNDI** layout (opens laid-out in
  bpmn.io / Camunda; node types map to start/end events, gateways, business-rule/service/script/user
  tasks), **Graphviz DOT** (`dot -Tsvg`/`-Tpng`), and **round-trippable JSON** (`{slug,name,version,
  etag,graph,input_schema}` — the `{graph,input_schema}` subset re-imports via `POST …/versions`); a
  **decision run** renders to a Mermaid **sequenceDiagram** trace, a **Graphviz DOT** path, or the full
  **decision-record JSON**. Exposed via
  `GET /v1/flows/{flow_id}/export?format=mermaid|mermaid-state|bpmn|dot|json[&version=N]`,
  `GET /v1/decisions/{decision_id}/export?format=mermaid|dot|json`, the `intraktible export` CLI, and the
  builder + decision-detail UI (download/copy per format).
- **Context + agents:** a decide call may carry `{entity_type, entity_id}`; the shell folds
  that entity's computed features into the input under `features.*` (so a Rule/Split expression can
  read `features.txn_count_24h`). When traversal reaches a **Connect** node, the
  shell invokes its named connector with the record at that exact point and
  resumes with the response under `connect.<output>`; an **AI** node similarly
  runs the governed agent release deployed in the decision's environment (or, in
  the sandbox, a registry draft) and resumes under `ai.<output>`. The
  request and result are separate durable effect events, and the pure core
  performs no I/O. The engine reaches the Context Layer / Agent Manager only
  through `FeatureProvider` / `ConnectorProvider` / `AgentProvider` **ports** in `command/`, satisfied
  by `features.Provider` / `connectors.Provider` / `agents.Provider` adapters wired at the composition
  root — so the dependency direction stays one-way. `WithFeatures` / `WithConnectors` / `WithAgents`
  enable them; without a provider, a flow using those nodes fails loudly.

The builder has **structured config panels for every node type** — the flat ones (split, connect, ai,
manual_review, output, code, assignment) and the nested-table ones (rule, scorecard, decision_table,
2d_matrix, with when→then / factor / row→output repeaters and a matrix cell grid) — with the raw-JSON
textarea kept as a per-type advanced view. The canvas supports **drag-to-connect** (drag between node
handles to add an edge) alongside the from/to form (D10). It also **imports a flow JSON** (paste or
upload a canonical flow source, a legacy flow export, or a bare `{graph}` / `{nodes,edges}` object)
onto the shared autosaved draft to validate and submit as one changeset; `input_schema` is preserved
across edits, imports, reviews, and publications. Canonical
`intraktible.authoring/v1` export is the repository-grade path: it strips layout noise, uses portable
component slugs with exact versions, records the exported actor/revision, and refuses graph fixtures
under workspace-classified sensitive keys. Bundle import resolves and compiles every member before
writing the first draft.
(CEL as a second condition engine was closed by decision — expr-lang + Starlark already cover it; see
the [expression-language contract](../docs/EXPRESSIONS.md).)
