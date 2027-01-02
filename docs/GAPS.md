<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# Honest gaps & competitive scope

Where intraktible is **missing, thin, or not what its name suggests**. It complements
[Enterprise readiness](ENTERPRISE.md), which lists the implemented controls. Read this page
before relying on any claim elsewhere.

## Limits behind a name

No surface is known to record an intent the system does not act on; the audit that found several
is closed out in [PLAN.md](https://github.com/e6qu/intraktible/blob/main/PLAN.md) §8b.9a, and open
defects are in [BUGS.md](https://github.com/e6qu/intraktible/blob/main/BUGS.md). These are the
places where a name promises more than the behaviour behind it:

- **Tenancy governs access, within limits.** Organization, workspace, and membership status are
  checked on every authenticated request and by every background job, and a refusal is a typed
  403. Access state is a projection, so a suspension or revocation takes effect when it is applied
  — normally milliseconds after it is acknowledged, not atomically with it — and a long-lived
  stream is checked when it connects, not while it stays open. Quotas exist for workspaces,
  decisions per UTC month, and model artifacts only; a quota can be overshot by the requests
  admitted in the same window. There is no spend quota, data residency, or per-tenant plan.
- **Solution packs carry flows only.** A pack installs flows through governed authoring. It
  cannot carry a policy, a case type, a model, a connector, or an agent, so a flow that names one
  of those still needs it set up in the workspace; the first-party packs say which. There is no
  pack registry: a published pack is a signed file its publisher hands you.

- **The demo's AI is simulated.** Live AI calls in the hosted demo are answered by an in-browser
  simulator, and the seeded historical runs are scripted. Both are recorded under the provider
  `simulated` with `simulated-` model names, and the demo banner says so; token counts in the
  seeded history are derived from text length, not metered.
- **An external model artifact's trust is the operator's list.** An artifact registers only when
  signed by a publisher key in `INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS`, and the platform fetches
  and hashes its bytes at every promotion. Vulnerability-scan results are the caller's
  declaration: they are shown as unverified and the platform runs no scanner.
- **Case evidence names a record that exists, not one that is relevant.** A link is refused
  unless its subject exists in the workspace; whether that decision or entity has anything to do
  with the case is the reviewer's judgement.

## Positioning: a decision engine with light, durable orchestration

intraktible is a **decision engine** first: a `/decide` call runs a flow as a
deterministic DAG pass and returns a recorded outcome. It now also does **durable
human-task orchestration** — a flow can pause mid-graph and resume — but it is **not** a
full process-orchestration engine (Camunda-class), and does not claim to be.

| Capability | Orchestration engines (Camunda) | intraktible |
| --- | --- | --- |
| Durable wait states / human tasks that suspend & resume | yes | **yes** — a `manual_review` node with `suspend` pauses the decision; its governed case routes and QA-escalates independently, and the exact recorded reviewer outcome resumes the pinned execution |
| Long-running process instances | yes | **partial** — a suspended decision is a durable instance, but there is no separate process/instance model beyond the flow |
| Timer-driven resume (a paused decision auto-resumes after a delay) | yes | **no — deliberate non-goal** — a human task waits for the human; time pressure is handled by *reminders* (due-soon + overdue notifications and a webhook escalation), not by auto-advancing the decision |
| Message/signal events, correlation | yes | **no** (possible, unbuilt) — resume is reviewer-driven today |
| Parallel gateways / fork-join / multi-instance | yes | **no** — `split` is exclusive-only |
| Compensation / sagas / sub-processes | yes | **no** |

The durable suspend/resume is real and replayable (the resumed decision's trace spans
the pre- and post-pause nodes). **Timer-driven resume is a deliberate non-goal** — a
suspended human task is meant to wait for a human, and the SLA reminder/notification
system nudges the reviewer rather than auto-resolving the step. The other absent
primitives — message/signal resumption, parallel fork-join, sagas — are not present
today.

**Scale-to-zero, by design.** A suspended decision is *not* a workflow held resident in a
worker's memory (the actor/worker model of Temporal/Camunda, which keeps the instance
alive). It is just a `DecisionSuspended` event in the durable log plus its projected
read-model record — **pure data at rest**. While paused it consumes **no compute and no
resident memory**; the server can scale to zero or restart entirely, and the suspended
decision survives and rehydrates from the event log only when someone resumes it. This is
a property of the event-sourced core, not an extra subsystem — so it adds no architectural
complexity. It is proven by a cold-rebuild test (`history.TestSuspendedDecisionSurvivesColdRebuild`):
the entire read model is discarded and rebuilt from the log, and the suspended decision
still resumes to completion.

**Reminders, not auto-resume.** A human step waits for the human. Due-soon and overdue
notifications reach the assignee (or a shared reviewer queue when unassigned), and an overdue task
escalates to an operator-configured webhook.

## Thin areas

1. **Data providers.** Connectors are generic: HTTP, GraphQL, SQL (SQLite and Postgres, read-only),
   Plaid- and Stripe-shaped adapters, a bureau-shaped POST that normalizes a response through
   configurable field paths, and in-process sanctions screening against an operator-supplied
   watchlist. None has been run against a live bureau or vendor, there are no maintained vendor
   integrations, and the fraud, OCR, and device-risk catalog entries are plain HTTP templates. There
   is no MySQL connector.
2. **Feature computation at volume.** Features are computed point-in-time with a read-through
   cache. A cold or expired value folds the entity's whole event stream — there are no
   incrementally maintained rolling aggregates and no streaming ingestion.
3. **Model training.** Training fits logistic regression or gradient-boosted trees, both
   deterministic, from a governed snapshot. There are no neural networks, no hyperparameter search,
   and no ONNX runtime, and a fit holds its rows in one worker's memory.
4. **Retired paths still in service.** Each of models, agents, and traffic splitting now has one
   governed path, and the older one is refused at the next deployment or approval. What a workspace
   deployed before that keeps serving until its owner takes the listed step (the Retired paths
   page); nothing migrates it automatically.
5. **AI providers.** One adapter ships: an OpenAI-compatible HTTP client. Other providers work only
   through a compatible endpoint.
6. **Scorecards.** A trained model can be calibrated and report points on a base-points,
   base-odds, points-to-double scale, and each prediction records what every input moved it by.
   The calibration is one slope and offset on the log-odds, not isotonic regression. The banded
   Scorecard node is still written by hand: nothing fits its bands or weights from data.
7. **Drift.** Each model input has a population stability index against the baseline, read
   against what sampling alone would show. Inputs are counted on a logarithmic grid, so values
   closer together than about 4% of their size are not told apart: a year or an identifier reads
   as one value. Alerts are sent on a model's prediction index, not on an input's.
8. **Outbound communication.** One transport: an HTTP POST to a channel's endpoint. Alerts are
   broadcast; a retained artifact (today, an issued adverse-action notice) is a durable delivery
   with retries, a dead-letter bound, and signed provider receipts. There is no built-in email,
   SMS, or postal sender: the endpoint is the operator's own mail house or messaging provider, and
   outbound requests are not signed.
9. **Scale and regions.** Single region. The Postgres event log serializes appends to preserve one
   total order; measured throughput is in
   [PERFORMANCE](https://github.com/e6qu/intraktible/blob/main/docs/PERFORMANCE.md). No published
   capacity or availability profile has been measured for a multi-replica deployment. The first
   start of every release builds that release's read models from the whole event log, beside the
   ones being served: an upgrade takes time in proportion to the history, the store holds two
   copies of the read models until the old ones are retired, and there is no incremental or
   per-read-model migration.
10. **Operating evidence.** No certification, penetration test, or production reference deployment
    exists.

## Where intraktible leads

The **single-binary self-host** (embedded UI, no cloud dependency), the **event-sourced, replayable
core** — every decision can be re-run from its recorded inputs and effects — and the **model-risk
inventory** assembled from live evidence are strengths that commercial decisioning SaaS and
orchestration engines do not offer out of the box.
