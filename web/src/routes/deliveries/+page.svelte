<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- Outbound delivery. A channel is an endpoint the platform sends to: alerts
     are broadcast to every active channel that subscribes to them, and a named
     channel also receives durable deliveries of retained artifacts, such as an
     issued adverse-action notice. This page manages the channels and shows
     what each delivery did: every attempt, the provider's signed receipt, and
     the reason one was given up on. -->
<script lang="ts">
  import { onMount } from 'svelte';
  import EmptyState from '#lib/EmptyState.svelte';
  import Skeleton from '#lib/Skeleton.svelte';
  import Badge from '#lib/Badge.svelte';
  import Copyable from '#lib/Copyable.svelte';
  import RelativeTime from '#lib/RelativeTime.svelte';
  import { deliveryTone } from '#lib/badge';
  import { appHref } from '#lib/paths';
  import { roleAtLeast } from '#lib/roles';
  import { user } from '#lib/session';
  import { toast } from '#lib/toast';
  import {
    listWebhooks,
    subscribeWebhook,
    deleteWebhook,
    pauseWebhook,
    resumeWebhook,
    listDeliveries,
    redriveDelivery,
    ADVERSE_ACTION_DELIVERY_KIND,
    type Delivery,
    type DeliveryStatus,
    type Webhook
  } from '#lib/api';

  const key = '';

  let channels = $state<Webhook[]>([]);
  let deliveries = $state<Delivery[]>([]);
  let loading = $state(true);
  let error = $state('');
  let busy = $state('');
  let status = $state<DeliveryStatus | ''>('');

  // New channel form.
  let name = $state('');
  let url = $state('');
  let note = $state('');
  let receiptKey = $state('');
  let maxAttempts = $state(6);

  // The channel whose pause is being confirmed, and why.
  let pausing = $state('');
  let reason = $state('');

  function msg(e: unknown): string {
    return e instanceof Error ? e.message : String(e);
  }

  async function load() {
    error = '';
    try {
      const [c, d] = await Promise.all([
        listWebhooks(key),
        listDeliveries(key, status ? { status } : {})
      ]);
      channels = c;
      deliveries = d;
    } catch (e) {
      error = msg(e);
    } finally {
      loading = false;
    }
  }

  // run performs one action, reports it, and reloads what the page shows.
  async function run(what: string, done: string, action: () => Promise<unknown>) {
    if (busy) return;
    busy = what;
    try {
      await action();
      toast.success(done);
      await load();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      busy = '';
    }
  }

  async function addChannel() {
    if (!url.trim()) return;
    await run('add', 'Channel added', async () => {
      await subscribeWebhook(key, url.trim(), note.trim(), {
        name: name.trim(),
        receiptKey: receiptKey.trim(),
        maxAttempts
      });
      name = '';
      url = '';
      note = '';
      receiptKey = '';
    });
  }

  async function confirmPause() {
    const id = pausing;
    if (!id || !reason.trim()) return;
    await run(`pause-${id}`, 'Channel paused', async () => {
      await pauseWebhook(key, id, reason.trim());
      pausing = '';
      reason = '';
    });
  }

  async function retire(c: Webhook) {
    const what = c.name ? `the channel “${c.name}”` : 'this channel';
    if (
      !confirm(
        `Retire ${what}? Nothing is sent to it again, its name is not reused, and deliveries waiting on it are dead-lettered.`
      )
    ) {
      return;
    }
    await run(`retire-${c.webhook_id}`, 'Channel retired', () => deleteWebhook(key, c.webhook_id));
  }

  // What a delivery's status claims, in words: accepted is the endpoint's
  // answer, delivered is the provider's signed statement.
  function meaning(d: Delivery): string {
    switch (d.status) {
      case 'pending':
        return d.attempts.length === 0
          ? 'Waiting for its first attempt.'
          : `Attempt ${d.attempts.length} of ${d.max_attempts} did not succeed; waiting to retry.`;
      case 'accepted':
        return 'The endpoint accepted it. No signed receipt says it reached the recipient.';
      case 'delivered':
        return 'The provider signed a receipt that it was delivered.';
      case 'failed':
        return 'The provider signed a receipt that it failed.';
      case 'dead_lettered':
        return d.dead_letter_reason ?? 'No further attempt will be made.';
    }
  }

  function attemptLine(a: Delivery['attempts'][number]): string {
    if (!a.finished_at) return 'in flight';
    const code = a.status ? `HTTP ${a.status}` : '';
    return [a.outcome, code, a.error].filter(Boolean).join(' · ');
  }

  const canOperate = $derived(roleAtLeast($user?.role, 'operator'));
  const canEdit = $derived(roleAtLeast($user?.role, 'editor'));

  onMount(load);
</script>

<svelte:head><title>Deliveries · intraktible</title></svelte:head>

<main class="page-shell" data-testid="deliveries-page">
  <header class="page-head">
    <div>
      <p class="eyebrow">Ecosystem</p>
      <h1>Deliveries</h1>
      <p class="lede">
        A channel is an endpoint the platform sends to. Alerts are broadcast to every active
        channel. A channel with a name also takes durable deliveries: the platform sends the exact
        retained bytes, retries an endpoint that is down, and gives up after the channel's attempt
        limit. A delivery is <strong>accepted</strong> when the endpoint answers, and
        <strong>delivered</strong> only when the provider behind it signs a receipt.
      </p>
    </div>
    <button class="secondary" disabled={loading} onclick={() => void load()}>Reload</button>
  </header>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if loading}
    <Skeleton rows={8} />
  {:else}
    <section class="panel" aria-label="Channels">
      <div class="section-head">
        <div>
          <p class="eyebrow">Where</p>
          <h2>Channels</h2>
        </div>
      </div>
      {#if channels.length === 0}
        <EmptyState title="No channels" hint="Add the first channel below." />
      {:else}
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th>Channel</th><th>Endpoint</th><th>State</th><th>Receipts</th>
                <th>Attempt limit</th><th>Last send</th><th></th>
              </tr>
            </thead>
            <tbody>
              {#each channels as c (c.webhook_id)}
                <tr data-testid="channel-row">
                  <td>
                    {#if c.name}<strong>{c.name}</strong>{:else}<span class="muted">
                        alerts only
                      </span>{/if}
                    {#if c.note}<div class="muted">{c.note}</div>{/if}
                  </td>
                  <td class="mono">{c.url}</td>
                  <td>
                    <span data-testid="channel-stage">
                      <Badge tone={c.stage === 'active' ? 'ok' : 'warn'} title={c.paused_reason}>
                        {c.stage}
                      </Badge>
                    </span>
                    {#if c.paused_reason}<div class="muted">{c.paused_reason}</div>{/if}
                  </td>
                  <td>
                    {#if c.receipt_key}
                      <Badge tone="info" title={c.receipt_key}>signed</Badge>
                    {:else}
                      <span class="muted" title="No receipt key: deliveries stop at accepted.">
                        none
                      </span>
                    {/if}
                  </td>
                  <td>{c.max_attempts}</td>
                  <td>
                    {#if c.last_delivery_at}
                      <RelativeTime value={c.last_delivery_at} />
                      {#if !c.last_ok}
                        <div class="detail">{c.last_error || `HTTP ${c.last_status}`}</div>
                      {/if}
                    {:else}—{/if}
                  </td>
                  <td class="actions">
                    {#if canOperate && c.stage === 'active'}
                      <button
                        class="secondary"
                        disabled={!!busy}
                        onclick={() => {
                          pausing = c.webhook_id;
                          reason = '';
                        }}
                      >
                        Pause
                      </button>
                    {:else if canOperate}
                      <button
                        class="secondary"
                        disabled={!!busy}
                        onclick={() =>
                          void run(`resume-${c.webhook_id}`, 'Channel resumed', () =>
                            resumeWebhook(key, c.webhook_id)
                          )}
                      >
                        Resume
                      </button>
                    {/if}
                    {#if canEdit}
                      <button class="text-btn" disabled={!!busy} onclick={() => void retire(c)}>
                        Retire
                      </button>
                    {/if}
                  </td>
                </tr>
                {#if pausing === c.webhook_id}
                  <tr>
                    <td colspan="7">
                      <form
                        class="action-form"
                        data-testid="channel-pause-form"
                        onsubmit={(e) => {
                          e.preventDefault();
                          void confirmPause();
                        }}
                      >
                        <label>
                          Why the channel is being paused
                          <input bind:value={reason} aria-label="Reason" />
                        </label>
                        <div class="actions">
                          <button disabled={!!busy || !reason.trim()}>Confirm pause</button>
                          <button type="button" class="text-btn" onclick={() => (pausing = '')}>
                            Cancel
                          </button>
                        </div>
                      </form>
                    </td>
                  </tr>
                {/if}
              {/each}
            </tbody>
          </table>
        </div>
      {/if}

      {#if canEdit}
        <form
          class="inline-form"
          aria-label="Add a channel"
          onsubmit={(e) => {
            e.preventDefault();
            void addChannel();
          }}
        >
          <h3>Add a channel</h3>
          <div class="grid2">
            <label>
              Name (needed to address deliveries to it; kept for good)
              <input bind:value={name} placeholder="mail-house" aria-label="Channel name" />
            </label>
            <label>
              Endpoint URL
              <input bind:value={url} placeholder="https://…" aria-label="Endpoint URL" />
            </label>
          </div>
          <label>Note<input bind:value={note} placeholder="optional" aria-label="Note" /></label>
          <div class="grid2">
            <label>
              Receipt key (base64 Ed25519 public key of the provider; optional)
              <input bind:value={receiptKey} aria-label="Receipt key" />
            </label>
            <label>
              Attempts before a delivery is dead-lettered
              <input
                type="number"
                min="1"
                max="12"
                bind:value={maxAttempts}
                aria-label="Attempt limit"
              />
            </label>
          </div>
          <button disabled={busy === 'add' || !url.trim()}>Add channel</button>
        </form>
      {/if}
    </section>

    <section class="panel" aria-label="Deliveries">
      <div class="section-head">
        <div>
          <p class="eyebrow">What was sent</p>
          <h2>Durable deliveries</h2>
          <p class="muted">
            Opened by the platform feature that retains the artifact. Nothing here is typed in: an
            attempt is recorded by the worker that made it, and a receipt only after its signature
            verifies against the channel's key.
          </p>
        </div>
        <label class="filter">
          Status
          <select bind:value={status} onchange={() => void load()} aria-label="Delivery status">
            <option value="">all</option>
            <option value="pending">pending</option>
            <option value="accepted">accepted</option>
            <option value="delivered">delivered</option>
            <option value="failed">failed</option>
            <option value="dead_lettered">dead-lettered</option>
          </select>
        </label>
      </div>
      {#if deliveries.length === 0}
        <EmptyState
          title="No deliveries"
          hint="Issue an adverse-action notice through a channel from a declined decision."
        />
      {:else}
        <ul class="cards">
          {#each deliveries as d (d.delivery_id)}
            <li class="card" data-testid="delivery-card">
              <div class="row">
                <span>
                  {#if d.kind === ADVERSE_ACTION_DELIVERY_KIND}
                    <strong>Adverse-action notice</strong> for decision
                    <a href={appHref(`/decisions/${d.ref}`)}>{d.ref}</a>
                  {:else}
                    <strong>{d.kind}</strong> {d.ref}
                  {/if}
                  → <strong>{d.channel}</strong>
                </span>
                <span data-testid="delivery-status">
                  <Badge tone={deliveryTone(d.status)}>{d.status.replace('_', '-')}</Badge>
                </span>
              </div>
              <p class="muted">{meaning(d)}</p>
              <p class="muted">
                <Copyable value={d.delivery_id} label="delivery id" /> · opened
                <RelativeTime value={d.requested_at} /> by {d.requested_by} ·
                <span class="mono" title={`${d.hash_algo}: ${d.content_hash}`}>
                  {d.content_hash.slice(0, 16)}…
                </span>
                {#if d.redrive_of}· redrive of <span class="mono">{d.redrive_of}</span>{/if}
                {#if d.redriven_by}· redriven as <span class="mono">{d.redriven_by}</span>{/if}
              </p>
              {#if d.attempts.length > 0}
                <ol class="attempts">
                  {#each d.attempts as a (a.attempt)}
                    <li>
                      <RelativeTime value={a.started_at} /> — {attemptLine(a)}
                    </li>
                  {/each}
                </ol>
              {/if}
              {#each d.receipts ?? [] as r (r.provider_reference + r.occurred_at)}
                <p class="receipt">
                  Receipt: <strong>{r.status}</strong> at {r.occurred_at.slice(0, 19)}Z, provider
                  reference <span class="mono">{r.provider_reference}</span>
                </p>
              {/each}
              {#if canOperate && !d.redriven_by && (d.status === 'dead_lettered' || d.status === 'failed')}
                <div class="actions">
                  <button
                    class="secondary"
                    disabled={!!busy}
                    onclick={() =>
                      void run(`redrive-${d.delivery_id}`, 'Delivery reopened', () =>
                        redriveDelivery(key, d.delivery_id)
                      )}
                  >
                    Redrive
                  </button>
                </div>
              {/if}
            </li>
          {/each}
        </ul>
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
  .actions {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .card .actions {
    margin-top: 0.5rem;
  }
  .muted {
    color: var(--fg-muted);
    font-size: 0.85rem;
  }
  .mono {
    font: 0.82rem var(--font-mono);
  }
  .action-form,
  .inline-form {
    display: grid;
    gap: 0.5rem;
  }
  .inline-form {
    margin-top: 1rem;
    padding-top: 1rem;
    border-top: 1px solid var(--border);
  }
  .action-form label,
  .inline-form label,
  .filter {
    display: grid;
    gap: 0.2rem;
    font-size: 0.85rem;
  }
  .grid2 {
    display: grid;
    grid-template-columns: repeat(2, 1fr);
    gap: 0.6rem;
  }
  .attempts {
    margin: 0.4rem 0 0;
    padding-left: 1.4rem;
    font-size: 0.85rem;
  }
  .receipt {
    margin: 0.4rem 0 0;
    font-size: 0.85rem;
  }
  .detail {
    color: var(--danger);
    font-size: 0.8rem;
    max-width: 28rem;
  }
  .error {
    color: var(--danger);
  }
</style>
