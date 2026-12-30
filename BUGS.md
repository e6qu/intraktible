<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# intraktible — known issues

What is wrong **now**, what was closed by decision, and an index of the past
audit rounds. Updated in the same PR that opens or closes an issue. Evidence for
each open item (file and line, how it was shown) is in [DO_NEXT.md](DO_NEXT.md);
the plan that closes them is [PLAN.md](PLAN.md) §8b.9a.

Format: `ID | severity | component | description | tranche`.

## Open

Found by the 2026-12-30 code audit of `main` at `d558775`.

- `F-1 | CRITICAL | packs, providers, comms | The command folds filter by stream and name only, never by organization or workspace. Shown for packs: tenant B installs tenant A's pack, and B's first define is numbered after A's. | E9`
- `F-2 | HIGH | packs | Install, upgrade, and rollback use permanent uniqueness claims, so reinstalling after retire (or re-upgrading after a rollback) fails forever. | E9`
- `F-3 | HIGH | packs | Install appends an event and creates no artifact. The signature is any non-empty string. The UI submits placeholder artifact content. | E10`
- `F-4 | HIGH | comms | The delivery endpoint stores caller-authored "delivered" evidence; there is no sender. No tests, SDK, CLI, or UI. | E10`
- `F-5 | HIGH | providers | Provider state is not read by the connector or decision path, so pause, retire, and not-deployed block nothing. The conformance contract is never enforced; the test passes on any valid JSON and marks every environment tested. | E10`
- `F-6 | MED | providers | Health counts only successful manual fetches. Failed fetches record nothing and Connect-node traffic is not counted, so the error count is always zero. | E10`
- `F-7 | MED | case-manager | The evidence-requirement source field is never validated, enforced, projected, or shown. | E10`
- `F-8 | HIGH | tenancy + auth | Suspending or deleting an organization or workspace, or revoking a membership, changes no key's or session's access. | E11`
- `F-9 | MED | tenancy | Only the workspace-count quota is enforced. Decision, artifact, and spend quotas, residency region, plan, retention days, and feature flags are stored and never read. | E11`
- `F-10 | MED | demo seed | Handcrafted AI output is recorded with provider "anthropic" and unprefixed claude model names; live demo runs are labelled simulated, the seeded history is not. | E9`
- `F-11 | MED | modeling | External artifact registration verifies the signature against a public key from the same request, never fetches the bytes it hashes, and accepts caller-declared vulnerability counts. | E11`
- `F-12 | LOW | modeling | Job cost is compute units multiplied by a hard-coded rate. | E9`
- `F-13 | MED | web | The Providers page sends a fixed approval reason, an empty configuration, and a preset test result. | E9`
- `F-14 | MED | agents, models, flows | Three concepts are modelled twice with different rigor: AI nodes call the ungoverned agent registry while governed releases serve only case assists; hand-authored and synchronously trained models bypass the lineage path; deployment-level percentage challengers coexist with governed experiments. | E12`
- `F-15 | MED | connectors + auth | Connectors have no environment, so sandbox and production decisions call the same endpoint with the same credentials. API-key scope has no staging value. | E10, E11`
- `F-17 | MED | web + httpx | AGPL §13 source offer: docs/LICENSING.md promises a source link in the UI and a /source endpoint. Neither exists in the served application; only the public demo banner links the repository. | E9`
- `F-18 | MED | ci + web | npm dependency licenses are not gated. README, PLAN, and docs/LICENSING.md claimed a license-checker gate; only go-licenses runs. Add an allowlist check for web dependencies (a new dev tool — announce it first). | E9`
- `F-19 | LOW | web/scripts/build-docs.mjs | The docs site rewrites every relative .md link to <name>.html, so links to unpublished files (PLAN.md, BUGS.md, STATUS.md, docs/DEPLOY.md, …) are broken on the published site; and a missing source page is skipped with a warning instead of failing the build. Rewrite unpublished targets to the repository URL and fail on a missing page. | E9`
- `F-16 | MED | ci + images | Six pinned container images have drifted from upstream, so the scheduled image-pins check fails on main daily (since at least 2026-12-26): buildkit buildx-stable-1, golang 1.27.4-bookworm, node 22-bookworm-slim, postgres 16, 17-alpine, and 17.12-alpine. The check is working as designed (docs/CONVENTIONS.md, Container image pins). Bumping the digests is a container-image change — announce it first. | E9`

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
