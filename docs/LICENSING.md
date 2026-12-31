<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# Licensing & Dependency-Compliance Policy

## Project license
**intraktible is licensed under `AGPL-3.0-or-later`** (GNU Affero General Public License v3.0 or any
later version). Full text: [`../LICENSE`](../LICENSE).

- **SPDX identifier:** `AGPL-3.0-or-later`.
- Every source file carries an SPDX header:
  - Go: `// SPDX-License-Identifier: AGPL-3.0-or-later`
  - Svelte/TS: `<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->` / `// SPDX-License-Identifier: AGPL-3.0-or-later`
- Because intraktible is a **network service**, the AGPL §13 "remote interaction" clause applies: a
  hosted instance must offer its (modified) source to users. The application carries that offer:
  `GET /source` (public, like `/version`) reports the license, the repository, the commit the
  build was made from, and where to get the source, and the footer of every page — the sign-in
  page included — links there. An unmodified build points at its own commit in the upstream
  repository. **An operator who runs a modified build sets `INTRAKTIBLE_SOURCE_URL`** to where
  that build's source is published; the upstream repository does not hold their changes. A
  build made with uncommitted changes reports `"modified": true`.

## Hard rule: dependencies must be AGPL-compatible
A dependency may only be used if its license permits inclusion in an AGPL-3.0-or-later work
(compatibility is one-way — the dependency's terms must allow being combined into our copyleft work).

### ✅ Allowed (compatible) licenses
Public-domain-equivalent and permissive: **MIT, BSD-2-Clause, BSD-3-Clause, ISC, 0BSD, Unlicense,
Zlib, BlueOak-1.0.0, Apache-2.0, PostgreSQL, MPL-2.0**. Copyleft compatible: **LGPL-2.1-or-later, LGPL-3.0,
GPL-2.0-or-later, GPL-3.0-or-later, AGPL-3.0-(or-later)**.

### ❌ Disallowed (incompatible or non-free)
- **GPL-2.0-only** / **LGPL-2.1-only** (no "or later") — incompatible with v3.
- **SSPL** (e.g. MongoDB server, some Redis 7.4+ modules), **BUSL/BSL 1.1** (e.g. HashiCorp
  Terraform/Vault/Consul/Nomad post-2023, Redpanda, Sentry server), **Elastic License (ELv2)**,
  **Commons Clause**-encumbered, **CC-BY-NC**, any **proprietary / source-available / non-OSI** license.
- Apache-1.1, original 4-clause BSD (advertising clause), and anything with added field-of-use or
  patent-retaliation terms beyond Apache-2.0.

> Note: **Apache-2.0 is one-way compatible** — Apache code may be used in our AGPL project, but not
> the reverse. That's exactly our direction, so Apache-2.0 deps are fine.

### Dev-only tools
Tools that are **not linked into or distributed with** the binary (linters, generators, CI) don't
constrain our distributable license. (e.g. `golangci-lint` is GPL-3.0-or-later — fine to *use*, and
GPL-3.0 is AGPL-compatible regardless.)

One dev-only tool is under a license the list above disallows for dependencies: the
**Terraform CLI** (BUSL-1.1) that the `terraform` CI job uses to validate
`deploy/terraform/`. It is run, not linked or distributed. OpenTofu (MPL-2.0) would remove
the exception and has not been evaluated against the module's tests.

## Direct dependencies

The CI gate, not this table, is authoritative; the table records what each dependency is for.

| Dependency | Role | License |
|---|---|---|
| expr-lang/expr | expressions | MIT |
| go.starlark.net | Code node sandbox | BSD-3-Clause |
| jackc/pgx | Postgres driver | MIT |
| modernc.org/sqlite | pure-Go SQLite (no CGO) | BSD-3-Clause |
| nats-io/nats.go · nats-server (tests) | NATS JetStream event log | Apache-2.0 |
| coreos/go-oidc · golang.org/x/oauth2 | OIDC login, OAuth2 client credentials | Apache-2.0 · BSD-3-Clause |
| crewjam/saml · russellhaering/goxmldsig · beevik/etree | SAML service provider | BSD-2-Clause · Apache-2.0 · BSD-2-Clause |
| aws-sdk-go-v2 (config, kms) | AWS KMS | Apache-2.0 |
| cloud.google.com/go/kms · googleapis/gax-go · google.golang.org/protobuf | GCP Cloud KMS | Apache-2.0 · BSD-3-Clause · BSD-3-Clause |
| go.opentelemetry.io/otel (+ exporters, sdk) | tracing | Apache-2.0 |
| prometheus/client_golang | metrics | Apache-2.0 |
| coder/websocket | agent run streaming | ISC |
| golang.org/x/time | rate limiting | BSD-3-Clause |
| @xyflow/svelte | flow canvas (the only runtime web dependency) | MIT |
| Svelte · SvelteKit · Vite · Vitest · Playwright · marked · oxlint · eslint-plugin-security · TypeScript · Prettier | web build and test (dev-only) | MIT · Apache-2.0 (Playwright, eslint-plugin-security, TypeScript) |
| golangci-lint · gosec · deadcode · dupl · govulncheck · go-licenses | Go tooling (dev-only), pinned in the `Makefile` | GPL-3.0-or-later (golangci-lint) · Apache-2.0 · BSD-3-Clause · MIT |

The AI provider is reached over HTTP with no vendor SDK.

## Enforcement

- **Go:** `make licenses` runs `go-licenses check` (pinned in the `Makefile`) against the
  allowlist and fails on any disallowed or unknown license. It runs in `make ci`, the CI
  `go` job, and the pre-push hook.
  - **Manually vetted exception:** `modernc.org/mathutil` (a transitive dependency of the pure-Go
    SQLite driver) is `--ignore`d. Its `LICENSE` is plainly **BSD-3-Clause**, but the classifier
    cannot match its wording and reports "Unknown". Every other modernc / SQLite dependency
    classifies cleanly as BSD-3-Clause or MIT.
- **Web:** the same `make licenses` runs `cmd/npmlicenses` over `web/package-lock.json`.
  Every installed package, development tools included, must declare an SPDX expression that
  the allowlist (`NPM_ALLOWED_LICENSES` in the `Makefile`) satisfies: `A OR B` needs one side
  allowed, `A AND B` both. A package with no license or an unreadable one fails. The check
  reads what each package declares, not its license text.
- **Age:** a dependency is also refused until it has been public for 72 hours
  (`make cooldown`; [CONVENTIONS.md](CONVENTIONS.md#dependency-cooldown)).
- **Adding a dependency:** announce it first — what it is for, who owns it, its license and security
  posture, and the in-repo alternative (see [AGENTS.md](../AGENTS.md)). Confirm its SPDX license is on
  the allowlist and add it to the table above.
