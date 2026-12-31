<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# DO_NEXT — the live work queue

Ordered. Work top-down. When an item is done, add its line to `WHAT_WE_DID.md` and delete it here.
Each entry carries the evidence needed to act on it cold; the one-line register with severities is
[BUGS.md](BUGS.md) (IDs in brackets), and the plan with exit evidence is [PLAN.md](PLAN.md) §8b.9a.

`CONFIRMED-OK` entries at the bottom record questions that were investigated and are settled.

---

## Queue

The corrective program (PLAN §8b.9a, E9–E12) is complete: PRs #193, #194, #195, and #197.

**In flight:** tranche E13, credit modeling depth, on branch `e13-credit-modeling-depth` (cut from
`6c40498`): built, not yet merged. Spec and exit evidence: PLAN §8b.9b. The owner left the choice
of next work to the builder; the reasoning is recorded there.

### Carried over

1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.
2. **CI image pulls are anonymous.** ECR Public rate-limits the shared runner addresses now and
   then (`toomanyrequests: Data limit exceeded`), which fails a job before its tests run.
   Authenticating the pulls or choosing another mirror would stop it; not decided.

### E13 — credit modeling depth

All three parts are built (PLAN §8b.9b lists the evidence and what the build added to the
design). What is left:

1. **Land it.** Open the PR from `e13-credit-modeling-depth`, watch CI, and ask the owner before
   merging (squash, one line). After the merge: add its line to `WHAT_WE_DID.md`, put the PR
   number and commit on the E13 paragraphs of `PLAN.md` and `BUGS.md`, and mark §8b.9b delivered.
2. **Follow-ups the tranche left open**, none started, none scheduled:
   - the sandbox quick fit (`POST /v1/models/train`, `decision-engine/models/train.go`) is
     logistic-only; the governed job is the one that fits trees, calibrates, and scales;
   - no alert is sent on an input's stability index, only on the prediction index
     (`decision-engine/models/scheduler.go`);
   - `platform/projection` resumes a durable store from its checkpoint and never rebuilds for a
     changed projector, so a model baseline captured by an earlier build has no input
     distributions until it is captured again. The drift report says so
     (`has_input_baseline: false`). A projector version that forces a rebuild would remove the
     class of problem; it is a platform change, not a modeling one.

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
- **The API client's normalizations are not fallbacks.** `normalizeFlow`'s `f.versions ?? []` absorbs Go
  `omitempty` on a 200; `res.json().catch(() => ({}))` in `errorOrStatus` parses an error body on a
  path that then throws.
- **The UI is wired to the real `/v1` API**; the wasm demo reaches the same backend through a
  fetch bridge (`web/src/lib/backend/`).
- **The `shauth-sso` CI job passes with the browser gate in place.**
