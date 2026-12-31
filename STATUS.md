<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# STATUS — where the work stands right now

**Read this first** after any compaction or new session, then `DO_NEXT.md`.
Keep it to one screen: the task, the standing rules, and the facts a new session
needs. History belongs in `WHAT_WE_DID.md`, plans in `PLAN.md`.

## Task

**Correct what E7 and E8 overstated, then converge the duplicated concepts.**

A code audit of `main` at `d558775` (2026-12-30) found that the E8 verticals
(provider lifecycle, solution packs, communication channels, regulatory
boundaries) and the E7 tenancy control plane record lifecycle events without the
behaviour the events describe, and that the packs, providers, and comms command
folds ignore the tenant. A product study then found several concepts modelled
twice. The corrective program is four serialized tranches, E9–E12, specified in
`PLAN.md` §8b.9a. The owner delegated the build-or-cut choices; they are
recorded there as decided.

**State:** E9, E10, and E11 are delivered: PR #193 (`8ed0804`), PR #194
(`b2aa8bf`), and PR #195 (squash-merged 2026-12-31 as `ae43669`). Providers
govern connectors, packs install through governed authoring, one delivery
subsystem sends, tenancy governs access and background work, quotas are
metered, external model artifacts have a trust anchor, a case evidence link
names a record that exists, and SCIM deprovisioning ends memberships.

In flight is PR #196 from `toolchain-oxlint-typescript-7` (cut from
`ae43669`): the web lint is oxlint instead of ESLint, TypeScript is 7.1, and
the browser tests are type-checked. Its CI is green; the owner merges.

E12, the last corrective tranche, is built on `e12-one-of-each` (stacked on the
toolchain branch, pushed, no PR while #196 is open) and its exit evidence is
met: an AI node outside the sandbox runs a reviewed release, a model needs
lineage to be approved, a deployment carries no challenger, what still runs on
the retired paths is listed for its owner, the header is grouped by job, and
the flow page and API client are split. **Next:** when #196 merges, rebase the
branch onto `origin/main` and open its PR.

## Standing rules (user-issued, non-negotiable)

1. **Serialized large PRs.** Each tranche is one large vertical PR. Never keep
   more than one PR open; merge, fetch and reconcile `origin/main`, then cut the
   next branch. Do not fragment a tranche into anemic PRs.
2. **No fallbacks.** No `catch{}`, log-and-continue, degraded mode, or backup
   path. A branch that only runs when something is already broken is banned —
   fail loudly and early. Not fallbacks: network retries, explicit configured
   defaults, normalizing a documented `omitempty` shape on a 2xx.
3. **Fix everything found**, even if it looks unrelated. Follow fix cascades to
   the bottom. Flag suspected-deliberate changes in the PR body after fixing,
   never instead of fixing.
4. **Boy scout rule.** Every file opened gets left better. Not a licence for
   style churn or renames.
5. **Don't fake it, make it real.** A stub becomes a real implementation or an
   explicit loud error. Never a nicer-looking stub.
6. **No subagents, no workflows.**
7. **Three-day dependency cooldown.** No dependency is adopted until it has been
   public for 72 hours, "overridable manually for high / critical security
   issues" — `make cooldown`, `.dependency-cooldown.json`
   (`docs/CONVENTIONS.md`). Licenses are fixed as needed in the same change.

## What is real, and what is not

Verified by reading and running code, not by reading these documents.

**Real.** The event-sourced core (file WAL, SQLite, Postgres, NATS) with replay
and log-based rollback; decision execution with durable effects and idempotency;
governed flow authoring, changesets, four-eyes deployment; stable-cohort
experiments, corrected outcomes, population jobs; the Case Manager; context
entities, events, features, and connectors (HTTP, GraphQL, SQL, Plaid, Stripe,
bureau-shaped POST, in-process sanctions screening, extension); the modeling
pipeline (schemas, snapshots, training jobs, evaluation); agent runtime and
governed releases; OIDC and SAML SSO, SCIM, RBAC, at-rest encryption,
crypto-shred erasure; the leader-elected scheduler; backup and restore; the
wasm demo, which runs the real backend. The frontend calls the real `/v1` API
on every page.

**Not real.** Nothing known. Convergence (E12, `BUGS.md` F-14) is built on its
branch and not yet on `main`.

**Not re-audited on 2026-12-30:** the internals of the decision engine, Case
Manager, and agent governance. Earlier rounds covered them and nothing read
since contradicts those rounds.

## Environment facts

- Go 1.27.5 (`go.mod`); Node 22.17 or newer for the UI (CI pins Node 26.15.1;
  the build image uses Node 26). `make terraform-check` needs Terraform 1.17.3. Web dependencies are not installed in this checkout by default;
  run `npm ci` in `web/` before any web gate.
- `make cooldown` calls the GitHub API; anonymous use is limited to 60 calls an
  hour, so set `GITHUB_TOKEN` when running it repeatedly.
- CI pulls its images anonymously from ECR Public; a run occasionally fails at
  "Initialize containers" with `toomanyrequests`. Re-run the job.
- The `web` CI job has no generated demo assets (`web/static` is absent in a
  fresh checkout): anything typed against them must be checked that way.
- `GET /source` is the AGPL source offer; an operator running a modified build
  sets `INTRAKTIBLE_SOURCE_URL`.
- Pre-commit hooks are not installed in this checkout: run the gates by hand.
- `npm run lint` is oxlint (PR #196), which reads only the
  `<script>` block of a component; template rules are a Vitest test
  (`web/src/lib/components.test.ts`). `svelte-check` calls its TypeScript 7
  mode experimental, and under it a SvelteKit route file (`+layout.ts`) needs
  its `load` annotated by hand.
- A key is minted only for a member. Tests and scripts that need a second
  actor grant the membership first (`web/e2e/actor.ts`, the seeder's
  `keyActions`); the dev key is the deployment's operator and needs none.
- Local Docker for macOS distorts fsync-bound measurements; throughput numbers
  in `docs/PERFORMANCE.md` are from Linux.
