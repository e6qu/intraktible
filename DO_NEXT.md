<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# DO_NEXT — the live work queue

Ordered. Work top-down. When an item is done, add its line to `WHAT_WE_DID.md` and delete it here.
Each entry carries the evidence needed to act on it cold; the one-line register with severities is
[BUGS.md](BUGS.md) (IDs in brackets), and the plan with exit evidence is [PLAN.md](PLAN.md) §8b.9a.

`CONFIRMED-OK` entries at the bottom record questions that were investigated and are settled.

---

## Queue

Everything below was read from `main` at `d558775` on 2026-12-30. Nothing is fixed yet. The
build-or-cut choices were delegated by the owner and are recorded as decided in PLAN §8b.9a — do not
reopen them. Start E9 on a fresh branch from a freshly fetched `origin/main`.

### Before E9

0. **Commit the documentation rewrite of 2026-12-30.** It is uncommitted on `main`. Branch first.
   Only documentation and `pages/index.html` changed; no hook formats root markdown. Relative
   links, anchors, and SPDX headers were checked by script.
1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.

### E9 — truth and isolation

2. **[F-1] Tenant-blind command folds — fix first.** `foldPacks`
   (`packs/command/command.go:47`), `providerDeployed` (`:323`), `foldChannels`
   (`comms/command/command.go:41`), and `foldVersions` (`providers/command/command.go:52`) filter
   by stream and name, never `e.Org` / `e.Workspace`. Shown with a throwaway test: tenant B
   installed tenant A's pack with no error, and B's first define was numbered version 2. Fix: fold
   through `ReadTenantStream`; scope every claim with `eventlog.AppendClaim`; add a cross-tenant
   test per package and a shared test that fails for any new tenant-blind fold.
3. **[F-2] Permanent pack claims.** Install uses `"packs.install\x00"+name+"\x00"+version`, so
   reinstall after retire fails forever with `unique key conflict` (same throwaway test). Claims
   must be per lifecycle transition, not per name and version.
4. **[F-10] Seeded AI recorded as a real vendor.** `cmd/intraktible-seed/provider.go:46` names
   the scripted provider `anthropic`; the shipped seed has 43 `provider: anthropic` records and 82
   `claude-*` model fields with `len/4` token counts. Live demo runs are prefixed `simulated-`
   (`web/src/lib/backend/ai-sim.ts:222`); the seed is not, and `DemoBanner.svelte` does not mention
   simulated AI. Fix the provider name and model names, regenerate with `make demo-seed`, label
   the banner.
5. **[F-13] Canned UI bodies.** `web/src/routes/providers/+page.svelte:101,112,113` sends a fixed
   approval reason, an empty configuration, and a preset test result;
   `web/src/routes/packs/+page.svelte:63` sends `content: { graph: '...' }`. Until E10 rebuilds
   these pages, they must collect real input or not offer the action.
6. **[F-12] Invented cost.** `modeling/service/worker.go:41` multiplies compute units by
   `0.000001`. Remove the rate; report compute units, and a cost only from an operator-supplied
   price.
7. **[F-17] AGPL source offer.** No `/source` endpoint or UI link exists in the served
   application; only the demo banner links the repository. `/version` already knows the build
   revision.
8. **[F-18] npm licenses are not gated.** Only `make licenses` (`go-licenses`) runs. Adding a
   checker is a new dev dependency — announce it first.
9. **[F-19] Docs site links.** `web/scripts/build-docs.mjs` rewrites every relative `.md` link to
   `<name>.html`, so links to unpublished files break on the published site, and a missing page is
   skipped with a warning. Rewrite unpublished targets to the repository URL; fail on a missing
   page.
10. **[F-16] Six image pins have drifted.** The scheduled `image-pins` run has failed daily since
    at least 2026-12-26 with `DRIFT` for `buildkit:buildx-stable-1` (`release.yml`,
    `scripts/check-container-publication.sh`), `golang:1.27.4-bookworm` and
    `node:22-bookworm-slim` (`Dockerfile`), `postgres:16` (`ci.yml`), `postgres:17-alpine` (both
    compose files), and `postgres:17.12-alpine` (`scripts/test-shauth-sso.sh`). The check works as
    designed; the fix is to bump the digests as `docs/CONVENTIONS.md` describes. That is a
    container-image change — announce it before making it.
11. **Erasure routes are missing from OpenAPI.** `/v1/erasure/*` is allowlisted out in
    `platform/openapi/drift_test.go`. Document the routes and drop the allowlist entry.

### E10 — the ecosystem made real

12. **[F-5, F-6] Providers govern nothing.** Nothing in `context-layer/` or `decision-engine/`
    reads provider state. The conformance test is one `tester.Fetch(ctx, id, connector, {})` that
    passes on any valid JSON (`providers/service/service.go:163`) and marks all three environments
    tested (`providers/command/command.go:108`). Health counts only `context.connector_fetched`,
    emitted only after a successful manual fetch (`context-layer/service/service.go:566`); failures
    return 502 and record nothing, and Connect-node traffic is not counted. Decided: providers
    become the governance and environment layer of connectors.
13. **[F-3] Packs install nothing.** `packs/command/command.go:151` `Install` only appends
    `packs.installed`; no consumer exists outside `packs/`. The signature check is "non-empty"
    (`packs/domain/domain.go:98`). Decided: build on the governed canonical import
    (`decision-engine/authoring/command.go`, `ImportCanonicalFlow`), with Ed25519 verification
    against operator-configured publisher keys.
14. **[F-4] Comms has no sender.** `comms/service/service.go:100` stores caller-authored
    `DeliveryEvidence`. 670 lines, no tests, SDK, CLI, or UI. Decided: delete `comms/` and extend
    `decision-engine/notify`, which already does recorded webhook delivery.
15. **[F-7] Unread evidence-source field.** `case-manager/domain/enterprise.go:116-149`
    (`EvidenceSource`, `EvidenceRequirement.Source`) is never validated, enforced, projected, or
    shown.
16. **[F-15] Connectors have no environment.** Sandbox and production decisions call the same
    endpoint with the same credentials. Closed by item 12's design.

### E11 — tenancy that governs access

17. **[F-8] Tenant lifecycle changes no access.** Nothing outside `tenancy/` reads tenancy state.
    `apiKeys.Create` is used only when an organization is created
    (`tenancy/service/service.go:113`).
18. **[F-9] Unenforced fields.** Only `max_workspaces` is enforced
    (`tenancy/command/command.go:463`). Decided: remove residency, plan, spend, feature flags, and
    retention days; build meters for the decision and artifact quotas.
19. **[F-11] No trust anchor for external artifacts.** `modeling/domain/registry.go:149` verifies
    Ed25519 against the public key in the same request, never fetches the bytes it hashes, and
    takes vulnerability counts from the caller.
20. **[F-15] API-key scope has no `staging`** (`platform/auth/auth.go:55`).

### E12 — one of each

21. **[F-14] Concepts modelled twice.** Flow AI nodes call the original agent registry
    (`decision-engine/domain/nodeconfig.go:86`) while release review, campaigns, circuits, and
    budgets live in `agent-manager/governance`. Four ways create a servable model
    (`POST /v1/models`, `POST /v1/models/train`, modeling training jobs, external artifacts); only
    the last two carry lineage. The deployment-level challenger
    (`decision-engine/command/decide.go:2646`) coexists with governed experiments. The UI has 21
    flat navigation entries.

---

## CONFIRMED-OK (do not re-investigate)

- **Keyword sweep is clean.** No stub, fake, mock, or placeholder in non-test Go or web code is
  presented as real. `mock_bureau` is labelled; the `platform/ai` Stub is opt-in through
  `INTRAKTIBLE_AI_STUB` and never substituted silently; the Fake KMS is test-only.
- **Verified real on 2026-12-30:** the HTTP, GraphQL, SQL, Plaid, Stripe, bureau-shaped, sanctions,
  and extension connectors; connector retry and circuit breaking
  (`context-layer/connectors/resilience.go`); AWS and GCP KMS; operator-supplied AI pricing
  (`agent-manager/agents/cost.go`); the leader-elected scheduler (`platform/scheduler/loop.go`);
  `backup` / `restore`; `/capacity`; compliance registers; governed canonical import.
- **The expression and model engines are real.** expr-lang is a compiled VM; Predict implements
  logistic, GBM, expression, and egress-guarded external models; the decision table has five hit
  policies plus aggregation.
- **Documented `/v1` endpoints exist** (checked in an earlier round against both the
  `mux.HandleFunc` and the table-style registrations — miss the second and you get false
  positives). Existing is not the same as acting: see the queue.
- **Store keys are tenant-prefixed and projections isolate tenants** (earlier review). The command
  folds in item 2 are the exception.
- **The split profile works across processes.** An entity written on one module's container
  appears in another's audit read through the shared SQLite log.
- **Append throughput is measured on Linux** (docs/PERFORMANCE.md). Do not re-measure on Docker for
  macOS and call the result a regression — that path's fsync dominates.
- **NATS has no equivalent of the Postgres commit-order inversion.** JetStream assigns the sequence
  at publish-ack and delivers in stream order.
- **Projections are single-writer across replicas** through a `GetForUpdate` lock on the checkpoint
  row (`platform/projection/projection.go`).
- **Scheduler replicas are safe.** Sweeps are leader-elected by event-log claims; the Helm chart
  runs two.
- **No shipped production path uses `--log=file`.** The production compose file, the Helm chart,
  and the ECS module use `--log=postgres`.
- **The swallowed-error sweep is complete** across Go and `web/src/`. The connector retry loop and
  the multi-key decrypt in `platform/secretbox` fail loudly when every attempt is exhausted.
- **`api.ts` normalizations are not fallbacks.** `normalizeFlow`'s `f.versions ?? []` absorbs Go
  `omitempty` on a 200; `res.json().catch(() => ({}))` in `errorOrStatus` parses an error body on a
  path that then throws.
- **The UI is wired to the real `/v1` API**; `mock` under `web/src/routes/` refers to the wasm
  demo's fetch bridge.
- **The `shauth-sso` CI job passes with the browser gate in place.**
