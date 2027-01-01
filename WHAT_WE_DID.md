<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# WHAT_WE_DID — completed work, newest last

One line per merged pull request, with the commit that proves it. The reasoning,
measurements, and per-fix evidence live in each PR description and commit
message — `gh pr view <n>` or `git show <sha>`. The live queue is `DO_NEXT.md`.

Work before PR #145 (the MVP, phases 0–11, audit rounds 1–11, the wasm demo, SSO,
and the AWS deployment module) predates this file; `PLAN.md` §8 summarizes it and
`git log` has the detail.

## Production-readiness and journey audits (2026-07-26 → 2026-07-30)

| PR | Merged | Commit | What landed |
| --- | --- | --- | --- |
| #145 | 07-26 | `b633613` | Postgres log no longer loses events under concurrent appends (advisory lock to commit); anonymous browser navigation fails closed; `--log=file` in production is a boot refusal; readiness drains on SIGTERM; the `postgres` and `e2e-embedded` CI jobs actually gate. |
| #146 | 07-27 | `ba80316` | Append-lock cost measured; a dead NATS feed is reported; every documented `/v1` endpoint checked against registered routes. |
| #147 | 07-27 | `04ee58d` | The split profile can authenticate (bootstrap key); append throughput re-measured on Linux and the macOS figures withdrawn. |
| #148 | 07-27 | `75867c5` | Every registered route has a pinned role; an unpinned or silently moved route fails a test. |
| #149 | 07-27 | `fbfceb8` | API end-to-end coverage for the two journeys that had none. |
| #150 | 07-27 | `509fca3` | Model-risk page no longer renders blank on an empty workspace; a malformed date filter is a 400; browser specs for `/compliance`, `/fairlending`, `/mrm`, `/me`. |
| #152 | 07-27 | `5e03f6f` | `--log=postgres` can author flows (claim keys encoded at the Postgres boundary); durable decide throughput measured. |
| #153 | 07-27 | `6e9662b` | One uniqueness-claim contract enforced across memory, WAL, SQLite, NATS, Postgres, and the encrypting wrapper. |
| #154 | 07-27 | `47d024b` | NATS claims are permanent; an existing stream is reconciled to unbounded file storage or refused. |
| #155 | 07-27 | `fea7a26` | First whole-product journey audit: statutory holds honored by every sweep, governed scheduled deployment, durable SLA webhooks, role-gated notifications. |
| #156 | 07-28 | `92b285f` | Context data operable from the browser; one read-after-write contract across the UI. |
| #157 | 07-29 | `8622b7a` | Model approval requires independent validation; adverse-action notices retain the exact issued bytes. |
| #158 | 07-30 | `002e9d3` | Policy activation governed per environment; AI nodes pin an immutable agent version. |
| #159 | 07-30 | `7a7be66` | Shadow evaluation resolves its own dependencies; model actuals derive from recorded decisions. |

## Enterprise tranches (2026-07-30 → 2026-08-02)

| PR | Merged | Commit | What landed |
| --- | --- | --- | --- |
| #160 | 07-30 | `fea2a7e` | **E1.** Effects resolved only when reached; decision idempotency; cross-replica recovery leases; durable agent runs; api/worker/scheduler process roles. |
| #161 | 07-30 | `565e1d2` | **E2.** Governed experiments with stable assignment and reached exposure; decision-linked outcomes with corrections; durable population jobs. |
| #162 | 07-30 | `89bca6a` | **E3.** Governed case types, routing, bulk operations, evidence, independent QA, analytics. |
| #163 | 07-30 | `0eea197` | **E4.** Revisioned drafts, presence, reusable components, server-side diff, changesets, canonical import. |
| #164 | 07-31 | `593eda9` | **E5.** Agent templates, releases, evaluation campaigns, deployments, case assists, tool approvals, safety incidents. |
| #165 | 07-31 | `c560b1d` | **E6.** Source schemas and quality contracts, point-in-time snapshots, training and evaluation jobs, artifact registry. |
| #166 | 07-31 | `a40b184` | **E6.** Modeling browser journeys; dependent-aware schema and model retirement. |
| #167 | 07-31 | `c9957b2` | **E7.** Tenant administration events, API, CLI, UI. *Suspension, deletion, and membership do not govern access; see PLAN.md §8b.8.* |
| #168 | 07-31 | `909da79` | **E7.** Leader-elected scheduler replicas. |
| #169 | 08-01 | `09c8e14` | **E7.** Bulk ingestion, backup/restore, IP allowlist, projection-lag backpressure, `/capacity`, cursor pagination. |
| #170 | 08-01 | `e36dfa6` | **E8.** Provider lifecycle events, API, CLI, UI. *Does not affect connector fetches; see PLAN.md §8b.9.* |
| #171 | 08-01 | `59e5161` | **E8.** Solution-pack lifecycle events, API, CLI, UI. *Installs nothing; see PLAN.md §8b.9.* |
| #172 | 08-01 | `d5e76b0` | **E8.** Conformance test performs one real connector fetch; provider health counter. *Both shallow; see PLAN.md §8b.9.* |
| #174 | 08-02 | `0f88d64` | **E8.** `extension` connector type (real); communication-channel events. *No sender; see PLAN.md §8b.9.* |
| #175 | 08-02 | `b3c1711` | **E8.** Single-provider SSO auto-redirect; anonymous `/v1/me` is 401; an evidence-source field. *The field is unread; see PLAN.md §8b.9.* |

## Maintenance (2026-08-02 → 2026-11-30)

| PR | Merged | Commit | What landed |
| --- | --- | --- | --- |
| #177, #178 | 08-02 | `8e706f9` | `check-config` runs the server's own production preflight; CI gate. |
| #179, #180 | 08-13 | `5f5ab4b` | Front-channel logout answers with a frameable document. |
| #181 | 08-26 | `aa545af` | Timed sweeps stop reading the entire log every tick. |
| #182 | 08-26 | `80cfcc5` | SLA fold reads only the two streams it needs. |
| #183 | 08-28 | `95c9c78` | Authenticated `GET /monitoring/observation`. |
| #184 | 08-28 | `002415a` | Demo home counts every pending-approval source. |
| #185 | 08-28 | `d2b42b9` | SDK test waits for the projected decision index. |
| #186 | 09-07 | `831fecf` | A client cancel is not reported as a server error. |
| #187 | 09-11 | `00eb537` | A crash-burned sequence no longer wedges the projection. |
| #188 | 10-09 | `c3f2f1b` | Go 1.26.9, x/net, OpenTelemetry, and gRPC updates for three advisories. |
| #189–#191 | 10-11 | `d7ba182` | CI, build, and compose images pulled from mirrors, pinned by digest. |
| #192 | 11-30 | `d558775` | Go 1.27.4, JOSE, x/net, x/crypto, compress, crewjam/saml 0.6.3 (closes GO-2026-6909), Debian 13 runtime. |
| #193 | 12-30 | `8ed0804` | E9: docs rewritten to match the code; every dependency updated under a 72-hour cooldown with license gates; tenant-scoped packs, providers, and channel commands; demo AI labelled simulated; `GET /source`; no invented modeling cost; typed input on the Providers and Packs pages and a conformance test that takes no result from the caller; Terraform, Node.js, and provider pins. |
| #194 | 12-31 | `b2aa8bf` | E10: providers govern every connector call through one gateway; the extension contract is published with a conformance command; `comms/` replaced by one durable outbound delivery subsystem where "delivered" comes only from a signed receipt; solution packs are signed bundles installed through reviewed changesets; the unread evidence-source field removed. |
| #195 | 12-31 | `ae43669` | E11: organization, workspace, and membership status govern every request and background loop; decision and artifact quotas are metered; external model artifacts register only under an operator-listed publisher and their bytes are hashed at every promotion; a case evidence link must name an existing record; SCIM deprovisioning ends memberships; a `staging` key scope; the tenancy page, access-refused screen, and demo follow. |
| #196 | 12-31 | `918748c` | Web toolchain: oxlint replaces ESLint (template rules kept as a Vitest test), TypeScript 7.1, browser tests type-checked. |
| #197 | 12-31 | `6c40498` | E12: an AI node outside the sandbox runs a reviewed, deployed agent release; a model needs lineage to be approved; deployments carry no challenger; `GET /v1/legacy-dependencies` and the Retired paths page list what still runs on the older paths; navigation grouped by job; the flow page and API client split. |
| #198 | 12-31 | `22dcd74` | E13: the governed job trains gradient-boosted trees, calibrates a model and scales it to points; every attributable prediction records why; each input has a stability index, and no index fires an alert inside sampling noise. |
| #199 | 01-01 | `2c70fe4` | E14: a durable store records each read model's progress with the build that wrote it and rebuilds from the log when the program changes; processes split by module no longer skip each other's events; the Postgres store holds every key and document the others do; `serve` answers probes while it rebuilds. |
