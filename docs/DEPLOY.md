<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
# Production deployment runbook

intraktible ships as one self-contained binary (the SvelteKit UI is embedded). This
is the runbook for a real, hardened, highly-available deployment. For the flag/env
reference see [LAUNCH.md](./LAUNCH.md); for backups and disaster recovery see
[DR.md](./DR.md).

Every commit merged to `main` publishes one immutable GitHub Container Registry
release group at `ghcr.io/e6qu/intraktible:<12-character-commit-SHA>`. The
unsuffixed tag is the multi-architecture manifest; the directly selectable
images use the same tag with `-amd64` and `-arm64`. The workflow publishes no
`latest`, `main`, semantic-version, or `sha-` tags and retains only the newest
20 complete release groups. Retention also removes untagged, malformed, and
obsolete package versions and verifies that no more than 60 versions remain.

## The production posture, in one place

`INTRAKTIBLE_ENV=production` (or `--env=production`) turns on a **preflight** that
**refuses to start** on insecure config, so a production install cannot silently boot
in an unsafe state:

- a non-durable projection store (`--store=memory`) or event log (`--log=memory`) is
  **refused** — the event log is the system of record;
- a missing `INTRAKTIBLE_ENCRYPTION_KEY` is **refused** (PII/event payloads would be
  written in plaintext at rest) unless you explicitly set
  `INTRAKTIBLE_ALLOW_PLAINTEXT_AT_REST=1`;
- session cookies are forced `Secure` and HSTS is emitted (see TLS, below);
- the well-known dev API key is never seeded (it only seeds with `--store=memory`,
  which production refuses).

It also **refuses** a single-process `--log=file`, because every replica would keep
its own divergent copy of the event log — the system of record — and nothing would
report the fork. If exactly one replica will ever run, say so explicitly with
`INTRAKTIBLE_SINGLE_REPLICA=1` and it boots (with a warning that the deployment must
never be scaled).

It still **warns** on `INTRAKTIBLE_CONNECTOR_ALLOW_PRIVATE` (lets connectors reach
private hosts; the cloud metadata service stays blocked regardless).

## Topology

Three tiers, and they matter:

- **API tier** — the stateless read/write surface. Scale it horizontally; every
  replica keeps the shared read models current from the log, one of them applying
  each event, and serves once caught up.
  It accepts durable work but does not execute or recover it
  (`--process-role=api`).
- **Worker tier** — a horizontally scalable pool that claims and executes
  interrupted decisions and asynchronous agent runs (`--process-role=worker`).
  Every attempt has a durable owner, lease, heartbeat, and bounded timeout;
  another worker can take over only after lease expiry. Keep at least two
  replicas so one task loss cannot stall accepted work.
- **Scheduler tier** — runs the timed sweeps (monitor alerts, model-drift alerts,
  time-boxed deploy activation/revert, SLA breach sweep) with
  `--process-role=scheduler`. Every sweep is leader-elected through event-log
  claims: exactly one replica ticks per sweep epoch, so redundant replicas are safe
  and the Helm chart defaults to two. Only this tier sets
  `INTRAKTIBLE_MONITOR_INTERVAL`.

The event log and projection store are external dependencies for HA: use a
networked log (`--log=postgres` or `--log=nats`) and `--store=postgres` so every
API, worker, and scheduler replica shares one ordered log and durable read
models. `INTRAKTIBLE_DECISION_RECOVERY_INTERVAL` controls the positive decision
recovery scan cadence on workers (default `1s`).

## Deploy on Kubernetes (Helm)

The chart in [`deploy/helm/intraktible`](../deploy/helm/intraktible) encodes the
whole posture: separate API/worker/scheduler roles, two workers and one
Recreate-strategy scheduler by default, `livenessProbe: /healthz` +
`readinessProbe: /readyz`, resource requests/limits, a hardened
`securityContext` (non-root, read-only rootfs, all caps dropped), an HPA on the
API tier, a PodDisruptionBudget, a ServiceAccount without token automount, and
an optional NetworkPolicy.

```sh
# 1. Build & push the image (or use your registry's copy).
docker build -t <registry>/intraktible:<tag> .
docker push <registry>/intraktible:<tag>

# 2. Create the secret out-of-band (recommended) — or let the chart manage it.
kubectl create secret generic intraktible-secrets \
  --from-literal=INTRAKTIBLE_POSTGRES_DSN='postgres://…' \
  --from-literal=INTRAKTIBLE_ENCRYPTION_KEY="$(openssl rand -base64 32)" \
  --from-literal=INTRAKTIBLE_BOOTSTRAP_API_KEY="$(openssl rand -hex 24)"

# 3. Install.
helm install intraktible deploy/helm/intraktible \
  --set image.repository=<registry>/intraktible --set image.tag=<tag> \
  --set secret.existingSecret=intraktible-secrets \
  --set ingress.enabled=true --set ingress.host=intraktible.example.com

kubectl rollout status deploy/intraktible-intraktible-api
kubectl rollout status deploy/intraktible-intraktible-worker
```

Rolling deploys are safe: a new pod is **not** routed traffic until `/readyz` reports
its projections have caught up to the log head, so a rollout never serves empty read
models.

## Deploy on a single host (Docker Compose)

For a smaller install, [`deploy/docker-compose.prod.yml`](../deploy/docker-compose.prod.yml)
runs the app on Postgres with encryption at rest:

```sh
cp deploy/.env.example deploy/.env   # fill in — never commit the filled-in file
docker compose -f deploy/docker-compose.prod.yml --env-file deploy/.env up -d
```

## Scale-to-zero on AWS (ECS + API Gateway + S3)

### Always-on API service

Set `api_always_on = true` when the application must remain available without a
warm-up request. The module then creates the API service with one desired task,
sets the Amazon Elastic Container Service autoscaling floor to one, and omits
the EventBridge idle reaper. Combine it with `scheduler_mode = "warm"` when
timed monitoring must also remain continuously active.

Set `serve_embedded_ui_from_api = true` with an always-on API service to serve
the UI embedded in the production binary through the existing Amazon API
Gateway and CloudFront path. This is a fully deployed UI without a separate
S3 asset-upload step. The static-site bucket remains private, encrypted, and
unversioned so it does not accumulate noncurrent object storage.

The Amazon Elastic Container Service services explicitly depend on the
`AWSCURRENT` versions of every injected AWS Secrets Manager secret. This keeps
Fargate from attempting startup while a newly created database DSN is still
waiting for the shared fck-rds PostgreSQL service to publish its tenant secret.

For a deployment that removes idle API, scheduler, and load-balancer cost, the Terraform root module in
[`deploy/terraform/aws-ecs-scale-to-zero`](../deploy/terraform/aws-ecs-scale-to-zero)
runs the same image in a **private VPC** with the API and scheduled-sweep compute
scaled to zero when there is no traffic. Durable execution workers deliberately
stay warm so an accepted decision or agent run continues after its admission
request has ended.

Design, and why each choice:

- **No always-on load balancer.** An ALB or NLB bills hourly and cannot scale to zero.
  **API Gateway (HTTP API)** is request-priced and reaches the ECS tasks privately through
  a **VPC Link → Cloud Map** service discovery integration — no load balancer at all.
- **CloudFront fronts S3 and the API under one domain.** The web client only ever calls
  relative `/v1` paths (there is no configurable API base URL), so serving the static site
  from **S3** and the API from API Gateway under **one CloudFront origin** keeps it
  same-origin — no code or CORS change. With the backend at zero, the S3 site still loads
  and runs the **in-browser wasm engine** (the "dehydrated" site).
- **ECS Fargate `api` service scales 0↔N.** A **waker Lambda** brings it `0→1` on a
  `POST /wake` request; CPU target-tracking scales `1→N` under load; a **reaper** scales it
  back to `0` when the edge has been idle. The wake request is the "event" that spins the
  infra back up.
- **ECS Fargate `worker` service stays warm.** Two workers by default claim
  durable decision and agent attempts from the shared event log. API and
  scheduler tasks use their own process roles and cannot execute that work.
- **Shared fck-rds PostgreSQL** backs both `--log=postgres` and `--store=postgres` through
  an isolated tenant database. A cold replica of a build whose read models are still in the
  store resumes them from where they stopped (not a full log replay), so the wake stays
  incremental; the first wake of a new image builds that image's read models from the log.
- **The scheduler is event-driven** (one task in this module). By default EventBridge wakes the scheduler
  service briefly on a cron to run one
  sweep window, then scales it back to zero (a `warm` always-on mode is also available). See
  the module README for the trade-off and the clean long-term fix (an idempotent
  `POST /internal/sweep` endpoint, not yet built).
- **fck-nat**, not a NAT Gateway, provides egress from the private subnets — a
  single small instance alongside the durable workers is part of the residual
  idle cost.

The intended idle floor is the durable worker pool, fck-nat instance, and
storage: no hourly load balancer and no idle API or scheduler compute. See the
module README for prerequisites (build/push the image, sync the site to S3), the
cost table, and the deploy-time verification points.

The module can also reuse a shared environment by supplying `existing_vpc_id`,
`existing_private_subnet_ids`, and `existing_ecs_cluster_arn`. In that mode it
does not create another VPC, fck-nat instance, or Amazon Elastic Container
Service cluster. Configure Shauth as the generic OpenID Connect provider with
`oidc_provider_name`, `oidc_issuer`, `oidc_client_id`,
`oidc_client_secret`, `oidc_redirect_url`,
`oidc_post_logout_redirect_url`, `oidc_org`, and `oidc_workspace`;
the client secret is stored in AWS Secrets Manager and injected only into the
task. The organization and workspace bind every authenticated identity to one
explicit Intraktible tenancy. Register the callback
`https://<domain>/v1/auth/oidc/<provider>/callback`, the app-origin post-logout
landing `https://<domain>/v1/auth/signed-out`, and the Back-Channel Logout URI
`https://<domain>/v1/auth/oidc/<provider>/backchannel-logout`. Also register the
Front-Channel Logout URI
`https://<domain>/v1/auth/oidc/<provider>/frontchannel-logout` and require a
provider session identifier. Intraktible
discovers the provider's RP-Initiated Logout endpoint and stores the verified
issuer, subject, `sid`, and ID token with the server-side session. Sign-out
revokes the local session before navigating to the discovered endpoint with an
ID-token hint and the exact registered landing URI. Signed OpenID Connect
Back-Channel Logout tokens revoke the matching `sid`, or all sessions for the
subject when `sid` is absent. Front-Channel Logout revokes only the session
identified by the exact verified issuer and `sid` pair.

> **Future direction — instant wasm shell, then hydrate onto the live backend.** Because
> the full backend already runs in the browser as wasm, the S3 site is an instantly
> interactive app with the backend at zero — which is exactly what would mask cold-wake
> latency. Delivering a seamless "load from wasm, then hydrate onto the live durable
> backend" hand-off is **not built yet**: today the in-browser engine is a local sandbox
> (in-memory log/store, seeded from a static file, delta saved to `localStorage`) with no
> client↔server sync. It needs a client-side feature — a configurable API base, a
> wake/poll/hydrate handoff, and local-delta sync into the durable log. The Terraform
> provisions the wake path so the app is ready for it; until then the wake is a
> manual/first-request trigger.

> **Alternative (not implemented) — dqlite for self-hosted HA without a managed database.**
> [dqlite](https://dqlite.io) (Raft-replicated SQLite) could back the log/store for a
> fixed-size, self-contained HA cluster with no external database. It does **not** fit
> scale-to-zero: Raft needs a quorum of always-on nodes (typically three), so it is an
> always-on HA option, the opposite of pausing to zero. It is also a **new backend to
> build**: the current SQLite backend is pure-Go (modernc), whereas dqlite is a CGO/C
> library, and the js/wasm build deliberately excludes native backends — so adding it
> changes the build and would not run in the browser engine. Worth considering for an
> always-on, no-managed-DB posture; not for this one.

## TLS

The binary serves plain HTTP; **terminate TLS at your ingress/load balancer** and
forward to `:8080` on a private network. So cookies are still marked `Secure` and
HSTS is emitted behind the proxy (where the app sees plaintext), set
`INTRAKTIBLE_SECURE_COOKIES=1` (the production preflight defaults this on) and, if you
want `X-Forwarded-Proto: https` honored, `INTRAKTIBLE_TRUST_PROXY=1` — only with a
real terminating proxy in front, since that header is otherwise client-forgeable. The
Helm chart sets both.

## The first credential

A durable-store install seeds no key. Get the first admin credential one of two ways:

- **Bootstrap key** — set `INTRAKTIBLE_BOOTSTRAP_API_KEY` (a real secret, ≥16 chars).
  It seeds a single admin key on any store; use it to mint managed keys / users, then
  **rotate to a managed key and unset the variable**.
- **SSO** — configure OIDC/SAML (`INTRAKTIBLE_OIDC_PROVIDERS` / `INTRAKTIBLE_SAML_PROVIDERS`)
  and SCIM (`INTRAKTIBLE_SCIM_*`); users sign in with their IdP identity and roles.

A key is minted only for a **member** of the workspace, for no more than the membership's role:
grant the membership first (`POST /v1/orgs/{org}/workspaces/{workspace}/memberships`, the Tenancy
page, or `intraktible tenancy grant-membership`). The bootstrap key is the deployment's operator
and needs no membership. On the first boot after an upgrade, the existing organizations,
workspaces, SSO and SCIM tenants, and stored keys are adopted into the tenancy records, so keys
keep working; an SSO session opened before the upgrade is refused with `membership_missing` until
the person signs in again.

> **Four-eyes in production requires verified identities.** The maker-checker gate
> compares actor strings, and an API key's actor is operator-set free text — so a
> single admin who can mint keys could satisfy four-eyes alone. In a regulated
> deployment, provision maker and checker as distinct **SSO/SCIM** users and restrict
> API-key minting; do not rely on free-text key actors for separation of duties.

## Observability

- **`/healthz`** (liveness): 503 if the projection consumer stalled, or if this build's
  read models were retired under it. It is 200 from the moment the process listens, with
  status `starting` until it can serve: wait on `/readyz`, not on this, to know a process
  takes requests.
- **`/readyz`** (readiness): 503 until this replica's projections reach the log head.
- **`/metrics`**: Prometheus (unauthenticated — keep it internal via NetworkPolicy).
- **`/version`**: build revision + Go toolchain.
- Distributed tracing: set `INTRAKTIBLE_OTEL_EXPORTER` (OTLP).

## Upgrades, rollbacks, and read models

In a durable projection store (`--store=postgres` or `sqlite`) every **build** of the
program keeps read models of its own. The build is a digest of the running program's
own file, so two processes agree on it only when they run the same binary. There is no
version to bump and no migration to run.

- **Restart of the same build.** Each read model resumes from where it stopped.
- **A new release.** Its first process builds that release's read models from the whole
  log, beside the ones being served, a thousand events to a transaction. Memory does not
  grow with the history, and a process stopped partway resumes where it stopped. Until
  it has caught up it answers `/healthz` 200 and `/readyz` 503, both with status
  `starting`, and any other request 503 with `Retry-After`, so a liveness probe leaves
  it alone and a load balancer sends it nothing. The time is in proportion to the event
  history, on every release ([measured](./PERFORMANCE.md#rebuilding-read-models)): time
  it against your own history before you rely on it.
- **A rolling deploy.** The processes of the old release go on applying events to their
  own read models and serving them, ready throughout, until the rollout removes them.
  Nothing waits for the new release and nothing is taken over. While both run, each
  build applies every event to its own copy, so the store does that work twice and
  holds two copies of the read models.
- **Retention.** The read models of a build no process runs are deleted once the build
  has shown no sign of life for `--read-model-retention`
  (`INTRAKTIBLE_READ_MODEL_RETENTION`, default `1h`). A process marks its build alive
  every thirty seconds and looks for abandoned ones once a minute, so a window of less
  than a couple of minutes gains nothing. Size the store for two copies of the read
  models from the start of a rollout until the window after it has passed.
- **A rollback** inside the window finds the earlier build's read models where it left
  them and replays only the events recorded since. After the window it builds them
  again, beside the running release, like any new release.
- **A process stopped for longer than the window** — a suspended machine, a node cut off
  from the store — may find its read models retired when it comes back. It fails
  (`/healthz` 503) and a restart builds them again.
- **Different `--modules` on one store.** Processes split by module each keep their own
  read models, share the ones they have in common, and read each other's, which is why
  they must run the same binary; progress is recorded for each read model, so none
  skips an event another process reached first.
- **SQLite.** One file has one write lock, so a process building its read models takes
  turns at it with the processes that are serving: they stay current, and apply events
  more slowly while it lasts.

**Coming from an earlier release.** Earlier releases kept one set of read models, under
bare collection names. This release leaves them where they are and builds its own, so
processes of the earlier release keep serving through the rollout. Once the earlier
release's progress has not moved for the retention window, its read models are deleted
and its progress documents are replaced with ones it cannot use: a process of it that is
still running then stops projecting at its next event and stops reporting ready. Finish
the rollout inside the window, or lengthen the window for it. To go back to the release
before this one afterwards, start it: it builds its read models again. A release from
before progress was kept for each read model (it reads `_projection/applied_head`) must
have that document deleted first, or be pointed at a new store.

## Graceful shutdown

Shutdown happens in two stages, and the first one exists because endpoint removal
behind a load balancer is asynchronous.

1. **Drain.** On `SIGTERM` the replica immediately fails `/readyz` (503 `draining`)
   while it *keeps serving* for `INTRAKTIBLE_DRAIN_DELAY` (default 5s). The load
   balancer sees the failing probe and stops routing here. Skipping this stage means
   traffic is still being sent to a replica that has already closed its listener —
   a burst of 502s on every rolling deploy. `/healthz` deliberately stays 200: the
   process is stopping on purpose, not sick, and a failing liveness probe would
   invite a kill mid-drain.
2. **Shut down.** The listener closes and in-flight requests finish within
   `INTRAKTIBLE_SHUTDOWN_TIMEOUT` (default 30s). Long-lived SSE streams
   (`/decide/stream`, agent run streams) are cut at the deadline; clients reconnect
   to a healthy replica.

Set `terminationGracePeriodSeconds` above the **sum** of the two (the chart uses 60s
against a 5s + 30s default). Both variables are parsed at startup, so a malformed
duration refuses to boot rather than silently reverting to the default at the one
moment nobody is watching.
