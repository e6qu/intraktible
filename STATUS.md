<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# STATUS — where the work stands right now

**Read this first** after any compaction or new session, then `DO_NEXT.md`.
Keep it to one screen: the task, the standing rules, and the facts a new session
needs. History belongs in `WHAT_WE_DID.md`, plans in `PLAN.md`.

## Task

**Make read models stay true across upgrades and split processes (tranche E14,
PLAN §8b.9c).**

E13 (credit modeling depth, PR #198, `22dcd74`) is delivered. Its one platform
follow-up led here: a durable projection store resumed from a single checkpoint,
so a projector a release added or changed served stale or empty read models, and
processes split by `--modules` skipped each other's events. Every shipped
production path runs a durable store. Those three defects (BUGS F-22 to F-24)
are fixed, and so are three more that running the result on a real Postgres and
as real processes showed (F-25 to F-27): the Postgres store refused keys and
documents the other stores hold, `serve` answered no probe while it rebuilt,
and a SQLite writer gave up on another process after five seconds.

The owner left the choice of next work to the builder, twice now; this was
chosen over new capability because it is the store production reads from. No
new dependency.

**State:** branch `e14-read-models-stay-true`, cut from `22dcd74`, PR #199.
Built; exit evidence met (PLAN §8b.9c). Nothing is scheduled after it.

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

**Not real.** Nothing known. Stated limits are in `docs/GAPS.md`.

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
- `npm run lint` is oxlint, which reads only the
  `<script>` block of a component; template rules are a Vitest test
  (`web/src/lib/components.test.ts`). `svelte-check` calls its TypeScript 7
  mode experimental, and under it a SvelteKit route file (`+layout.ts`) needs
  its `load` annotated by hand.
- A key is minted only for a member. Tests and scripts that need a second
  actor grant the membership first (`web/e2e/actor.ts`, the seeder's
  `keyActions`); the dev key is the deployment's operator and needs none.
- `web/static/demo-seed.json` is generated and ignored by git: `make demo-seed`
  writes it, and the demo Playwright server regenerates it.
- A durable projection store rebuilds every read model at the first start of a
  different build of the program, and a test binary is a build: a test on a
  database that outlives it starts as a build of its own
  (`Runtime.AsBuild`), and a test that runs a whole server on Postgres does it
  in a schema of its own (`server/postgres_test.go`), because other packages'
  tests share the database.
- No test ran the product on Postgres end to end before E14, which is how the
  store refused consent for so long. `INTRAKTIBLE_TEST_POSTGRES` runs those
  tests locally; CI's `postgres` job sets it.
- A stability index (PSI) is only evidence past `psi_noise`; tests of drift or
  alerts need about five observations a group on each side.
- Local Docker for macOS distorts fsync-bound measurements; throughput numbers
  in `docs/PERFORMANCE.md` are from Linux.
