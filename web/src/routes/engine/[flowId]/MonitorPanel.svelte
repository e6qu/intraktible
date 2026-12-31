<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- The Monitors tab of a flow: thresholds over its live metrics, disposition
     drift against a captured baseline, and the webhooks a firing monitor notifies. -->
<script lang="ts">
  import {
    listMonitors,
    defineMonitor,
    deleteMonitor,
    checkMonitors,
    captureBaseline,
    getDrift,
    listWebhooks,
    subscribeWebhook,
    deleteWebhook,
    MONITOR_METRICS,
    type Monitor,
    type MonitorCheck,
    type DriftReport,
    type Webhook,
    type MonitorOp,
    type MonitorMetric
  } from '#lib/api';
  import { toast } from '#lib/toast';
  import { appHref } from '#lib/paths';
  import Icon from '#lib/Icon.svelte';
  import { roleAtLeast } from '#lib/roles';
  import { msg, pct } from './shared';
  import { user } from '#lib/session';

  // active is whether this tab is the one showing; what was typed and loaded is
  // kept while it is not. onaction tells the page an action started, so it can
  // clear its error banner.
  let { flowId, active, onaction }: { flowId: string; active: boolean; onaction: () => void } =
    $props();

  // API calls authenticate via the session cookie (empty key -> no X-Api-Key header).
  const key = '';

  let monitors = $state<Monitor[]>([]);
  let monMetric = $state<MonitorMetric>('failure_rate');
  let monOp = $state<MonitorOp>('gt');
  let monThreshold = $state(0.05);
  let monDesc = $state('');
  let monBusy = $state(false);
  // Rates are fractions (0–1); volume and latency are absolute.
  const monIsRate = $derived(monMetric.endsWith('_rate'));
  async function loadMonitors() {
    const requested = flowId;
    try {
      const m = await listMonitors(key, flowId);
      if (flowId !== requested) return; // dropped: a newer flow loaded mid-request
      monitors = m;
    } catch (e) {
      // A failed load must not masquerade as "no monitors".
      if (flowId === requested) {
        monitors = [];
        toast.error(msg(e));
      }
    }
  }
  function monitorState(m: Monitor): string {
    if (m.status.firing) return 'firing';
    if (!m.status.computable) return 'no data';
    // Past its threshold, on too few decisions to tell a shift from chance.
    return m.status.within_noise ? 'too few to judge' : 'ok';
  }
  function fmtActual(m: Monitor): string {
    if (!m.status.computable) return 'no data';
    return m.metric.endsWith('_rate')
      ? `${Math.round(m.status.actual * 100)}%`
      : String(Math.round(m.status.actual));
  }
  function fmtThreshold(m: Monitor): string {
    const sym = m.op === 'gt' ? '>' : '<';
    return m.metric.endsWith('_rate')
      ? `${sym} ${Math.round(m.threshold * 100)}%`
      : `${sym} ${m.threshold}`;
  }
  async function addMonitor() {
    onaction();
    // A cleared number input binds as null in Svelte 5; reject a missing/non-finite
    // threshold rather than posting null.
    if (typeof monThreshold !== 'number' || !Number.isFinite(monThreshold)) {
      toast.error('Monitor threshold must be a number.');
      return;
    }
    monBusy = true;
    try {
      await defineMonitor(key, flowId, {
        metric: monMetric,
        op: monOp,
        threshold: monThreshold,
        description: monDesc.trim() || undefined
      });
      monDesc = '';
      toast.success('Monitor added');
      await loadMonitors();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      monBusy = false;
    }
  }
  async function removeMonitor(m: Monitor) {
    if (!confirm('Delete this monitor? It will stop evaluating and alerting.')) return;
    try {
      await deleteMonitor(key, flowId, m.monitor_id);
      toast.success('Monitor removed');
      await loadMonitors();
    } catch (e) {
      toast.error(msg(e));
    }
  }
  // Check & notify: evaluate the monitors and push firing ones to webhooks.
  let lastCheck = $state<MonitorCheck | null>(null);
  let checking = $state(false);
  async function checkNow() {
    onaction();
    checking = true;
    try {
      lastCheck = await checkMonitors(key, flowId);
      await loadMonitors();
      const n = lastCheck.fired.length;
      const sent = lastCheck.deliveries?.length ?? 0;
      toast.success(n === 0 ? 'No monitors firing' : `${n} firing → ${sent} webhook(s) notified`);
    } catch (e) {
      toast.error(msg(e));
    } finally {
      checking = false;
    }
  }

  // Notification webhooks (tenant-wide delivery targets)
  let webhooks = $state<Webhook[]>([]);
  let hookURL = $state('');
  let hookNote = $state('');
  let hookTemplate = $state('');
  let hookEvents = $state('');
  let hookBusy = $state(false);
  async function loadWebhooks() {
    try {
      webhooks = await listWebhooks(key);
    } catch (e) {
      // A failed load must not look like "no webhooks configured".
      webhooks = [];
      toast.error(msg(e));
    }
  }
  async function addWebhook() {
    onaction();
    hookBusy = true;
    try {
      await subscribeWebhook(key, hookURL.trim(), hookNote.trim(), {
        template: hookTemplate.trim(),
        events: hookEvents
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean)
      });
      hookURL = '';
      hookNote = '';
      hookTemplate = '';
      hookEvents = '';
      toast.success('Webhook added');
      await loadWebhooks();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      hookBusy = false;
    }
  }
  async function removeWebhook(wid: string) {
    if (
      !confirm(
        'Retire this webhook? Nothing is sent to it again, and deliveries waiting on it are dead-lettered.'
      )
    )
      return;
    try {
      await deleteWebhook(key, wid);
      toast.success('Webhook removed');
      await loadWebhooks();
    } catch (e) {
      toast.error(msg(e));
    }
  }

  let drift = $state<DriftReport | null>(null);
  let driftLoaded = $state(false);
  let driftError = $state('');
  async function loadDrift() {
    const requested = flowId;
    driftLoaded = false;
    driftError = '';
    try {
      const d = await getDrift(key, flowId);
      if (flowId !== requested) return; // dropped: a newer flow loaded mid-request
      drift = d;
      driftLoaded = true;
    } catch (e) {
      if (flowId === requested) {
        drift = null;
        driftError = msg(e);
      }
    }
  }
  async function captureBaselineNow() {
    onaction();
    try {
      await captureBaseline(key, flowId);
      toast.success('Baseline captured');
      await loadDrift();
      await loadMonitors();
    } catch (e) {
      toast.error(msg(e));
    }
  }

  // Everything here belongs to one flow and one caller: read it again when
  // either changes, and drop the last check, which was the previous flow's.
  $effect(() => {
    void flowId;
    void $user?.actor;
    lastCheck = null;
    void loadMonitors();
    void loadWebhooks();
    void loadDrift();
  });
</script>

{#if active}
  <section class="monitors" data-testid="monitors-panel">
    <div class="mon-head">
      <h2>Monitors</h2>
      <div class="row">
        <button class="ghost" onclick={loadMonitors} title="Re-evaluate against current metrics">
          <Icon name="reload" size={14} /> Refresh
        </button>
        <button
          class="ghost"
          onclick={captureBaselineNow}
          data-testid="capture-baseline"
          disabled={!driftLoaded || !roleAtLeast($user?.role, 'editor')}
          title={roleAtLeast($user?.role, 'editor')
            ? driftLoaded
              ? 'Snapshot the current disposition mix as the drift baseline'
              : 'Drift state has not loaded'
            : 'Requires the editor role'}
        >
          <Icon name="scorecard" size={14} /> Capture baseline
        </button>
        <button
          class="ghost"
          onclick={checkNow}
          disabled={checking || !roleAtLeast($user?.role, 'editor')}
          data-testid="check-monitors"
          title={roleAtLeast($user?.role, 'editor')
            ? 'Evaluate and push firing monitors to webhooks'
            : 'Requires the editor role'}
        >
          <Icon name="check" size={14} /> Check &amp; notify
        </button>
      </div>
    </div>
    <p class="muted">
      Thresholds over this flow's live metrics — failure / refer / automation rate, latency, and
      volume. Each is evaluated against the analytics roll-up; a breached rule shows as
      <b>firing</b>.
    </p>
    <div class="row mon-form">
      <label>
        Metric
        <select bind:value={monMetric} aria-label="monitor metric">
          {#each MONITOR_METRICS as m (m)}<option value={m}>{m}</option>{/each}
        </select>
      </label>
      <label>
        When
        <select bind:value={monOp} aria-label="monitor op">
          <option value="gt">above</option>
          <option value="lt">below</option>
        </select>
      </label>
      <label>
        Threshold {monIsRate ? '(0–1)' : ''}
        <input
          type="number"
          step={monIsRate ? '0.01' : '1'}
          bind:value={monThreshold}
          aria-label="monitor threshold"
        />
      </label>
      <label class="grow">
        Note
        <input bind:value={monDesc} aria-label="monitor description" placeholder="optional" />
      </label>
      <button
        onclick={addMonitor}
        disabled={monBusy || !roleAtLeast($user?.role, 'editor')}
        title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
        data-testid="add-monitor"
      >
        Add monitor
      </button>
    </div>
    {#if monitors.length > 0}
      <ul class="mon-list">
        {#each monitors as m (m.monitor_id)}
          <li class={{ firing: m.status.firing }}>
            <span class={['mon-state', { firing: m.status.firing }]}>
              {monitorState(m)}
            </span>
            <span class="mon-rule" data-testid="monitor-rule">
              <b>{m.metric}</b>
              {fmtThreshold(m)}
            </span>
            <span class="mon-actual">now: {fmtActual(m)}</span>
            {#if m.description}<span class="muted">{m.description}</span>{/if}
            <button
              class="link danger"
              onclick={() => removeMonitor(m)}
              disabled={!roleAtLeast($user?.role, 'editor')}
              title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
            >
              remove
            </button>
          </li>
        {/each}
      </ul>
    {:else}
      <p class="muted">No monitors yet.</p>
    {/if}

    {#if driftError}
      <p class="err" data-testid="drift-error">
        Drift state unavailable: {driftError}
        <button class="linkbtn" onclick={loadDrift}>Retry</button>
      </p>
    {:else if drift}
      <div class="drift" data-testid="drift-panel">
        <span class="exportlabel"><Icon name="scorecard" size={15} /> Distribution drift</span>
        {#if !drift.has_baseline}
          <span class="muted">
            No baseline captured — use <b>Capture baseline</b> to set one.
          </span>
        {:else if !drift.has_current}
          <span class="muted">Baseline set; no dispositioned decisions yet.</span>
        {:else}
          <span class={{ err: drift.max_drift > 0.2, ok: drift.max_drift <= 0.2 }}>
            max drift {pct(drift.max_drift)}
          </span>
          <span
            class={{ err: drift.psi > 0.25, ok: drift.psi <= 0.1 }}
            title="population stability index"
          >
            PSI {drift.psi.toFixed(3)}
          </span>
          <span class="muted" title="Kullback–Leibler divergence">
            KL {drift.kl.toFixed(3)}
          </span>
          {#each drift.buckets ?? [] as b (b.disposition)}
            <span class="muted">
              {b.disposition}: {pct(b.baseline)}→{pct(b.current)} ({b.delta >= 0 ? '+' : ''}{pct(
                b.delta
              )})
            </span>
          {/each}
        {/if}
      </div>
    {/if}

    {#if lastCheck && lastCheck.deliveries && lastCheck.deliveries.length > 0}
      <div class="mon-deliveries" data-testid="check-deliveries">
        <span class="exportlabel">Last check delivered to:</span>
        {#each lastCheck.deliveries as d (d.webhook_id)}
          <span class={d.ok ? 'ok' : 'err'}>
            <span role="img" aria-label={d.ok ? 'delivered' : 'failed'}>
              {d.ok ? '✓' : '✗'}
            </span>
            {d.url}{d.status ? ` (${d.status})` : ''}
          </span>
        {/each}
      </div>
    {/if}

    <details class="webhooks">
      <summary>
        Notification webhooks <span class="muted">
          (shared across flows · {webhooks.length})
        </span>
      </summary>
      <div class="row mon-form">
        <label class="grow">
          Endpoint URL
          <input
            bind:value={hookURL}
            aria-label="webhook url"
            placeholder="https://hooks.example.com/alerts"
          />
        </label>
        <label>
          Note
          <input bind:value={hookNote} aria-label="webhook note" placeholder="optional" />
        </label>
        <label>
          Events
          <input
            bind:value={hookEvents}
            aria-label="webhook events"
            placeholder="monitor, drift (blank = all)"
          />
        </label>
        <button
          onclick={addWebhook}
          disabled={hookBusy || !hookURL.trim() || !roleAtLeast($user?.role, 'editor')}
          title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
          data-testid="add-webhook"
        >
          Add webhook
        </button>
      </div>
      <label class="grow">
        Message template <span class="muted">
          (optional Go template, e.g. {`{{.flow_id}}`})
        </span>
        <input
          bind:value={hookTemplate}
          aria-label="webhook template"
          placeholder="leave blank to send the raw JSON payload"
        />
      </label>
      {#if webhooks.length > 0}
        <ul class="mon-list">
          {#each webhooks as h (h.webhook_id)}
            <li>
              <span class="mon-rule">{h.name ? `${h.name} · ` : ''}{h.url}</span>
              {#if h.stage === 'paused'}
                <span class="muted" data-testid="webhook-paused">paused, not notified</span>
              {/if}
              {#if h.note}<span class="muted">{h.note}</span>{/if}
              <span class="mon-actual">
                {h.delivery_count} sent{h.delivery_count > 0
                  ? h.last_ok
                    ? ' · last ok'
                    : ' · last failed'
                  : ''}
              </span>
              <button
                class="link danger"
                onclick={() => removeWebhook(h.webhook_id)}
                disabled={!roleAtLeast($user?.role, 'editor')}
                title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
              >
                remove
              </button>
            </li>
          {/each}
        </ul>
      {:else}
        <p class="muted">
          No webhooks. Add one, then <b>Check &amp; notify</b> pushes firing monitors to it.
        </p>
      {/if}
      <p class="muted">
        Pause or resume a webhook, and follow durable deliveries, on the
        <a href={appHref('/deliveries')}>Deliveries</a> page.
      </p>
    </details>
  </section>
{/if}

<style>
  .row {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
    margin: 0.5rem 0;
    align-items: center;
  }
  input,
  button,
  select {
    font: inherit;
    padding: 0.3rem 0.5rem;
  }
  label {
    display: block;
    margin: 0.4rem 0;
    font-size: 0.85rem;
    color: var(--fg-muted);
  }
  h2 {
    font-size: 0.9rem;
    margin: 0.8rem 0 0.3rem;
    text-transform: uppercase;
    letter-spacing: 0.03em;
    color: var(--fg-subtle);
  }
  ul li {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 0.15rem 0.3rem;
  }
  button.link {
    background: none;
    border: none;
    padding: 0.15rem 0.2rem;
    color: var(--fg);
    cursor: pointer;
    text-align: left;
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    flex: 1;
    min-width: 0;
    justify-content: flex-start;
  }
  button.link:hover {
    color: var(--link);
    background: none;
  }
  .exportlabel {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 0.8rem;
    color: var(--fg-muted);
    font-weight: 550;
  }
  .monitors {
    margin: 0.6rem 0;
    padding: 0.7rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
  }
  .mon-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }
  .monitors h2 {
    margin: 0 0 0.3rem;
    font-size: 1rem;
  }
  button.ghost {
    background: none;
    border: 1px solid var(--border);
    color: var(--fg-muted);
    font-size: 0.8rem;
  }
  .mon-form {
    align-items: flex-end;
  }
  .mon-form label {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    font-size: 0.78rem;
    color: var(--fg-subtle);
  }
  .mon-form label.grow {
    flex: 1;
    min-width: 8rem;
  }
  .mon-form input,
  .mon-form select {
    width: 8rem;
  }
  .mon-form label.grow input {
    width: 100%;
  }
  .mon-list {
    list-style: none;
    padding: 0;
    margin: 0.6rem 0 0;
  }
  .mon-list li {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    padding: 0.35rem 0.4rem;
    border-bottom: 1px solid var(--border);
    font-size: 0.9rem;
  }
  .mon-list li.firing {
    background: color-mix(in srgb, var(--danger) 9%, transparent);
  }
  .mon-state {
    padding: 0.05rem 0.5rem;
    border-radius: 999px;
    font-size: 0.74rem;
    font-weight: 600;
    background: color-mix(in srgb, var(--ok) 18%, transparent);
    color: var(--ok);
    min-width: 3.5rem;
    text-align: center;
  }
  .mon-state.firing {
    background: color-mix(in srgb, var(--danger) 18%, transparent);
    color: var(--danger);
  }
  .mon-actual {
    color: var(--fg-muted);
    font-variant-numeric: tabular-nums;
  }
  .mon-deliveries,
  .drift {
    display: flex;
    flex-wrap: wrap;
    gap: 0.6rem;
    align-items: center;
    margin-top: 0.6rem;
    font-size: 0.82rem;
  }
  .webhooks {
    margin-top: 0.8rem;
    border-top: 1px solid var(--border);
    padding-top: 0.6rem;
  }
  .webhooks summary {
    cursor: pointer;
    font-weight: 550;
    font-size: 0.92rem;
  }
  .linkbtn {
    background: none;
    border: none;
    color: var(--fg-subtle);
    cursor: pointer;
    padding: 0 0 0 0.3rem;
    font-size: 0.78rem;
    text-decoration: underline;
  }
  .linkbtn:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .err {
    color: var(--danger);
  }
  .ok {
    color: var(--ok);
  }
  .muted {
    font-size: 0.8rem;
    color: var(--fg-subtle);
    margin: 0.5rem 0 0.2rem;
  }
</style>
