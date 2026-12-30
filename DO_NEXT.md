<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# DO_NEXT — the live work queue

Ordered. Work top-down. When an item is done, add its line to `WHAT_WE_DID.md` and delete it here.
Each entry carries the evidence needed to act on it cold; the one-line register with severities is
[BUGS.md](BUGS.md) (IDs in brackets), and the plan with exit evidence is [PLAN.md](PLAN.md) §8b.9a.

`CONFIRMED-OK` entries at the bottom record questions that were investigated and are settled.

---

## Queue

Everything below was read from `main` at `d558775` on 2026-12-30. The build-or-cut choices were
delegated by the owner and are recorded as decided in PLAN §8b.9a — do not reopen them.

**In flight:** PR #193 (branch `e9-truth-and-isolation`, opened 2026-12-30). It carries the
documentation rewrite, the dependency update with the 72-hour cooldown and license gates, and
every E9 item. Every gate was run by hand before the push (the list is in `WHAT_WE_DID.md`).
Next: CI green on #193, merge, then E10. It is the one open PR; open nothing else until it lands.

### Before E9

1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.

### E9 — truth and isolation

Implemented on the branch; nothing is queued. Two things are held, not forgotten:

11b. **TypeScript 7 is held at 6.0.x.** `typescript-eslint` 8.77 accepts `<6.1.0` only. Move when
    it supports 7; nothing else in `web/` is behind (`npm outdated` lists only this).
11c. **The real Shauth SSO test was not run** for this branch (`make test-shauth-sso` needs
    `SHAUTH_SOURCE_DIR`). Nothing on the branch touches the OIDC flow beyond dependency updates
    and one shell fix in `scripts/test-shauth-sso.sh`; run it before or right after merging.

### E10 — the ecosystem made real

12. **[F-5, F-6] Providers govern nothing.** Nothing in `context-layer/` or `decision-engine/`
    reads provider state. The conformance test is one `tester.Fetch(ctx, id, connector, {})` that
    passes on any valid JSON (`providers/service/service.go`, `test`) and marks all three
    environments tested (`providers/command/command.go`, `Test`); it no longer accepts a result
    from the caller. Health counts only `context.connector_fetched`,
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
