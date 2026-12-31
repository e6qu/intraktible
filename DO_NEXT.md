<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# DO_NEXT — the live work queue

Ordered. Work top-down. When an item is done, add its line to `WHAT_WE_DID.md` and delete it here.
Each entry carries the evidence needed to act on it cold; the one-line register with severities is
[BUGS.md](BUGS.md) (IDs in brackets), and the plan with exit evidence is [PLAN.md](PLAN.md) §8b.9a.

`CONFIRMED-OK` entries at the bottom record questions that were investigated and are settled.

---

## Queue

The defects below were read from `main` at `d558775` on 2026-12-30; E9 (PR #193, `8ed0804`) has
since closed its share. The build-or-cut choices were delegated by the owner and are recorded as
decided in PLAN §8b.9a — do not reopen them.

**In flight:** branch `e10-ecosystem-made-real`, cut from `8ed0804`. No PR yet; E10 is one PR.

### Carried over

1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.
2. **TypeScript 7 is held at 6.0.x.** `typescript-eslint` 8.77 accepts `<6.1.0` only. Move when
   it supports 7; nothing else in `web/` is behind (`npm outdated` lists only this).
3. **CI image pulls are anonymous.** ECR Public rate-limits the shared runner addresses now and
   then (`toomanyrequests: Data limit exceeded`), which fails a job before its tests run.
   Authenticating the pulls or choosing another mirror would stop it; not decided.

### E10 — the ecosystem made real

12. **[F-5, F-6, F-15] Providers govern connectors — done on the branch, not yet merged.**
    `providers/gateway` is the one fetch path (Connect node, agent tool, manual fetch, conformance
    test). Evidence: `cmd/intraktible/integration_test.go`
    `TestAProviderGovernsAProductionDecisionsConnectNode`, `providers/service/service_test.go`,
    `web/e2e/providers.spec.ts`. The extension contract is published (`docs/EXTENSIONS.md`,
    `intraktible extension contract|conformance`). Remaining for F-15: the API-key `staging` scope
    is E11 (item 20).
13. **[F-3] Packs install for real — done on the branch, not merged.** A pack is a versioned
    bundle of canonical flow sources (`packs/domain`): first party (embedded, `packs/catalog`) or
    published (Ed25519 over the canonical manifest, verified against
    `INTRAKTIBLE_PACK_PUBLISHER_KEYS`). Install, upgrade, and rollback run each flow through
    `authoring.ImportCanonicalFlow` and open a submitted changeset (`packs/command`); nothing is
    published by the installer. The template gallery is gone; its flows are first-party packs.
    Evidence: `packs/command/command_test.go` (the reference pack installs into an empty
    workspace and its flow decides after independent review; untrusted, forged, and tampered
    documents are refused; a withdrawn key stops an install; upgrade plan with workspace drift;
    dependencies; a failed install resumes), `packs/service/service_e2e_test.go`,
    `web/e2e/packs.spec.ts` (signs with the CLI), `web/e2e-demo/journeys.spec.ts`.
14. **[F-4] Comms had no sender — done on the branch, not merged.** `comms/` and `/v1/comms/*`
    are deleted. `decision-engine/notify` is the one sender: channels (name, pause, resume,
    retire, receipt key, attempt bound) and a durable delivery outbox (`delivery.go`) used by
    fair lending's `channel` issue method. Evidence: `decision-engine/notify/delivery_test.go`
    (lost worker, retry bound, pause/retire, signed receipt, tenant scope),
    `fairlending/delivery_e2e_test.go`, `web/e2e/deliveries.spec.ts`.
15. **[F-7] Evidence-source field removed — done on the branch, not merged.** Enforcing it
    needs provenance the case handler cannot derive: `LinkEvidence` takes the linked record's
    kind and id from the caller and holds only the log. The field and enum are deleted; a case
    type that sends `source` is refused as an unknown field
    (`case-manager/service/service_e2e_test.go`). Requirement **kinds** stay enforced at link
    time and at disposition. What it exposed is item 21 (E11).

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
21. **[F-21] A case evidence link is not checked against the record it names.**
    `case-manager/command/operations.go:145` (`LinkEvidence`) accepts any `subject_id` for a
    decision, entity, agent run, connector, case, or alert, and a required evidence requirement
    is then satisfied by it. Fix: resolve the subject in the caller's tenant before appending
    (the case handler has no store today; decide how a `--modules=case-manager` process
    resolves another module's records — the shared log is the only thing guaranteed).

### E12 — one of each

22. **[F-14] Concepts modelled twice.** Flow AI nodes call the original agent registry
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
- **Verified real on 2026-12-30:** the HTTP, GraphQL, SQL, Plaid, Stripe, bureau-shaped, and sanctions
  connectors (the extension connector was real but untested and retried nothing; it now enforces
  the published contract, `docs/EXTENSIONS.md`); connector retry and circuit breaking
  (`context-layer/connectors/resilience.go`); AWS and GCP KMS; operator-supplied AI pricing
  (`agent-manager/agents/cost.go`); the leader-elected scheduler (`platform/scheduler/loop.go`);
  `backup` / `restore`; `/capacity`; compliance registers; governed canonical import.
- **The expression and model engines are real.** expr-lang is a compiled VM; Predict implements
  logistic, GBM, expression, and egress-guarded external models; the decision table has five hit
  policies plus aggregation.
- **Documented `/v1` endpoints exist** (checked in an earlier round against both the
  `mux.HandleFunc` and the table-style registrations — miss the second and you get false
  positives). Existing is not the same as acting: see the queue.
- **Store keys are tenant-prefixed and projections isolate tenants** (earlier review). The packs,
  providers, and comms command folds were the exception and now read through `ReadTenantStream`;
  `platform/eventlog/command_scope_test.go` fails for any command function that reads the log
  across tenants without filtering. The case-manager folds use `Read(ctx, 0)` and filter on org
  and workspace — correct, if slow.
- **The web stack is current as of 2026-12-30:** SvelteKit 3, Svelte 5 declaration tags, ESLint
  10, Vitest 5, `@xyflow/svelte` 2, Node 26 in CI and the build image. All web gates and the
  native, embedded, and wasm-demo Playwright suites passed after the migration.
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
