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

**When #196 merges:** add its line to `WHAT_WE_DID.md`, `git fetch`, rebase `e12-one-of-each`
onto `origin/main` (`git rebase --onto origin/main e8ae575 e12-one-of-each`), push it, and open the
E12 PR. E12's exit evidence is met on the branch; what remains is its CI and the merge.

### Carried over

1. **Deployed image.** An earlier queue entry asked to publish and deploy the image built from
   PR #192 (merged as `d558775`) and to re-run the Shauth browser, observation, and global-logout
   gate against it. Whether that happened is not recorded here — confirm with the owner.
2. **CI image pulls are anonymous.** ECR Public rate-limits the shared runner addresses now and
   then (`toomanyrequests: Data limit exceeded`), which fails a job before its tests run.
   Authenticating the pulls or choosing another mirror would stop it; not decided.

### E12 — one of each

On branch `e12-one-of-each`, stacked on the toolchain branch and pushed without a PR (one open PR
at a time). Spec and exit evidence: PLAN §8b.9a E12. All six parts are built; delete this section
and add the `WHAT_WE_DID.md` line when the PR merges.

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
3. **[F-14] Agents — built; CONFIRMED-OK.** An AI node names exactly one of `template` (governed)
   or `agent` (registry draft). A template node is answered by the release deployed in the
   decision's environment (`decision-engine/command/decide.go` `prepareEffect`,
   `agent-manager/governance/node.go` `NodeRunner`), admitted against the deployment, incidents,
   circuit, and period budget, and recorded as `agents.node_run_*`. A flow version goes live
   outside the sandbox only on templates with an active release there
   (`decision-engine/command/agent_gate.go` `RequireGovernedAgents`: deploy, request, approval,
   promotion, schedule, shadow, experiment arm); a version already live keeps its pinned registry
   agent and can be rolled back to. A draft is released with `POST /v1/agents/{name}/release`
   (`agent-manager/command/release.go`), which carries its cases into a governed suite; draft
   checks and campaigns share one grader (`governance.Grade`). The seed's seven flow agents go
   through that path. Evidence: `server/agent_node_test.go`, `server/agent_release_test.go`,
   `agent-manager/governance/node_test.go`, `decision-engine/ai_decide_test.go`,
   `web/e2e/agent-node.spec.ts`. Found on the way and fixed: the recovery scan judged a
   decision's lease against the time it reached the decision, not the time it read the log, so a
   healthy decision that finished mid-scan was claimed and abandoned
   (`TestRecoveryJudgesALeaseAgainstTheTimeItReadTheLog`).
4. **Migration list — done on the branch.** `GET /v1/legacy-dependencies`
   (`decision-engine/legacy/legacy.go`) lists each deployment split, each live AI node on a
   registry draft (live, challenger, shadow, or experiment arm), and each model approved or
   pending without lineage, with its owner, what keeps working, what will be refused, and the
   step. The Retired paths page (`web/src/routes/legacy/`, under Govern) shows it grouped by
   path; the Go and TypeScript SDKs and `intraktible legacy` return it. Evidence:
   `TestEveryDependencyOnARetiredPathIsListedUntilItsStepIsTaken`
   (`decision-engine/legacy_e2e_test.go`), `web/src/lib/legacy.test.ts`, `web/e2e/legacy.spec.ts`.
   The browser test reads the real, empty list and then shows the page a stubbed answer with one
   entry of each kind: nothing can be put on a retired path through the API any more, so the
   native harness cannot plant one.
5. **Surface — done on the branch.** The header groups a persona's destinations by job
   (`navGroupsFor` in `web/src/lib/persona.ts`, `web/src/lib/NavMenu.svelte`, a native popover);
   Models is one entry with Registry, Modeling, and Model risk as sections
   (`web/src/lib/ModelSections.svelte`). `hello` runs only when named (`enabled` in
   `server/server.go`, `server/modules_test.go`); its orphan page and client calls are gone.
   `web/src/lib/api.ts` only re-exports; the calls are one module per job under
   `web/src/lib/api/` with the same 653 exported names. The flow page went from 7,145 lines to
   3,947: `MonitorPanel`, `TestBench`, `DeployPanel`, `NodeConfig`, and `CopilotPanel` sit beside
   it, stay mounted while hidden, and share `shared.ts`. Evidence: `web/e2e/navigation.spec.ts`
   (one journey per persona in at most two steps), `web/src/lib/persona.test.ts`,
   `web/src/lib/api-first.test.ts`, and the unchanged flow-builder specs.
   Left in the page by choice: the canvas, the draft and review queue, the test run, and
   export/import, which all read and write the graph being edited.
6. **Product statement — done on the branch.** `README.md` and PLAN §1 state a governed decision
   platform with a lending compliance vertical; §1 names core contexts, ecosystem contexts, the
   vertical, and scaffolding.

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
