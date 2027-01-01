<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# platform — shared infrastructure

New here? Start at [../AGENTS.md](../AGENTS.md). The building blocks every component shares
(see [../PLAN.md](../PLAN.md) §5):

- **Log and views:** `eventlog/` (append-only log: file WAL, SQLite, Postgres, NATS) ·
  `projection/` (runtime; read models and progress kept for each build, paged rebuild, retirement) · `store/` (memory, SQLite, Postgres JSONB).
- **Identity and access:** `identity/` · `auth/` (API keys, sessions, OIDC, SAML) · `scim/` ·
  `httpx/` (server, middleware, route authorization).
- **Data protection:** `secretbox/` · `kms/` · `erasure/` · `privacy/` · `consent/` · `sharing/` ·
  `jurisdiction/`.
- **Runtime:** `ai/` (provider interface, guardrails) · `effect/` · `scheduler/` · `leader/`.
- **Collaboration and audit:** `audit/` · `comments/` · `notifications/`.
- **Observability:** `metrics/` · `monitoring/` · `telemetry/`.
- **Contract and UI:** `openapi/` · `schema/` · `web/` (the embedded UI).
- **Support:** `mo/` · `stats/` · `testutil/`.
