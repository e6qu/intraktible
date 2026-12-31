<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# DO_NEXT — the live work queue

Ordered. Work top-down. When an item is done, add its line to `WHAT_WE_DID.md` and delete it here.
Each entry carries the evidence needed to act on it cold; the one-line register with severities is
[BUGS.md](BUGS.md) (IDs in brackets), and the plan with exit evidence is [PLAN.md](PLAN.md) §8b.9a.

`CONFIRMED-OK` entries at the bottom record questions that were investigated and are settled.

---

## Queue

The defects below were read from `main` at `d558775` on 2026-12-30; E9 (PR #193, `8ed0804`), E10
(PR #194, `b2aa8bf`), and E11 (PR #195, `ae43669`) have since closed their share. The build-or-cut
choices were delegated by the owner and are recorded as decided in PLAN §8b.9a — do not reopen
them.

**In flight:** PR #196 (branch `toolchain-oxlint-typescript-7`, cut from `ae43669`): the web lint
moves from ESLint to oxlint and TypeScript goes to 7. Watch its CI; the owner merges.

**When #196 merges:** add its line to `WHAT_WE_DID.md`, `git fetch`, and cut the E12 branch from
`origin/main`.

### Carried over

1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.
2. **CI image pulls are anonymous.** ECR Public rate-limits the shared runner addresses now and
   then (`toomanyrequests: Data limit exceeded`), which fails a job before its tests run.
   Authenticating the pulls or choosing another mirror would stop it; not decided.

### E12 — one of each

On branch `e12-one-of-each`, stacked on the toolchain branch and pushed without a PR. Spec and exit
evidence: PLAN §8b.9a E12. Parts, in order:

1. **Traffic splitting — done on the branch.** `domain.DeployVersion` and the deploy HTTP body
   carry no challenger (a body that sends one is a 400); `ApproveDeployment` refuses a pending
   request that has one (`command.ErrChallengerRetired`); a split already in the log keeps routing
   until its environment is next deployed and the flow page says so (`web/src/lib/deployments.ts`).
   The seed's three splits are governed experiments. Evidence:
   `TestALegacySplitServesUntilTheNextDeploymentAndIsNeverApprovedAgain`
   (`decision-engine/deploy_test.go`), `TestDecisionsVariantFilterSeparatesArms`. Tests plant
   pre-change history with `flowtest.LegacySplit` and `testutil.API.Append`.
2. **Model intake — done on the branch.** `RequestModelApproval` and `decideModelApproval`
   (`decision-engine/command/command.go`) refuse a version with no lineage
   (`command.ErrModelWithoutLineage`): one posted to `POST /v1/models` or fitted by
   `POST /v1/models/train` serves the sandbox only. Lineage is a governed training job or a
   registered artifact: `POST /v1/modeling/artifacts/{artifact_id}/model`
   (`modeling/service/artifact_content.go` `DefineModelFromArtifact`) fetches an
   `intraktible-model-spec` artifact's bytes, checks them against the registered hash, and defines
   the model with the artifact as its `source`; the artifact's stage then gates validation and
   approval. A version approved earlier keeps serving until redefined; a request left pending is
   refused and can be rejected. The seed publishes its seven hand-written models through a
   scripted build pipeline (`cmd/intraktible-seed/artifacts.go`, `server.Config.ArtifactFetcher`).
   Evidence: `TestOnlyAModelWithLineageServesOutsideTheSandbox` (`server/model_intake_test.go`),
   `TestAHandAuthoredModelServesTheSandboxOnly`,
   `TestAModelApprovedBeforeLineageWasRequiredServesUntilItIsRedefined`
   (`decision-engine/command/model_governance_test.go`), `web/e2e/models.spec.ts`,
   `web/e2e-demo/modeling.spec.ts`. Not covered in a browser against the native backend:
   defining a model from an artifact needs a trusted publisher and a reachable https host, which
   that harness has not got; the wasm demo covers the result and the Go test covers the path.
3. **[F-14] Agents — designed, build in progress.** Today an AI node names a registry agent and
   a pinned version (`decision-engine/domain/nodeconfig.go` `aiConfig`), and the decide path runs
   it in any environment (`decision-engine/command/decide.go` `EffectAI`). Review, evaluation
   campaigns, circuit breakers, and budgets exist only on templates, releases, and deployments
   (`agent-manager/governance`), which only case assists use. **Chosen design:**
   - `aiConfig` gains `template`; a node names exactly one of `agent` (registry) or `template`
     (governed). A template node runs whichever release is active in the decision's environment.
   - A flow version going live outside the sandbox (direct deploy, approval, promotion, schedule,
     experiment start, shadow) is refused while an AI node names a registry agent, and while a
     template node has no active deployment there. A version already live keeps serving; rollback
     to a version that was live stays possible.
   - Governance gets a node runner: admit against the active deployment (approved release, no
     open critical incident, circuit closed, period budget), record a reservation, call the
     provider with the release's instructions, model, output contract, and automatic tools,
     enforce the invocation budget, and record the outcome so budgets and the circuit breaker
     count node runs. A release that needs a human gate, citations, a remote agent, or a
     human-approved tool cannot back a node and is refused with that reason.
   - The registry's own eval sets (`agent-manager/eval`) fold into governance suites.
   - The seed's seven AI-node agents become templates with reviewed releases deployed where
     their flows run.
4. **Migration list — not started.** One list per module of what the stricter rules will stop at
   the next publish, deployment, or approval, with the step for each: flows still serving a split
   (data already on `FlowView.Deployments`), flows whose AI nodes name a registry agent, models
   approved without lineage.
5. **Surface — not started.** Navigation grouped by job (21 flat entries today); one entry point
   for Models, Modeling, and Model risk; `hello` out of the default module set; the flow page
   (7,000 lines) and `web/src/lib/api.ts` (8,700 lines) split along the same seams.
6. **Product statement — not started.** `README.md` and PLAN §1 still say "MVPs of four
   components".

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
