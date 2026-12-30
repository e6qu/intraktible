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

**State:** documentation only. `PLAN.md`, `DO_NEXT.md`, and every other doc were
corrected and streamlined on 2026-12-30; that work is uncommitted on `main`. No
code is fixed. **Next:** E9 on a fresh branch from `origin/main`.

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

**Not real** (evidence in `DO_NEXT.md`; one-line register in `BUGS.md`):

- Solution packs install nothing; the signature is any non-empty string.
- Communication channels have no sender.
- The provider lifecycle does not affect the connector it names.
- Evidence-source boundaries are one unread field.
- Tenancy suspension, deletion, membership, and all quotas except the workspace
  count change nobody's access.
- The seeded demo history records handcrafted AI output as provider
  `anthropic`.
- External model-artifact "verification" checks a signature against a key from
  the same request; modeling job cost uses an invented rate.

**Not re-audited on 2026-12-30:** the internals of the decision engine, Case
Manager, and agent governance. Earlier rounds covered them and nothing read
since contradicts those rounds.

## Environment facts

- Go 1.27.4 (`go.mod`), Node 20+ for the UI. Web dependencies are not installed
  in this checkout by default; run `npm ci` in `web/` before any web gate.
- The scheduled `image-pins` workflow fails daily on `main` because six pinned
  container images have drifted from upstream (`BUGS.md` F-16). The check is
  working; the pins need bumping, announced first.
- The served application carries no AGPL source offer yet, and npm licenses are
  not gated in CI (`BUGS.md` F-17, F-18).
- Local Docker for macOS distorts fsync-bound measurements; throughput numbers
  in `docs/PERFORMANCE.md` are from Linux.
