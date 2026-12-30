<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# Honest gaps & competitive scope

Where intraktible is **missing, thin, or not what its name suggests**. It complements
[Enterprise readiness](ENTERPRISE.md), which lists the implemented controls. Read this page
before relying on any claim elsewhere.

## Surfaces that record but do not act

Four surfaces exist in the API and UI and currently record lifecycle events without the behaviour
the events describe. Treat them as absent.

| Surface | What it suggests | What happens |
| --- | --- | --- |
| **Provider lifecycle** (`/v1/providers`) | Pausing or retiring a provider stops its traffic; conformance tests and health are measured. | No fetch consults provider state. The conformance test is one fetch that passes on any valid JSON. Health counts only manual successful fetches, so errors are always zero. |
| **Solution packs** (`/v1/packs`) | Installing a pack adds its flows, policies, and case types to the workspace. | Install records an event and creates nothing. Any non-empty string is accepted as a signature. |
| **Communication channels** (`/v1/comms`) | Messages are sent to applicants and delivery is tracked. | There is no sender. The "delivery" endpoint stores whatever the caller reports. |
| **Tenant suspension and quotas** (`/v1/tenancy`) | Suspending a tenant or revoking a member removes access; quotas limit usage. | Access is unchanged. Only the workspace count is enforced; decision, artifact, and spend quotas, residency, and plan are stored and never read. |

These are being made real or removed; the plan and its exit evidence are in
[PLAN.md](https://github.com/e6qu/intraktible/blob/main/PLAN.md) §8b.9a, and the individual defects
are in [BUGS.md](https://github.com/e6qu/intraktible/blob/main/BUGS.md).

Two further limits of the same kind:

- **The demo's AI is simulated.** Live AI calls in the hosted demo are answered by an in-browser
  simulator, and the seeded historical runs are scripted. Both are recorded under the provider
  `simulated` with `simulated-` model names, and the demo banner says so; token counts in the
  seeded history are derived from text length, not metered.
- **External model artifacts have no trust anchor.** Registering an externally trained artifact
  verifies its signature against a key supplied in the same request and accepts caller-declared
  scan results.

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
3. **Model training.** Training fits logistic regression only. Gradient-boosted trees can be
   served but not trained here, and there is no ONNX runtime.
4. **More than one way to do the same thing.** There are several ways to create a model, two agent
   registries (flow AI nodes use the older, ungoverned one), and a legacy deployment-level challenger
   beside governed experiments. Convergence is planned (PLAN §8b.9a, E12).
5. **AI providers.** One adapter ships: an OpenAI-compatible HTTP client. Other providers work only
   through a compatible endpoint.
6. **Scorecards.** Banded scoring with reason codes, but no points-to-double-odds scaling or
   calibration.
7. **Drift.** Covariate drift is a mean and variance shift per feature, not a per-feature PSI
   histogram.
8. **Outbound communication.** Webhooks only. There is no email or SMS delivery.
9. **Scale and regions.** Single region. The Postgres event log serializes appends to preserve one
   total order; measured throughput is in
   [PERFORMANCE](https://github.com/e6qu/intraktible/blob/main/docs/PERFORMANCE.md). No published
   capacity or availability profile has been measured for a multi-replica deployment.
10. **Operating evidence.** No certification, penetration test, or production reference deployment
    exists.

## Where intraktible leads

The **single-binary self-host** (embedded UI, no cloud dependency), the **event-sourced, replayable
core** — every decision can be re-run from its recorded inputs and effects — and the **model-risk
inventory** assembled from live evidence are strengths that commercial decisioning SaaS and
orchestration engines do not offer out of the box.
