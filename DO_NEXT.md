<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# DO_NEXT — the live work queue

Ordered. Work top-down. When an item is done, add its line to `WHAT_WE_DID.md` and delete it here.
Each entry carries the evidence needed to act on it cold; the one-line register with severities is
[BUGS.md](BUGS.md) (IDs in brackets), and the plan with exit evidence is [PLAN.md](PLAN.md) §8b.9a.

`CONFIRMED-OK` entries at the bottom record questions that were investigated and are settled.

---

## Queue

The defects below were read from `main` at `d558775` on 2026-12-30; E9 (PR #193, `8ed0804`) and
E10 (PR #194, `b2aa8bf`) have since closed their share. The build-or-cut choices were delegated by
the owner and are recorded as decided in PLAN §8b.9a — do not reopen them.

**In flight:** E11 is PR #195 (branch `e11-tenancy-governs-access`, rebased onto `b2aa8bf`). Watch
its CI; the owner merges. Stacked on it, pushed without a PR (one open PR at a time), is
`toolchain-oxlint-typescript-7`: the web lint moves from ESLint to oxlint and TypeScript goes to 7.

**When #195 merges:** add its line to `WHAT_WE_DID.md`, delete the E11 entries below, mark PLAN
§8b.9a E11 delivered with the PR and commit, drop "not yet merged" from the E11 paragraph in
`BUGS.md`, `git fetch`, rebase `toolchain-oxlint-typescript-7` onto `origin/main`, re-run the web
gates, and open its PR. E12 is cut from `origin/main` after that merges.

### Carried over

1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.
2. **CI image pulls are anonymous.** ECR Public rate-limits the shared runner addresses now and
   then (`toomanyrequests: Data limit exceeded`), which fails a job before its tests run.
   Authenticating the pulls or choosing another mirror would stop it; not decided.

### E11 — tenancy that governs access

Done in PR #195, not merged. How it is built is in PLAN §8b.9a E11.

17. **[F-8] Tenancy governs access.** `tenancy/access.Directory` is the authority;
    `httpx.TenantGate` refuses on every authenticated route and `platform/tenantgate` gates every
    background loop. Evidence: `server/tenancy_test.go`, `server/signon_test.go`,
    `web/e2e/tenancy.spec.ts`, `web/e2e-demo/tenancy.spec.ts`.
18. **[F-9] Quotas are metered or gone.** `tenancy/usage` counts decisions per UTC month and
    artifacts; the unenforced fields are removed and a request carrying one is a 400. Evidence:
    `TestAnExhaustedQuotaRefusesObservablyAndReplaysTheSame`.
19. **[F-11] External artifacts have a trust anchor.** `INTRAKTIBLE_ARTIFACT_TRUSTED_PUBLISHERS`;
    bytes fetched and hashed at every promotion. Evidence: `server/artifact_trust_test.go`,
    `modeling/service/artifact_content_test.go`.
20. **[F-15] `staging` key scope** exists (`platform/auth`).
21. **[F-21] A case evidence link names a record that exists.** `LinkEvidence` resolves the
    subject in the caller's tenant streams of the log. Evidence: `server/case_evidence_test.go`,
    `case-manager/command/evidence_subject_test.go`.

**Flags carried in the E11 PR body** (changes a reviewer could take for accidents):

- Tenancy: the removed configuration fields are now a 400; organization and workspace keys are
  never reused; `main` is deleted last and an organization only after all its workspaces;
  organization administration requires an admin of its `main` workspace.
- Access: effective role is the lower of credential and membership; API-key creation requires an
  entitled member (409) and accepts `workspace`; boot adopts existing tenants, providers, and
  keys, and a pre-upgrade SSO session is refused `membership_missing` until re-login; OIDC and
  SAML provider names share one namespace; `scim.NewService` requires a memberships sink and
  `httpx.RoleAugmenter` returns an error, which fails the sign-on.
- SCIM: deactivate, reactivate, and delete act on memberships across the organization and bypass
  the last-admin rule; a directory-revoked membership is not re-granted by sign-on.
- Background work: loops skip refused tenants; agent-run workers start after projections are
  current; the server refuses to boot an ungated loop. Suspension, revocation, and quota counters
  have a projection-lag window; long-lived streams are checked at connect only.
- Quotas: 429 `quota_exhausted`, including for an idempotent retry of training against an
  exhausted quota.
- Artifacts: no publishers listed means none registers, and a malformed list stops the boot;
  `storage_ref` is `https` only (the `artifact`, `s3`, `gs`, and `azure` schemes are refused);
  `verify` is a real fetch; scan results are labelled unverified.
- Case evidence: `subject_type` must equal `kind`; an `alert` is a monitor that alerted (model
  drift alerts are not linkable); an entity subject is `type/id`; case folds read tenant streams.
- Web: a 403 carrying a tenancy code is no longer rendered as "admins only" but as an
  access-refused screen; both key forms show whether the actor is an entitled member and can grant
  the membership in place; the demo marks a cast member the visitor suspended as "no access"
  instead of failing to boot.
- Tests: every browser test that mints a second actor's key grants the membership first; a flaky
  `TestFeatureVersioningAndCache` was fixed on the way.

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
  across tenants without filtering. The case-manager folds read tenant streams too (E11).
- **The web stack is current as of 2026-12-31:** SvelteKit 3, Svelte 5 declaration tags,
  TypeScript 7.1, oxlint 1.100, Vitest 5, `@xyflow/svelte` 2, Node 26 in CI and the build image.
- **oxlint cannot replace the Svelte template rules, and that is handled.** It reads only a
  component's `<script>` block (no custom parsers as of 1.100). The template rules that apply to
  runes-mode code live in `web/src/lib/components.test.ts`; unused variables in components are
  TypeScript's `noUnusedLocals` through `svelte-check`. Not carried over, by decision: the
  `eslint-plugin-svelte` rules that need its scope analysis (`no-unused-svelte-ignore`,
  `no-dom-manipulating`, `no-store-async`, `require-store-reactive-access`,
  `no-unnecessary-state-wrap`, `prefer-writable-derived`, `no-useless-children-snippet`,
  `no-unused-props`) and the three style-directive rules.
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
