<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# DO_NEXT — the live work queue

Ordered. Work top-down. When an item is done, add its line to `WHAT_WE_DID.md` and delete it here.
Each entry carries the evidence needed to act on it cold; the one-line register with severities is
[BUGS.md](BUGS.md) (IDs in brackets), and the plan with exit evidence is [PLAN.md](PLAN.md) §8b.9a.

`CONFIRMED-OK` entries at the bottom record questions that were investigated and are settled.

---

## Queue

The corrective program (PLAN §8b.9a, E9–E12) and E13 (§8b.9b, PR #198) are complete.

**In flight:** tranche E14, read models that stay true, on branch `e14-read-models-stay-true`
(cut from `22dcd74`). Spec and exit evidence: PLAN §8b.9c.

### E14 — read models that stay true

1. **Progress for each projector, owned by a build** [F-22, F-23]. `platform/projection/projection.go`
   keeps one checkpoint (`_projection/applied_head`) for all projectors: `bootstrapDurable` resumes
   from it without looking at which projectors exist, and `applyContiguous` skips any event at or
   below it. Replace it with one locked document of per-projector progress and build; rebuild a
   projector recorded under another build or not at all; stop a live process whose projector
   another build owns, and report it on `/readyz` (`server/server.go`, the `GET /readyz` handler);
   replace the old checkpoint with a document the previous runtime cannot decode. The build is
   the digest of `os.Executable()`.
2. **A projector touches only its own collections.** Wrap the store given to `Apply`; refuse two
   projectors with one collection or one name in `projection.New`.
3. **SQLite takes the write lock at `Begin`** [F-24]. `platform/store/sqlite.go` opens deferred
   transactions and relies on `wmu`; add `_txlock=immediate` to the DSN.
4. **A test with two real processes.** Build the binary (as `cmd/intraktible/backup_test.go`
   does), run two `serve` processes with different `--modules` on one SQLite log and store, and
   read from each what the other recorded.
5. **Docs.** `README.md` says projections always rebuild on boot; `docs/DEPLOY.md` needs what an
   upgrade, a rollback, and a rolling deploy do; `docs/DR.md`, `docs/GAPS.md` (scale), and
   `docs/CONVENTIONS.md` (the projection store contract).

### Carried over

1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.
2. **CI image pulls are anonymous.** ECR Public rate-limits the shared runner addresses now and
   then (`toomanyrequests: Data limit exceeded`), which fails a job before its tests run.
   Authenticating the pulls or choosing another mirror would stop it; not decided.
3. **Left open by E13,** none started, none scheduled: the sandbox quick fit
   (`POST /v1/models/train`) is logistic-only; no alert is sent on an input's stability index,
   only on the prediction index (`decision-engine/models/scheduler.go`).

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
- **Append throughput is measured on Linux** (docs/PERFORMANCE.md). Do not re-measure on Docker for
  macOS and call the result a regression — that path's fsync dominates.
- **NATS has no equivalent of the Postgres commit-order inversion.** JetStream assigns the sequence
  at publish-ack and delivers in stream order.
- **Projections are single-writer across replicas of one projector set on Postgres** through a
  `GetForUpdate` lock on the checkpoint row (`platform/projection/projection.go`). Not across
  processes on SQLite, and not across different projector sets: see the queue.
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
