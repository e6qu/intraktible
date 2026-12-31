<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->

# Enterprise readiness

What a regulated buyer — a bank, lender, or insurer — would check, and where intraktible stands on
each. Implemented controls are listed with their limits. Certifications, penetration tests, and
operating history are not code and are listed separately.

intraktible is a **decision engine with durable human review**, not a general process-orchestration
engine, and its data and connector layers are thinner than commercial decisioning SaaS. Read
[Honest gaps & scope](GAPS.md) alongside this page.

## Implemented controls

### Identity and access

| Control | What exists | Limits |
| --- | --- | --- |
| RBAC | Five server-enforced roles (viewer, operator, editor, approver, admin) on every route. | — |
| Per-flow grants | Opt-in grants restrict deploy, rollback, schedule, and promote per flow and environment. | Change-control actions only; reads are role-gated. |
| API keys | Hashed managed keys with scope, role, expiry, revocation, and rotation with a grace window; lifecycle in the audit trail. | — |
| OIDC and SAML SSO | Verified ID tokens and signed assertions, state and nonce checks, group-to-role mapping, front- and back-channel logout. A sign-on binding routes a provider's verified email domain to a workspace with a default role, without redeploying. | Without a binding, a provider's users land in the one organization and workspace it is configured with. |
| SCIM 2.0 | Users and Groups; group membership can raise a role. Deactivating, reactivating, or deleting a user suspends, resumes, or revokes that person's memberships across the organization, so their sessions and API keys stop with them. | One SCIM endpoint provisions one configured organization. A membership the directory revoked is re-granted by an administrator, not by the next sign-on. |
| Tenant administration | Organizations, workspaces, and memberships with suspend, resume, and delete. Status is checked on every authenticated request and by every background job; a refusal is a typed 403. A credential acts with the lower of its own role and its membership's, and a key is minted only for a member. | Access state is a projection: a change takes effect when applied, normally milliseconds after it is acknowledged. A long-lived stream is checked at connect. |
| Quotas | Workspaces per organization, decisions per UTC month, and model artifacts, per workspace and per organization. At its limit a quota refuses the work with 429 and records the first refusal; usage is readable per organization and workspace. | No spend quota. A quota can be overshot by requests admitted in the same projection window. |

### Change control

| Control | What exists | Limits |
| --- | --- | --- |
| Immutable versions | Published flow versions are immutable and etag'd; deployments name an exact version. | — |
| Four-eyes approval | A production deployment is proposed by one person and decided by another, with a recorded reason. The same applies to models, operational policies, experiment launches, and agent releases. | — |
| Governed authoring | Revisioned drafts, changesets that pin exactly what was reviewed, assigned independent reviewers, server-side semantic diff, reusable components with consumer impact. | — |
| Promotion | Sandbox → staging → production with per-stage policy; promotion is refused when assertions fail or monitors are firing. | — |
| Rollback and scheduling | Instant rollback to the previous approved version; scheduled and time-boxed deployments. | — |
| Flows as code | A byte-stable canonical format; import always produces a draft for review, never a publication. | Covers flows and component pins, not policies, models, agents, or case types. |

### Audit, explanation, and data protection

| Control | What exists | Limits |
| --- | --- | --- |
| Audit | An admin-gated, filterable, exportable read over the append-only event log. | — |
| Decision lineage | Every decision records its inputs, each node's result, each external effect, and the versions used; it replays to the same result. | — |
| Reason codes and notices | Reason nodes emit structured codes; ECOA/Reg B adverse-action notices are rendered from them and the issued bytes are retained. | A screen and a document generator, not legal advice. |
| Fair-lending screening | Four-fifths adverse-impact ratio from recorded decisions, per-flow configuration. | A statistical screen, not a legal conclusion. |
| PII masking | Per-workspace sensitive fields are redacted in decision records, traces, and exports. | — |
| Erasure and retention | Per-subject keys; erasure destroys the key so ciphertext in the log becomes unreadable while events remain. Legal hold and policy-driven retention. | The erasure endpoints are not yet in the published OpenAPI document. |
| Consent and sharing | A consent ledger with evidence and a GLBA sharing opt-out, both enforced in the decision path. | — |
| Encryption at rest | AES-256-GCM over event payloads and projection documents, with key rotation and no migration pass. | The key is operator-supplied. Event metadata and store keys stay plaintext. |
| Data-source governance | A provider binds one connector definition per environment and declares a contract (schema, timeout, retries, circuit threshold, idempotency header, cost). A fetch is served only by a version that passed its conformance test there, was approved by someone other than its author, and is deployed; pause and retire refuse fetches with a typed error. Every fetch is recorded and counted in health. | A connector no provider binds serves the sandbox only. Cost is the declared per-fetch figure, not a bill. |
| Connector credentials | Sealed before they are recorded; AWS KMS or GCP Cloud KMS can hold the key. | KMS covers connector credentials only, not the at-rest key. |
| Model risk | An SR 11-7 style inventory of flows, models, and agents with validation evidence, monitoring, and open issues. An externally trained artifact registers only under an operator-listed publisher key, and its bytes are fetched and hashed by the platform at every promotion. | Vulnerability-scan results are the caller's declaration, shown as unverified. |
| Model building | Logistic regression or gradient-boosted trees trained from an immutable snapshot, the same inputs giving the same artifact hash. A fit can be calibrated on the validation partition and published on a points scale. It is evaluated only on rows it did not read, and the evaluation reports calibration error. Each prediction records what every input moved it by. | No neural networks or hyperparameter search. Calibration is one slope and offset on the log-odds. |
| Model monitoring | A population stability index for a model's predictions and for each input, against a captured baseline, over all time or a recent window, each read against what sampling alone would show. Live performance from recorded outcomes. Webhook alerts on the prediction index. | No alert on an input's index. Inputs are counted on a logarithmic grid of about 4% resolution. |

### Testing and safety

| Control | What exists | Limits |
| --- | --- | --- |
| Assertions | Input-to-expected cases stored with the flow; they gate promotion. | — |
| Backtest and what-if | Replay a dataset through any version with nothing recorded; sweep one input to find where the outcome changes. | — |
| Shadow evaluation | A candidate version runs beside the live one on the same input; its result is never served. | The candidate makes its own connector, model, and AI calls, which can cost money. |
| Experiments | Exact-version arms, stable subject assignment, exposure only when reached, outcomes with corrections, guarded statistics, reviewed production launch. | A percentage split deployed before experiments replaced it keeps routing until its environment is next deployed; it is listed under Retired paths. |
| AI guardrails | Rate limits, PII redaction of prompts and outputs, prompt-injection blocking, per-run token and cost accounting from an operator-supplied price table. | Off by default. |
| Governed agents | Immutable releases, repeated and adversarial evaluation, reviewed deployments, failure circuits, safety incidents. | A release that needs a human gate, citations, a remote agent, or a human-approved tool cannot back a flow's AI node; those serve case assists only. |

### Operations

| Control | What exists | Limits |
| --- | --- | --- |
| Storage | Event log on file WAL, SQLite, Postgres, or NATS JetStream; projections in memory, SQLite, or Postgres. | Kafka is not supported. |
| Topology | API replicas, durable workers, leader-elected scheduler replicas; Helm chart and an AWS ECS Terraform module. | Single region. |
| Recovery | `backup` and `restore` of the log as NDJSON with replay verification; rebuild projections at any sequence. | Runbook in [DEPLOY](https://github.com/e6qu/intraktible/blob/main/docs/DEPLOY.md) and [DR](https://github.com/e6qu/intraktible/blob/main/docs/DR.md). |
| Monitoring | Threshold monitors, distribution drift (PSI, KL; a PSI rule fires only past what sampling alone would show), windowed SLOs with error budgets, webhook alerts with recorded delivery, OpenTelemetry tracing, `/healthz`, `/readyz`, `/capacity`. | — |
| Outbound delivery | Named channels with pause, resume, and retire. A retained artifact is sent as a durable delivery: exact bytes with their SHA-256, retried with backoff, recovered after a lost worker, dead-lettered at the channel's attempt bound, redriven on request. "Delivered" is recorded only from a receipt the provider signed (Ed25519) with the key registered on the channel. | HTTP endpoints only; no built-in email, SMS, or postal sender. Outbound requests are not signed. Only adverse-action notices are sent this way today. |
| Solution packs | Versioned bundles of flows: first-party packs embedded in the binary, and published packs signed with Ed25519 and registered only when the signature verifies against a publisher key the operator configured. Install, upgrade, and rollback import each flow as a draft and open a changeset for independent review; nothing is published by the installer. The plan shows the proposed differences and any workspace edits it would replace. | Flows only — no policies, case types, models, or connectors. Publisher keys are per deployment, not per workspace. No registry. |
| Batch | A synchronous batch endpoint (up to 500 rows) and durable population jobs with leases, pause, resume, and partial failure. | — |
| API contract | OpenAPI 3.1 served by the binary; Go and TypeScript SDKs; a CLI. | The TypeScript SDK is a source file, not a published package. |

## Not built

- Data residency and region pinning; multi-region operation.
- Streaming ingestion (bulk ingestion is bounded batches).
- Maintained integrations with commercial data providers. The connectors are generic adapters and
  templates; none has been run against a live bureau or vendor.
- Per-tenant network policy, and identity providers added at runtime (providers are deployment
  configuration; a sign-on binding routes an existing provider's domain to a tenant).

## Not code

SOC 2 Type II and ISO 27001, independent penetration testing, incident-response and recovery
exercises, on-call and support, data-provider agreements, and model-validation staffing. A deployment
that needs them must obtain them; nothing in this repository substitutes for them.
