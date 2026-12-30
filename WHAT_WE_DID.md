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

## Branch `e9-truth-and-isolation` (PR #193, opened 2026-12-30, unmerged)

Replace these with one table row when the pull request merges.

- `736685d` — code audit and product study recorded; `PLAN.md` §8b.8 and §8b.9 corrected,
  §8b.9a added (tranches E9–E12); every doc streamlined. The previous full text of each is at
  `d558775`.
- Dependencies: Go 1.27.5 and every Go module, npm package, GitHub Action, and container image
  updated; SvelteKit 3, ESLint 10, Vitest 5, `@xyflow/svelte` 2, Node 26; Go tools pinned;
  72-hour cooldown (`cmd/depcooldown`) with an advisory-checked override; npm license gate
  (`cmd/npmlicenses`); image quarantine raised to 72 hours; a compressed log segment is no
  longer decompressed without a bound.
- E9, first part: the packs, providers, and channel commands fold only the caller's tenant
  (F-1); pack lifecycle claims are per transition (F-2).
- E9, second part: demo AI is recorded as `simulated` (F-10); modeling cost only at an
  operator's price (F-12); the Providers and Packs pages send typed input, and the conformance
  test takes no result from the caller (F-13); `GET /source` and the footer link (F-17); docs
  site links (F-19); Terraform provider locks, and the Terraform and Node.js CI releases, under
  the cooldown (F-20); erasure routes in OpenAPI.
- Run by hand on the final tree: `make fmtcheck vet lint sast deadcode dupl vuln licenses
  cooldown image-pins container-release-check terraform-check`, `go test -race ./...` with
  `INTRAKTIBLE_TEST_POSTGRES` set, and in `web/` `check`, `lint`, `format:check`, unit tests,
  `build:docs`, and the native, embedded, and wasm-demo Playwright suites. Not run: GitHub CI and
  the real Shauth SSO test.
