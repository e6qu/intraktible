<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# intraktible — known issues

What is wrong **now**, what was closed by decision, and an index of the past
audit rounds. Updated in the same PR that opens or closes an issue. Evidence for
each open item (file and line, how it was shown) is in [DO_NEXT.md](DO_NEXT.md);
the plan that closes them is [PLAN.md](PLAN.md) §8b.9a.

Format: `ID | severity | component | description | tranche`.

## Open

No code defect is open.

Not code, and not closable by a PR:

- `N-1 | — | connectors | Breadth of maintained provider integrations needs commercial relationships and per-provider API contracts. The bureau connector is a generic authenticated POST with configurable response paths; it has not been run against any bureau. | —`
- `N-2 | — | organization | SOC 2 / ISO 27001, penetration testing, and model-validation staffing (PLAN.md §8b.10). | —`

## Closed by decision

- `D9 | decision-engine | CEL conditions — won't implement. expr-lang serves Rule/Split conditions and Assignment; Starlark serves the Code node. A second expression engine would add a dependency and parallel semantics for no new capability.`
- `D11 | decision-engine | Batching the per-node decision events — won't implement. The per-node stream is the replayable decision history (PLAN.md §3.3).`
- `— | decision-engine | Timer-driven auto-resume of a suspended human task — deliberate non-goal; reminders and SLA escalation pull the reviewer instead (docs/GAPS.md).`

## Entries still cited from code

- `D21 | store | Postgres projection store behind store.Store (--store=postgres). Its contract tests are gated on INTRAKTIBLE_TEST_POSTGRES; the default Go job skips them and the dedicated postgres CI job runs them against a live server.`

## Past rounds

Roughly 770 entries were fixed, shipped, or verified between the MVP and
2026-11-30. They are history, not open work, so only the index is kept here.
The full text of every entry is in git: `git show d558775:BUGS.md`.

**Before 2026-07-02.** MVP phases 0–5 and audit rounds 1–10: design decisions
(D-series), type-strengthening (TS-series), security, fuzzing, accessibility,
and UI findings; fair lending and adverse action (phase 6); model governance
(phase 7); multi-replica projection safety, log compaction, and the decide
benchmark (phase 8); connector retry and circuit breaking (phase 9);
tenant-stream indexes and paged history (phase 10); legal hold, retention,
consent, GLBA opt-out, reconsideration, contest, and compliance registers
(phase 11).

Closed by E15 (PR #200, PLAN.md §8b.9d): **F-28, high** — the first start of a release read the whole
event log into memory and replayed it in one transaction that held the lock every projection
writer takes, so memory grew with the history (164 MB at 200,000 small events), the processes
still serving applied nothing until it ended, and then all of them left the pool at once. Each
build now keeps read models of its own and builds them a page at a time beside the ones being
served; those nobody runs are retired after a window. Found and fixed with it: **F-29, medium**
— a SQLite writer waiting for a lock another process took back to back was starved, because
SQLite's own wait polls at most ten times a second (the store now polls every millisecond and a
writer that held the lock long stands aside before taking it again); **F-30, medium** — the
cache of computed feature values sat outside every read model, so after a release that changed
how a feature is computed, the value the old code computed was served until the entity's next
event; **F-31, low** — the `log` and `backup` commands, the case manager's opened-case fold,
and the assist recovery scan each read the whole log into memory.

Closed by E14 (PR #199, `2c70fe4`, PLAN.md §8b.9c): **F-22** (a durable projection store resumed from one
checkpoint and never rebuilt, so a projector a release added or changed served stale or empty
read models on every production path; progress is now kept for each projector with the build
that wrote it, and another build rebuilds from the log), **F-23** (processes split by `--modules`
shared that checkpoint with different projectors, so each skipped the events another applied
first), and **F-24** (the SQLite store excluded a second writer only inside one process). Found
and fixed with it, all in the same path and none of them new: **F-25, high** — the Postgres store
refused a NUL byte in a key and a NUL, an unpaired surrogate, or an out-of-range number in a
document, so on a server with its read models in Postgres the first consent recorded, or one
decide request whose data held `"\u0000"`, stopped every read model for good; **F-26, high** —
`serve` held its port and answered nothing while it brought the read models up to the log, so a
liveness probe would kill a long rebuild partway, every time; **F-27, medium** — a SQLite writer
waited five seconds for the write lock another process held and then failed, which stopped the
projections of processes running beside one that was rebuilding. Also: the Postgres projection
tests cleared the shared progress record to get a clean start, under other packages' tests
running on the same database.

Found and fixed by E13 (PR #198, `22dcd74`, PLAN.md §8b.9b), none of them on the open list: the logistic training
runtime's explanation contract named a per-input contribution that nothing computed (every
attributable prediction now records one); a population stability index over a handful of
observations read as significant drift and could fire a model's drift alert or a flow's
`distribution_drift_psi` or `distribution_drift_kl` rule (each is now read against what sampling alone would show, and a
window too thin to judge fires nothing); input drift was a mean and variance shift that a
constant baseline could not measure at all (now an index per input); a training job's evaluation
would have scored rows a boosted fit or a calibration had read (it scores only the partitions
the request did not read); and the OpenAPI document listed monitor operators the API refuses
(`>`, `>=`, …; it takes `gt` and `lt`) and omitted two of its metrics.

Closed by E12 (PR #197, `6c40498`): **F-14** (an AI node
outside the sandbox is answered by a governed release deployed in the decision's environment, and
a flow version goes live there only on such nodes; a model version without lineage cannot be
approved; a deployment carries no challenger. What already ran on the retired paths keeps serving
and is listed for its owner by `GET /v1/legacy-dependencies`). Found and fixed with it: the
recovery scan judged a decision's lease against the time it reached the decision instead of the
time it read the log, so a healthy decision that finished mid-scan was claimed and abandoned; and
`mrm` ignored a failed read of a draft's evaluation cases.

Closed by E11 (PR #195, `ae43669`): **F-8** (organization,
workspace, and membership status are checked on every authenticated request and by every
background loop; a refusal is a typed 403; a key is minted only for a member and acts with the
lower of its role and the membership's; SCIM deprovisioning ends memberships), **F-9** (decision
and artifact quotas are metered and refuse with 429; residency region, plan, spend, retention
days, and feature flags are removed), **F-11** (external artifacts register only under an
operator-listed publisher key, their bytes are fetched and hashed by the platform at every
promotion, and scanner results are labelled an unverified declaration), the rest of **F-15** (the
`staging` key scope), and **F-21** (an evidence link's subject must exist in the caller's
workspace). Found and fixed with them: the web client rendered any 403 as "admins only", so a
suspended tenant looked like a role restriction; and the demo minted a key for every cast member
at boot, which a suspended membership would have turned into a demo that cannot start.

Closed by E10 (PR #194, `b2aa8bf`): **F-3** (a pack is a
bundle of canonical flow sources, first party or signed with Ed25519 by a publisher the
operator configured; install, upgrade, and rollback open reviewed changesets through
governed authoring; non-flow artifact kinds are refused at registration), **F-4** (`comms/`
is deleted; `decision-engine/notify` sends durable deliveries with retry, recovery,
dead-letter, redrive, and "delivered" only from a provider-signed receipt), **F-5** (a
provider binds one connector per environment and every fetch path resolves through it;
undeployed, paused, or retired fails the fetch; the declared contract and schema are
enforced), **F-6** (health counts every fetch outcome on every path), **F-7** (the
evidence-source field is removed; requirement kinds stay enforced), and the connector half
of **F-15** (a sandbox decision no longer calls the production binding).

Closed by E9 (PR #193, merged 2026-12-30 as `8ed0804`): **F-1** (the
packs, providers, and comms command folds read only the caller's tenant; a repository-wide
test fails for any new tenant-blind fold), **F-2** (pack lifecycle claims are per
transition), **F-16** (image pins bumped; quarantine raised to 72 hours), **F-18** (npm
licenses gated by `cmd/npmlicenses`; the entry was wrong to say nothing ran — CI ran
`npx license-checker` over production packages only, fetched unpinned on every run);
**F-10** (the seeded and live demo AI answer to the provider `simulated` with `simulated-`
model names; the seeder and its test refuse any other, and the banner says so); **F-12**
(the invented compute rate is gone; a cost appears only at
`INTRAKTIBLE_MODELING_COMPUTE_UNIT_USD`); **F-13** (the Providers and Packs pages send
what the operator types; found with it and fixed: `POST …/test` accepted the caller's own
`passed: true`, and now takes an empty body and records only what its fetch did, and the
CLI's `providers configure` sent an empty configuration); **F-17** (`GET /source` and a
footer link on every page); **F-19** (docs-site links to unpublished files go to the
repository, and a missing page or dead link fails the build — which found two); **F-20**
(Terraform provider lock files are committed and read by the cooldown, with the Terraform
and Node.js releases CI installs, both now exact pins). The erasure routes are in the
OpenAPI document.

| Date | Round |
| --- | --- |
| 2026-07-02 | Audit round 11 — comprehensive review: code + architecture + live UI/UX with screenshots |
| 2026-07-02 | Demo-realism round: the Pages demo behaves like a real deployment |
| 2026-07-02 | Design-window round: the builder becomes a Miro-style design tool + journey fixes |
| 2026-07-03 | Design-window round 2: direct manipulation completed + journey round 2 |
| 2026-07-03 | Design-window round 3: Miro toolset + the dead-end silent success |
| 2026-07-03 | Depth round: fully-populated demo, step-by-step help everywhere, extended journeys |
| 2026-07-04 | Depth round 2: detail surfaces, the drift unit bug, sample datasets |
| 2026-07-04 | Depth round 3: the journeys, performed; search depth; mobile |
| 2026-07-04 | Execution-authenticity audit: are the workflows actually executed? |
| 2026-07-04 | Engine-parity round: the demo engine, differentially proven |
| 2026-07-05 | Engine convergence: ONE backend — native and wasm |
| 2026-07-05 | Descriptions, AI analysis, discussions, AI-readable pages |
| 2026-07-11 | Journeys + correctness audit round: five-lens review (security, backend, frontend, docs, fake-functionality) |
| 2026-07-11 | Production-hardening + deployment round: make it enterprise-deployable |
| 2026-07-11 | UI/UX + user-flow round: the follow-up to the hardening round |
| 2026-07-11 | Product-completeness round: the cheap/credible gaps from docs/GAPS.md |
| 2026-07-11 | Feature-store round: GAPS #1, the biggest data gap |
| 2026-07-11 | Real-connectors round: GAPS #2 — real bureau/KYC adapters + Postgres |
| 2026-07-11 | Model-training round: GAPS #4 — a real fit pipeline |
| 2026-07-11 | Model-monitoring round: GAPS #6 — covariate drift + actuals |
| 2026-07-11 | Indexed-audit round: GAPS #9 — audit query O(n) → indexed |
| 2026-07-12 | Boyscout sweep: parallel review → verified fixes |
| 2026-07-17 | Access-model review |
| 2026-07-20 | Container publication contract |
| 2026-07-20 | Shared-VPC deployment review |
| 2026-07-20 | GitHub Pages structured-agent preview repair |
| 2026-07-20 | Shauth signed-out recovery audit |
| 2026-07-27 | Production-readiness audit: LB + multi-replica, launch-origin gate, CI honesty |
| 2026-07-27 | Docs-claim verification + NATS delivery health |
| 2026-07-27 | Split-profile usability + Linux throughput correction |
| 2026-07-27 | Security review: authorization-by-default |
| 2026-07-27 | Journey coverage: the missing API-e2e layer |
| 2026-07-27 | Remaining coverage + a silent filter fallback |
| 2026-07-27 | Networked-log authoring + durable throughput |
| 2026-07-27 | Event-log optimistic-claim parity |
| 2026-07-27 | NATS claim lifetime + retained-history integrity |
| 2026-07-27 | Whole-product journey audit: UI → command → scheduler → replay |
| 2026-07-29 | Whole-product journey audit: independent validation + issued artifacts |
| 2026-07-29 | Whole-product journey audit: governed decision dependencies |
| 2026-07-30 | Whole-product journey audit: candidate-faithful shadow evidence |
| 2026-07-30 | Whole-product journey audit: attributable model actuals |
| 2026-07-30 | Enterprise E1: durable execution integrity |
| 2026-07-30 | Enterprise E2: experimentation, outcomes, and population automation |
| 2026-07-30 | Enterprise E3: governed case operations |
| 2026-07-30 | Enterprise E4: collaborative authoring and governed delivery |
| 2026-07-30 | Enterprise E5: governed agentic operations and human/AI learning |
| 2026-07-31 | Enterprise E6: model and context data-science platform |
| 2026-07-31 | Enterprise E7: tenant administration control plane |
| 2026-08-01 | Enterprise E7 completion: scale, DR, network, and isolation |
| 2026-08-01 | Enterprise E8: versioned provider lifecycle |
| 2026-08-01 | Enterprise E8: installable solution packs |
| 2026-08-02 | Enterprise E8 final: issue fixes + regulatory boundaries + phase-close |
| 2026-08-28 | Application monitoring delivery |
| 2026-10-11 | Container image sources |

The E8 rows and the first E7 row above recorded those tranches as delivered.
The 2026-12-30 audit found otherwise; the open list at the top of this file and
PLAN.md §8b.8–§8b.9 are authoritative.
