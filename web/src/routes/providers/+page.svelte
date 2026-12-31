<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- Providers govern connectors. A provider version declares a contract and
     binds one connector definition per environment; this page takes a version
     through bind → test → approve → deploy and shows, per environment, what it
     is bound to, what its last conformance test found, and whether it serves.
     The health table is counted from every fetch asked of the platform. -->
<script lang="ts">
  import { onMount } from 'svelte';
  import EmptyState from '#lib/EmptyState.svelte';
  import Skeleton from '#lib/Skeleton.svelte';
  import Badge from '#lib/Badge.svelte';
  import RelativeTime from '#lib/RelativeTime.svelte';
  import { roleAtLeast } from '#lib/roles';
  import { user } from '#lib/session';
  import {
    installProvider,
    listProviders,
    bindProvider,
    testProvider,
    providerAction,
    upgradeProvider,
    listProviderHealth,
    listConnectors,
    listConnectorCatalog,
    ApiError,
    PROVIDER_ENVIRONMENTS,
    type Connector,
    type ProviderEnvironment,
    type ProviderView,
    type ProviderHealth
  } from '#lib/api';

  const key = '';

  let providers = $state<ProviderView[]>([]);
  let health = $state<ProviderHealth[]>([]);
  let connectors = $state<Connector[]>([]);
  let connectorTypes = $state<string[]>([]);
  let loading = $state(true);
  let error = $state('');
  let forbidden = $state(false);
  let busy = $state('');

  // Install form.
  let name = $state('');
  let connectorType = $state('');
  let description = $state('');
  let schema = $state('{"type":"object","required":["score"]}');
  let fixture = $state('{}');
  let timeout = $state(10);
  let retries = $state(0);
  let threshold = $state(0);
  let idempotencyHeader = $state('');
  let cost = $state(0);

  function msg(e: unknown): string {
    return e instanceof Error ? e.message : String(e);
  }

  async function load() {
    loading = true;
    error = '';
    forbidden = false;
    try {
      const [p, h, c, catalog] = await Promise.all([
        listProviders(key),
        listProviderHealth(key),
        listConnectors(key),
        listConnectorCatalog(key)
      ]);
      providers = p;
      health = h;
      connectors = c;
      connectorTypes = [...new Set(catalog.map((t) => t.type))].sort();
      if (!connectorType && connectorTypes.length > 0) connectorType = connectorTypes[0];
    } catch (e) {
      if (e instanceof ApiError && e.status === 403) forbidden = true;
      else error = msg(e);
    } finally {
      loading = false;
    }
  }

  // parseJSON reads a typed JSON document for the named field.
  function parseJSON(text: string, field: string): unknown {
    try {
      return JSON.parse(text) as unknown;
    } catch (e) {
      throw new Error(`The ${field} is not valid JSON: ${msg(e)}`, { cause: e });
    }
  }

  async function install() {
    if (busy || !name.trim() || !connectorType || !description.trim()) return;
    error = '';
    let request;
    try {
      request = {
        name: name.trim(),
        connector_type: connectorType,
        description: description.trim(),
        fixture: parseJSON(fixture, 'fixture'),
        conformance: {
          schema: parseJSON(schema, 'schema'),
          timeout_seconds: timeout,
          max_retries: retries,
          circuit_breaker_failure_threshold: threshold,
          idempotency_header: idempotencyHeader.trim() || undefined,
          cost_per_fetch_usd: cost
        }
      };
    } catch (e) {
      error = msg(e);
      return;
    }
    busy = 'install';
    try {
      await installProvider(key, request);
      name = '';
      description = '';
      await load();
    } catch (e) {
      error = msg(e);
    } finally {
      busy = '';
    }
  }

  // run performs one lifecycle call and reloads, showing a refusal in place.
  async function run(label: string, call: () => Promise<unknown>) {
    if (busy) return;
    error = '';
    busy = label;
    try {
      await call();
      await load();
    } catch (e) {
      error = msg(e);
    } finally {
      busy = '';
    }
  }

  // The actions that need something only the operator knows: which definition
  // an environment is bound to, and why a version is approved, paused or
  // retired. The page asks for it in the card and sends exactly what was given.
  type InputAction = 'approve' | 'bind' | 'pause' | 'retire';
  type Pending = {
    action: InputAction;
    name: string;
    version: number;
    environment: ProviderEnvironment;
  };
  let pending = $state<Pending | null>(null);
  let reason = $state('');
  let bindTo = $state('');

  function isPending(p: ProviderView): boolean {
    return pending !== null && pending.name === p.name && pending.version === p.version;
  }

  // bindable lists the definitions a version may bind: those of its type.
  function bindable(p: ProviderView): Connector[] {
    return connectors.filter((c) => c.type === p.manifest.connector_type);
  }

  function begin(action: InputAction, provider: ProviderView, environment: ProviderEnvironment) {
    pending = { action, name: provider.name, version: provider.version, environment };
    reason = '';
    bindTo = action === 'bind' ? (bindable(provider)[0]?.name ?? '') : '';
    error = '';
  }

  async function confirmPending() {
    if (!pending) return;
    const { action, name: providerName, version, environment } = pending;
    if (action === 'bind' ? !bindTo : !reason.trim()) return;
    await run(`${action}-${providerName}-v${version}`, async () => {
      if (action === 'bind') {
        await bindProvider(key, providerName, version, environment, bindTo);
      } else if (action === 'approve') {
        await providerAction(key, providerName, version, 'approve', {
          request_id: `req-${providerName}-v${version}`,
          reason: reason.trim()
        });
      } else {
        await providerAction(key, providerName, version, action, {
          environment,
          reason: reason.trim()
        });
      }
      pending = null;
    });
  }

  // The conformance test is run and judged by the backend. A failed test is
  // recorded evidence, not an error: it shows in the environment's row.
  function test(p: ProviderView, environment: ProviderEnvironment) {
    return run(`test-${p.name}-v${p.version}-${environment}`, () =>
      testProvider(key, p.name, p.version, environment)
    );
  }

  function simple(p: ProviderView, action: 'deploy' | 'resume', environment: ProviderEnvironment) {
    return run(`${action}-${p.name}-v${p.version}-${environment}`, () =>
      providerAction(key, p.name, p.version, action, { environment })
    );
  }

  function moveHere(p: ProviderView, environment: ProviderEnvironment) {
    return run(`upgrade-${p.name}-v${p.version}-${environment}`, () =>
      upgradeProvider(key, p.name, p.version, environment)
    );
  }

  // at reads one environment's entry of a per-environment map. It is an
  // entries lookup, not a computed index: the maps come from JSON.
  function at<T>(
    map: Partial<Record<ProviderEnvironment, T>>,
    environment: ProviderEnvironment
  ): T | undefined {
    return (Object.entries(map) as [ProviderEnvironment, T][]).find(
      ([entry]) => entry === environment
    )?.[1];
  }

  // holder is the other version of the same provider that holds an environment.
  function holder(p: ProviderView, environment: ProviderEnvironment): ProviderView | undefined {
    return providers.find(
      (o) =>
        o.name === p.name &&
        o.version !== p.version &&
        ['deployed', 'paused'].includes(at(o.deployments, environment) ?? '')
    );
  }

  function ready(p: ProviderView, environment: ProviderEnvironment): boolean {
    return p.approved && !!at(p.bindings, environment) && !!at(p.evidence, environment)?.passed;
  }

  function hasPassed(p: ProviderView): boolean {
    return PROVIDER_ENVIRONMENTS.some((environment) => at(p.evidence, environment)?.passed);
  }

  function failureSummary(h: ProviderHealth): string {
    return Object.entries(h.failures ?? {})
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([reason, count]) => `${reason.replaceAll('_', ' ')} ${count}`)
      .join(', ');
  }

  function meanLatency(h: ProviderHealth): string {
    const reached = h.served + h.failed;
    return reached > 0 && h.latency_ms_total > 0
      ? `${Math.round(h.latency_ms_total / reached)} ms`
      : '—';
  }

  const canApprove = $derived(roleAtLeast($user?.role, 'approver'));
  const canOperate = $derived(roleAtLeast($user?.role, 'operator'));

  onMount(load);
</script>

<svelte:head><title>Providers · intraktible</title></svelte:head>

<main class="page-shell" data-testid="providers-page">
  <header class="page-head">
    <div>
      <p class="eyebrow">Ecosystem</p>
      <h1>Providers</h1>
      <p class="lede">
        A provider is the governed name a flow or an agent fetches through. Each version binds one
        connector definition per environment and declares the contract its fetches run under. An
        environment is served only by a version that is bound, has passed its conformance test
        there, was approved by someone other than its author, and is deployed. A connector no
        provider binds serves the sandbox only.
      </p>
    </div>
    <button class="secondary" disabled={loading} onclick={() => void load()}>Reload</button>
  </header>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if loading}
    <Skeleton rows={8} />
  {:else if forbidden}
    <EmptyState
      title="Restricted"
      hint="The provider lifecycle is gated to editor and approver roles."
    />
  {:else}
    <section class="panel" aria-label="Provider versions">
      <div class="section-head">
        <div>
          <p class="eyebrow">Lifecycle</p>
          <h2>Provider versions</h2>
        </div>
      </div>
      {#if providers.length === 0}
        <EmptyState title="No providers" hint="Install the first provider version below." />
      {:else}
        <ul class="cards">
          {#each providers as p (p.name + '-v' + p.version)}
            <li class="card" data-testid="provider-card">
              <div class="row">
                <strong>{p.name} v{p.version}</strong>
                <span class="badges">
                  {#if p.approved}
                    <Badge tone="ok" title={p.approval?.reason}>
                      approved by {p.approval?.approved_by}
                    </Badge>
                  {:else}
                    <Badge tone="neutral">not approved</Badge>
                  {/if}
                </span>
              </div>
              <p class="muted">{p.manifest.description}</p>
              <p class="muted contract">
                binds <code>{p.manifest.connector_type}</code> · timeout {p.manifest.conformance
                  .timeout_seconds}s · {p.manifest.conformance.max_retries ?? 0} retries ·
                {#if p.manifest.conformance.circuit_breaker_failure_threshold}
                  circuit opens after {p.manifest.conformance.circuit_breaker_failure_threshold} failures
                {:else}
                  no circuit breaker
                {/if}
                {#if p.manifest.conformance.idempotency_header}
                  · idempotency key in <code>{p.manifest.conformance.idempotency_header}</code>
                {/if}
                {#if p.manifest.conformance.cost_per_fetch_usd}· ${p.manifest.conformance
                    .cost_per_fetch_usd} per fetch{/if}
              </p>

              <div class="table-wrap">
                <table class="envs">
                  <thead>
                    <tr>
                      <th>Environment</th><th>Bound connector</th><th>Conformance test</th>
                      <th>Serving</th><th></th>
                    </tr>
                  </thead>
                  <tbody>
                    {#each PROVIDER_ENVIRONMENTS as environment (environment)}
                      {const binding = $derived(at(p.bindings, environment))}
                      {const evidence = $derived(at(p.evidence, environment))}
                      {const stage = $derived(at(p.deployments, environment))}
                      {const other = $derived(holder(p, environment))}
                      <tr data-testid={`provider-env-${environment}`}>
                        <td><strong>{environment}</strong></td>
                        <td>
                          {#if binding}<code>
                              {binding.connector}
                            </code>{:else}—{/if}
                        </td>
                        <td>
                          {#if evidence}
                            <Badge
                              tone={evidence.passed ? 'ok' : 'danger'}
                              title={evidence.details}
                            >
                              {evidence.passed ? 'passed' : 'failed'}
                            </Badge>
                            <span class="muted">
                              {evidence.attempts}
                              {evidence.attempts === 1 ? 'attempt' : 'attempts'}, {evidence.latency_ms}
                              ms
                            </span>
                            {#if !evidence.passed}
                              <p class="detail">{evidence.details}</p>
                            {/if}
                          {:else}
                            <span class="muted">not tested</span>
                          {/if}
                        </td>
                        <td data-testid="provider-stage">
                          {#if stage === 'deployed'}
                            <Badge tone="ok">deployed</Badge>
                          {:else if stage === 'paused'}
                            <Badge tone="warn">paused</Badge>
                          {:else if stage === 'retired'}
                            <Badge tone="neutral">retired</Badge>
                          {:else if other}
                            <span class="muted">v{other.version} holds it</span>
                          {:else}
                            <span class="muted">not deployed</span>
                          {/if}
                        </td>
                        <td class="actions">
                          {#if !binding && stage !== 'retired'}
                            <button
                              class="text-btn"
                              disabled={!!busy}
                              onclick={() => begin('bind', p, environment)}
                            >
                              Bind
                            </button>
                          {/if}
                          {#if binding}
                            <button
                              class="text-btn"
                              disabled={!!busy}
                              onclick={() => void test(p, environment)}
                            >
                              {evidence ? 'Test again' : 'Test'}
                            </button>
                          {/if}
                          {#if canApprove && !stage && ready(p, environment)}
                            {#if other}
                              <button
                                class="text-btn"
                                disabled={!!busy}
                                onclick={() => void moveHere(p, environment)}
                              >
                                Move {environment} here
                              </button>
                            {:else}
                              <button
                                class="text-btn"
                                disabled={!!busy}
                                onclick={() => void simple(p, 'deploy', environment)}
                              >
                                Deploy
                              </button>
                            {/if}
                          {/if}
                          {#if canOperate && stage === 'deployed'}
                            <button
                              class="text-btn"
                              disabled={!!busy}
                              onclick={() => begin('pause', p, environment)}
                            >
                              Pause
                            </button>
                          {/if}
                          {#if canOperate && stage === 'paused'}
                            <button
                              class="text-btn"
                              disabled={!!busy}
                              onclick={() => void simple(p, 'resume', environment)}
                            >
                              Resume
                            </button>
                          {/if}
                          {#if canOperate && (stage === 'deployed' || stage === 'paused')}
                            <button
                              class="text-btn danger-btn"
                              disabled={!!busy}
                              onclick={() => begin('retire', p, environment)}
                            >
                              Retire
                            </button>
                          {/if}
                        </td>
                      </tr>
                    {/each}
                  </tbody>
                </table>
              </div>

              {#if canApprove && !p.approved && hasPassed(p)}
                <div class="actions">
                  <button
                    class="text-btn"
                    disabled={!!busy}
                    onclick={() => begin('approve', p, 'production')}
                  >
                    Approve this version
                  </button>
                </div>
              {/if}

              {#if pending && isPending(p)}
                <form
                  class="action-form"
                  data-testid="provider-action-form"
                  onsubmit={(e) => {
                    e.preventDefault();
                    void confirmPending();
                  }}
                >
                  {#if pending.action === 'bind'}
                    {#if bindable(p).length === 0}
                      <p class="muted">
                        No <code>{p.manifest.connector_type}</code> connector is defined. Define one under
                        Data, then bind it here.
                      </p>
                    {:else}
                      <label>
                        Connector definition that serves {pending.environment}
                        <select bind:value={bindTo} aria-label="Connector definition">
                          {#each bindable(p) as c (c.name)}
                            <option value={c.name}>{c.name}</option>
                          {/each}
                        </select>
                      </label>
                      <p class="muted">
                        A binding is set once. To serve {pending.environment} from another definition,
                        install a new version.
                      </p>
                    {/if}
                  {:else}
                    <label>
                      {#if pending.action === 'approve'}
                        Why this version may serve
                      {:else if pending.action === 'pause'}
                        Why {pending.environment} is being paused
                      {:else}
                        Why this version is being retired from {pending.environment}
                      {/if}
                      <input bind:value={reason} aria-label="Reason" />
                    </label>
                  {/if}
                  <div class="actions">
                    <button
                      disabled={!!busy || (pending.action === 'bind' ? !bindTo : !reason.trim())}
                    >
                      Confirm {pending.action}
                    </button>
                    <button type="button" class="text-btn" onclick={() => (pending = null)}>
                      Cancel
                    </button>
                  </div>
                </form>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}

      <form
        class="inline-form"
        aria-label="Install a provider version"
        onsubmit={(e) => {
          e.preventDefault();
          void install();
        }}
      >
        <h3>Install a provider version</h3>
        <label>Name<input bind:value={name} placeholder="bureau" /></label>
        <label>
          Connector type it binds
          <select bind:value={connectorType}>
            {#each connectorTypes as t (t)}
              <option value={t}>{t}</option>
            {/each}
          </select>
        </label>
        <label>
          Description<input bind:value={description} placeholder="Credit bureau provider" />
        </label>
        <label>
          Response schema (JSON Schema every response must satisfy)
          <textarea rows="4" bind:value={schema} aria-label="Response schema"></textarea>
        </label>
        <label>
          Conformance fixture (the params the test sends, a JSON object)
          <textarea rows="2" bind:value={fixture} aria-label="Conformance fixture"></textarea>
        </label>
        <div class="grid3">
          <label>
            Timeout per attempt (s)<input type="number" min="1" max="120" bind:value={timeout} />
          </label>
          <label>Retries<input type="number" min="0" max="5" bind:value={retries} /></label>
          <label>
            Circuit opens after (0 = none)<input type="number" min="0" bind:value={threshold} />
          </label>
          <label>
            Idempotency header<input bind:value={idempotencyHeader} placeholder="Idempotency-Key" />
          </label>
          <label>
            Cost per fetch ($)<input type="number" min="0" step="0.01" bind:value={cost} />
          </label>
        </div>
        <button disabled={busy === 'install'}>Install version</button>
      </form>
    </section>

    <section class="panel" aria-label="Provider health">
      <div class="section-head">
        <div>
          <p class="eyebrow">Operations</p>
          <h2>Fetch health</h2>
          <p class="muted">
            Every fetch asked of the platform is counted here: served, failed at the endpoint or
            against the schema, or refused by governance. Conformance tests are not traffic and are
            not counted.
          </p>
        </div>
      </div>
      {#if health.length === 0}
        <EmptyState
          title="No fetches yet"
          hint="A flow's Connect node, an agent's tool call, and a manual fetch all appear here."
        />
      {:else}
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th>Reference</th><th>Environment</th><th>Fetches</th><th>Served</th>
                <th>Failed</th><th>Refused</th><th>Why</th><th>Mean latency</th><th>Cost</th>
                <th>Last success</th><th>Last failure</th>
              </tr>
            </thead>
            <tbody>
              {#each health as h (h.name + h.environment)}
                <tr data-testid="provider-health-row">
                  <td>
                    <strong>{h.name}</strong>
                    {#if !h.governed}<Badge tone="neutral">unbound connector</Badge>{/if}
                  </td>
                  <td>{h.environment}</td>
                  <td>{h.fetches}</td>
                  <td>{h.served}</td>
                  <td>{h.failed}</td>
                  <td>{h.refused}</td>
                  <td>{failureSummary(h) || '—'}</td>
                  <td>{meanLatency(h)}</td>
                  <td>{h.cost_usd > 0 ? `$${h.cost_usd.toFixed(2)}` : '—'}</td>
                  <td>
                    {#if h.last_success}<RelativeTime value={h.last_success} />{:else}—{/if}
                  </td>
                  <td title={h.last_detail}>
                    {#if h.last_failure}<RelativeTime value={h.last_failure} />{:else}—{/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  {/if}
</main>

<style>
  .page-shell {
    max-width: 90rem;
    margin: 0 auto;
    padding: 2rem;
  }
  .page-head,
  .section-head,
  .row {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 1rem;
  }
  .eyebrow {
    margin: 0 0 0.3rem;
    color: var(--accent-text);
    font: 600 0.72rem var(--font-mono);
    letter-spacing: 0.09em;
    text-transform: uppercase;
  }
  h1 {
    margin: 0;
    font-size: clamp(2rem, 4vw, 3.4rem);
  }
  h2 {
    margin: 0.1rem 0;
    font-size: 1.45rem;
  }
  .lede {
    margin: 0.4rem 0 0;
    color: var(--fg-muted);
    max-width: 46rem;
  }
  .panel {
    margin-top: 1.4rem;
    padding: 1.2rem;
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius);
  }
  .cards {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 0.6rem;
  }
  .card {
    padding: 0.7rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
  }
  .badges {
    display: inline-flex;
    gap: 0.3rem;
  }
  .actions {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
    margin-top: 0.5rem;
  }
  .muted {
    color: var(--fg-muted);
    font-size: 0.85rem;
  }
  .action-form {
    margin-top: 0.6rem;
    padding-top: 0.6rem;
    border-top: 1px dashed var(--border);
    display: grid;
    gap: 0.5rem;
  }
  .action-form label {
    display: grid;
    gap: 0.2rem;
    font-size: 0.85rem;
  }
  .inline-form {
    margin-top: 1rem;
    padding-top: 1rem;
    border-top: 1px solid var(--border);
    display: grid;
    gap: 0.6rem;
  }
  .inline-form label {
    display: grid;
    gap: 0.2rem;
    font-size: 0.85rem;
  }
  .contract code,
  .envs code {
    font: 0.82rem var(--font-mono);
  }
  .envs {
    margin-top: 0.5rem;
  }
  .envs td.actions {
    margin-top: 0;
    justify-content: flex-end;
  }
  .detail {
    margin: 0.2rem 0 0;
    color: var(--danger);
    font-size: 0.8rem;
    max-width: 28rem;
  }
  .grid3 {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 0.6rem;
  }
  .error {
    color: var(--danger);
  }
</style>
