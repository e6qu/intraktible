<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# Code conventions

How we express things in this codebase, so a reader (human or AI agent) reaches
for the right abstraction instead of inferring one from sparse or partial usage.
These are forward-looking rules; the changelog of how they came to be is in
BUGS.md (TS1–TS9). When in doubt, match the nearest sibling that already follows
the rule, and prefer **failing loudly** over a silent fallback.

## Functional core, imperative shell
The domain core is pure (no clock, no I/O, no randomness) and deterministic, so a
recorded decision/run replays identically. Effects (connector/AI/model calls, the
clock, IDs) are resolved by the shell, injected into the input, and **recorded in
the event** — replay reads the recorded effect, never re-runs it. Don't perform
I/O or read the clock from a `domain` package or a projector's `Apply`.

## Domain enums are named types
An enum-like value (a status, kind, type, op, disposition, environment) is a
**named string type with a `Valid()` method** — never a bare `string` with a
detached `ValidX(string) bool`. This makes an invalid value catchable at the
boundary instead of a string that flows deep before failing.

Examples: `models.ModelKind`, `domain.CaseStatus`, `domain.SLAStatus`,
`agentdomain.RunStatus`, `connectordomain.ConnectorType`, `engine.Environment`,
`policy.Disposition`, `monitor.Metric` / `monitor.Op`, `auth.Role` / `auth.Scope`.

Boundary rule: the named type governs the **domain/validation layer**. **Event
payloads and read-model map keys stay `string`** (the wire/persistence boundary)
and convert at the edge — `Status: string(cmd.Status)` on emit, `T(p.Field)` in
the projector. A named string type marshals identically to a string, so the JSON
wire/stored format is unchanged. Keep a thin `ValidX(string) bool` helper only
where a raw request/path string is validated before it is typed.

**One vocabulary, one type.** Don't define the same value set twice. A pre-approval
disposition is `policy.Disposition` (the approve/decline subset), not a second
set of `"approve"/"decline"` consts.

## `platform/mo` (`Option[T]` / `Result[T]`) — a scalpel, not the default
Use `mo.Option`/`mo.Result` only where an *absent* or *failed* state is genuinely
easy to mishandle — the canonical case is a `(nil, nil)` sentinel where "absent"
could be confused with a constructed-but-nil value (`kms.FromEnv`). Idiomatic Go
`(T, ok)` and `(T, error)` are correct and **stay as-is** everywhere they read
clearly: `store.GetDoc` (`(T, bool, error)`), `identity.From`, `auth.Resolve`,
empty-collection `return nil, nil`. Do **not** convert these to `mo`; the sparse
usage of `mo` is deliberate, not an unfinished migration.

## Smart constructors at external-input boundaries
`identity.New(org, ws, actor)` is the validated constructor, used where an identity
is minted from **external input** — SSO (OIDC/SAML), an API-key request body.
Construction from already-trusted data (an event envelope, a fixed scheduler actor,
a test fixture) uses the struct literal + the existing `Valid()` check. Struct
fields are intentionally **not** unexported: that would churn hundreds of trusted
internal/test literals for no gain over the `Valid()` checks already in place.

## Publish-time flow validation
A flow is dry-compiled at publish (`domain.ValidateFlow`): every node's config is
decoded and every expression / Code-node script is compiled (no execution, no
reference resolution). A semantically-broken flow is rejected at publish, never
deferred to the first production decision. Add new node validation here, not only
in the executor.

## Projection store contract
The projection runtime requires its store to be either a `store.TxStore` (durable;
progress advances atomically with each event) or `store.Ephemeral` (rebuilt
from the log on restart). A new **durable** backend must implement `TxStore` —
`projection.New` panics on a durable, non-transactional store rather than letting
non-idempotent projector counters double-count on crash recovery. Its `Begin` must
exclude every other writer for the life of the transaction, in other processes too:
that lock is what makes the projections single-writer. Every backend holds the same
keys and documents, including a NUL byte in a key and any valid JSON in a document;
`platform/store/contract_test.go` runs on each of them, and a new backend is added
to it.

**Read the store the runtime hands out.** In a durable store each build of the program
keeps its read models under names of its own, so a read model is found only through
`projection.Runtime.Store()`; the store the runtime was given holds none under a bare
name. `server.New` passes that view to everything it builds. What is not a read model
(sessions, keys, SCIM, erasure records, stored content) is where it always was, through
the same view.

## Walking the log
`eventlog.Log.Read` returns everything from a sequence on, in memory. Use it for a
stream that is known to be short. To walk the log, use `eventlog.Each` or `ReadPage`:
a page at a time, so that the cost does not grow with the history
(`platform/eventlog/page_test.go` holds every backend to the same pages).

## Projector contract
- **A projector reads and writes only the collections it lists** in `Collections()`.
  The runtime hands it a view of the store that refuses anything else. This is what
  lets one projector be rebuilt alone. Two projectors with one name or one collection
  are refused at start.
- **Content that must stop being held** when an event says so may be deleted in the same
  transaction by a projector that declares it (`projection.Disposer`): delete only, from
  a collection no projector owns, under keys that are never reused.
- **Nothing is bumped when a projector changes.** A durable store keeps read models for
  each build, and the build is the digest of the program itself; a different build
  builds its own from the log. Do not add a version number, a migration, or a backfill
  for a projection: change the projector, and the next release replays the log through it.
- **A cache computed from read models is listed by a projector too,** though no projector
  writes it (`context_feature_values`). That is what makes it per build and empties it on
  a rebuild; left under a bare name it would serve one build what another computed.
- **A collection name never contains `@`,** which separates a collection from the build
  that keeps it.

## Container image pins

Every image the repository pulls is a copy of a Docker Hub image, pinned by tag
and digest: `public.ecr.aws/docker/library/<name>` for official images and
`mirror.gcr.io/<repository>` for the rest, because Docker Hub limits anonymous
pulls and the shared CI runners exhaust that limit.
`scripts/check-container-publication.sh` rejects a Dockerfile or compose image
from Docker Hub or without a digest.

`make image-pins` (`cmd/imagepins`) keeps the pins current. The `image-pins`
workflow runs it on every pull request, on every push to `main` and daily. For
each pin in the tracked tree it reads Docker Hub's tag API and the mirror's
manifest:

- **ok**: the pin is the digest Docker Hub serves for the tag, and the mirror
  serves the same digest.
- **HELD**: Docker Hub moved the tag, or published a newer release with the same
  variant and major version (for example `17.12-alpine` after `17.11-alpine`),
  less than 72 hours ago.
- **DRIFT** (fails): that newer digest or release is at least 72 hours old, or the
  mirror serves a different digest than the pin.

To bump a pin, take the digest Docker Hub serves for the tag and confirm the
mirror serves the same one, for example with
`docker buildx imagetools inspect public.ecr.aws/docker/library/postgres:<tag>`.
ECR Public allows one anonymous request per second, so the check uses one token
and spaces its requests to it.

## Dependency cooldown

Nothing is adopted until it has been public for **72 hours**: a compromised release is
usually noticed and withdrawn within days. `make cooldown` (`cmd/depcooldown`, standard
library only) enforces it, as the first CI job (every other job needs it, so nothing is
installed before it passes), in `make ci`, and as a pre-commit hook. It checks:

- **Go modules** in `go.mod`, the Go release `go.mod` names, and every Go tool a tracked
  build file runs as `module/path@version`. The tools are pinned in the `Makefile`; a
  tool at `@latest` fails as `UNPINNED`. Age is the module's position in the append-only
  checksum log (`sum.golang.org`), placed against the first versions
  `index.golang.org` reports after the cutoff — a module's own timestamp is a commit
  time its author can backdate.
- **npm packages** in `web/package-lock.json`, by the publish time
  `registry.npmjs.org` records. `web/.npmrc` also sets `min-release-age=3`, so npm
  itself will not resolve a younger version.
- **GitHub Actions**, which must be pinned as `owner/repo@<commit> # v1.2.3`. The named
  release must have been published 72 hours ago and its tag must point at the pinned
  commit. GitHub keeps no public record of a tag moved after its release, so that is
  not detected; pinning the commit is what makes a later move harmless.
- **Terraform providers**, by the publish time `registry.terraform.io` records for each
  version a tracked `.terraform.lock.hcl` pins. Every directory whose configuration
  declares `required_providers` commits its lock file, which names each provider's exact
  version and package checksums; a directory without one, or a provider the lock does
  not name, fails as `UNPINNED`. `make terraform-check` runs `terraform init
  -lockfile=readonly`, so CI installs exactly what is locked. To move a provider, run
  `terraform init -upgrade` and `terraform providers lock -platform=linux_amd64
  -platform=linux_arm64 -platform=darwin_arm64 -platform=darwin_amd64` in the module,
  then copy the lock file to `tests/fixtures/shared-unknown`.
- **The Terraform program** a workflow installs (`terraform_version:`), which must be an
  exact version, by the publish time of its GitHub release.
- **The Node.js release** a workflow installs (`node-version:`), which must be an exact
  version, by the release date in `nodejs.org/dist/index.json`. The index gives a day, not
  a time, so a release counts from the end of that day. No advisory database rates Node.js
  releases, so there is no override: a Node.js security release waits out the 72 hours. It
  is a build tool here and is not shipped.
- **Container images** are covered separately by `make image-pins` (above), with the
  same 72 hours.

The `release` and `pages` workflows do not repeat the check; they run only on commits a
checked pull request produced.

**Override for a security fix.** A fix for a serious vulnerability must not wait. Add an
entry to `.dependency-cooldown.json`:

```json
{ "overrides": [ { "ecosystem": "npm", "name": "example", "version": "1.2.4",
    "advisory": "GHSA-xxxx-xxxx-xxxx", "reason": "remote code execution in 1.2.3" } ] }
```

`ecosystem` is `Go`, `npm`, `GitHub Actions`, `Terraform` (a provider, named
`namespace/type`) or `Terraform CLI` (`hashicorp/terraform`); advisories list the last two
as the Go modules they are built from. The check asks `api.osv.dev` for the
advisory and accepts the entry only if it is a GitHub advisory rated **HIGH or
CRITICAL**, names that package, and lists a fixed version at or below the one overridden.
The severity is read from the advisory, never from the entry. An entry that fails this is
reported `REFUSED`; one whose version is no longer young is reported `SPENT` and must be
removed. For npm, install the fix with `npm install --min-release-age=0 <name>@<version>`.

GitHub allows 60 anonymous API calls an hour; set `GITHUB_TOKEN` to run the check
repeatedly.

## Web imports and navigation

The UI is on SvelteKit 3, configured in `web/vite.config.ts` (there is no
`svelte.config.js`). Library code is imported as `#lib/…` (the `imports` map in
`web/package.json`), page state comes from `$app/state`, and every in-app `href` and
`goto()` goes through `appHref` (`web/src/lib/paths.ts`) so the app also works under the
demo's base path.

## Web lint and types

`npm run lint` is oxlint (`web/.oxlintrc.json`) with the security rules as errors; a warning
or an unused `oxlint-disable` comment fails it. oxlint reads only the `<script>` block of a
component, so what the markup must not do is a test over every component's parsed template
(`web/src/lib/components.test.ts`): add a template rule there, and list a component in its
allow-list only with the reason. `npm run check` type-checks the app with `svelte-check` on
TypeScript 7 and the browser tests with `tsconfig.e2e.json`; unused locals and parameters are
errors. A SvelteKit route file's `load` is annotated by hand (`LayoutLoad`, `PageLoad`).

## Deliberately NOT done (don't "finish" these)
- **Codebase-wide field unexporting / `NewX` for every command** — the
  validate-then-trust pattern (handlers call `Validate()` consistently) is the
  convention; an unused exported constructor only trips the deadcode gate.
- **Wholesale `Option`/`Result` conversion** — see the scalpel rule above.
- **A typed `PreResolved` effect seam** — the shell injects resolved effects under
  the reserved `connect`/`ai`/`predict` keys of the recorded input. Changing that
  shape would break replay of already-recorded decisions without a migration.
