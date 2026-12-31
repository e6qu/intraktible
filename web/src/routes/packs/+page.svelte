<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- Solution packs. A pack is a versioned bundle of flows: first party (it
     ships in the server) or published (signed by a publisher the operator
     trusts). Installing one publishes nothing. Each flow is imported as a
     draft with a changeset in review, and this page shows where each of those
     changesets stands. -->
<script lang="ts">
  import { onMount } from 'svelte';
  import EmptyState from '#lib/EmptyState.svelte';
  import Skeleton from '#lib/Skeleton.svelte';
  import Badge from '#lib/Badge.svelte';
  import { appHref } from '#lib/paths';
  import { roleAtLeast } from '#lib/roles';
  import { user } from '#lib/session';
  import { toast } from '#lib/toast';
  import type { Tone } from '#lib/badge';
  import {
    listPackCatalog,
    listPackPublishers,
    listPacks,
    registerFirstPartyPack,
    definePack,
    planPack,
    applyPack,
    retirePack,
    ApiError,
    type PackCatalogEntry,
    type PackChange,
    type PackDifference,
    type PackPlan,
    type PackPublisher,
    type PackStatus
  } from '#lib/api';

  const key = '';

  let catalog = $state<PackCatalogEntry[]>([]);
  let publishers = $state<PackPublisher[]>([]);
  let packs = $state<PackStatus[]>([]);
  let loading = $state(true);
  let error = $state('');
  let forbidden = $state(false);
  let busy = $state('');

  // The plan being previewed, and the action it would be applied with.
  let plan = $state<PackPlan | null>(null);
  let planAction = $state<'install' | 'upgrade' | 'rollback'>('install');

  // The pack whose retirement is being confirmed, and why.
  let retiring = $state('');
  let reason = $state('');

  // A published pack's signed document, pasted in.
  let signedDocument = $state('');

  function msg(e: unknown): string {
    return e instanceof Error ? e.message : String(e);
  }

  async function load() {
    error = '';
    forbidden = false;
    try {
      const [c, p, all] = await Promise.all([
        listPackCatalog(key),
        listPackPublishers(key),
        listPacks(key)
      ]);
      catalog = c;
      publishers = p;
      packs = all;
    } catch (e) {
      if (e instanceof ApiError && e.status === 403) forbidden = true;
      else error = msg(e);
    } finally {
      loading = false;
    }
  }

  // run performs one action, reports it, and reloads what the page shows.
  async function run(what: string, action: () => Promise<string>) {
    if (busy) return;
    busy = what;
    try {
      toast.success(await action());
      await load();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      busy = '';
    }
  }

  function opened(changes: PackChange[]): string {
    const proposed = changes.filter((c) => c.action === 'proposed').length;
    if (proposed === 0) return 'the workspace already runs this content; nothing was proposed';
    return `${proposed} changeset${proposed === 1 ? '' : 's'} opened for review`;
  }

  function statusOf(name: string): PackStatus | undefined {
    return packs.find((p) => p.name === name);
  }

  // A first-party pack is registered in the workspace, then installed.
  async function installFirstParty(entry: PackCatalogEntry) {
    await run(`install-${entry.name}`, async () => {
      const registered = await registerFirstPartyPack(key, entry.name);
      const applied = await applyPack(key, entry.name, 'install', registered.version);
      return `Installed ${entry.title}: ${opened(applied.changes)}.`;
    });
  }

  async function preview(name: string, version: number, action: typeof planAction) {
    if (busy) return;
    busy = `plan-${name}-${version}`;
    try {
      plan = await planPack(key, name, version);
      planAction = action;
    } catch (e) {
      toast.error(msg(e));
    } finally {
      busy = '';
    }
  }

  async function applyPlan() {
    const p = plan;
    if (!p) return;
    await run(`apply-${p.name}`, async () => {
      const applied = await applyPack(key, p.name, planAction, p.version);
      plan = null;
      return `${p.name} v${p.version}: ${opened(applied.changes)}.`;
    });
  }

  async function confirmRetire() {
    const name = retiring;
    if (!name || !reason.trim()) return;
    await run(`retire-${name}`, async () => {
      await retirePack(key, name, reason.trim());
      retiring = '';
      reason = '';
      return `Stopped tracking ${name}. Its flows are unchanged.`;
    });
  }

  async function register() {
    let signed: unknown;
    try {
      signed = JSON.parse(signedDocument) as unknown;
    } catch (e) {
      toast.error(`The signed document is not valid JSON: ${msg(e)}`);
      return;
    }
    await run('register', async () => {
      const registered = await definePack(key, signed);
      signedDocument = '';
      return `Registered ${registered.name} v${registered.version}.`;
    });
  }

  // How a version relates to the installed one.
  function actionFor(pack: PackStatus, version: number): typeof planAction | null {
    if (pack.installed === 0) return 'install';
    if (version > pack.installed) return 'upgrade';
    if (version < pack.installed) return 'rollback';
    return null;
  }

  const ACTION_LABELS = new Map<string, string>([
    ['install', 'Install'],
    ['upgrade', 'Upgrade to'],
    ['rollback', 'Roll back to']
  ]);

  const CHANGESET_TONES = new Map<string, Tone>([
    ['draft', 'neutral'],
    ['in_review', 'warn'],
    ['changes_requested', 'danger'],
    ['approved', 'info'],
    ['publishing', 'info'],
    ['published', 'ok']
  ]);

  function changeLabel(c: PackChange): string {
    if (c.action === 'unchanged') return `already matched v${c.base_version}`;
    if (c.changeset_state === 'published') return `published as v${c.published_version}`;
    return (c.changeset_state ?? 'proposed').replace('_', ' ');
  }

  function describe(d: PackDifference): string {
    return `${d.kind.replace('_', ' ')}: ${d.object}`;
  }

  const canEdit = $derived(roleAtLeast($user?.role, 'editor'));
  const canOperate = $derived(roleAtLeast($user?.role, 'operator'));

  onMount(load);
</script>

<svelte:head><title>Solution packs · intraktible</title></svelte:head>

{#snippet changes(list: PackChange[])}
  <ul class="changes">
    {#each list as c (c.slug)}
      <li data-testid="pack-change">
        <a href={appHref(`/engine/${c.flow_id}`)}>{c.slug}</a>
        <span data-testid="pack-change-state">
          <Badge
            tone={c.action === 'unchanged'
              ? 'neutral'
              : (CHANGESET_TONES.get(c.changeset_state ?? '') ?? 'neutral')}
          >
            {changeLabel(c)}
          </Badge>
        </span>
      </li>
    {/each}
  </ul>
{/snippet}

<main class="page-shell" data-testid="packs-page">
  <header class="page-head">
    <div>
      <p class="eyebrow">Ecosystem</p>
      <h1>Solution packs</h1>
      <p class="lede">
        A pack is a versioned bundle of flows. Installing one publishes nothing: each flow is
        imported as a draft and a changeset is opened for review, exactly as if you had authored it.
        A flow goes live when someone other than the installer approves and publishes its changeset.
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
      hint="You do not have access to solution packs in this workspace."
    />
  {:else}
    <section class="panel" aria-label="First-party packs" data-testid="pack-catalog">
      <div class="section-head">
        <div>
          <p class="eyebrow">Start here</p>
          <h2>First-party packs</h2>
          <p class="muted">
            These ship with the server. Each is one or more complete flows you can install, review,
            and then change like any other flow.
          </p>
        </div>
      </div>
      <div class="grid">
        {#each catalog as entry (entry.name)}
          {const status = $derived(statusOf(entry.name))}
          <article class="card" data-testid={`catalog-pack-${entry.name}`}>
            <h3>{entry.title}</h3>
            <p class="muted">{entry.description}</p>
            <div class="chips">
              {#each [...new Set(entry.flows.flatMap((f) => f.node_types))] as nt (nt)}
                <span class="chip">{nt}</span>
              {/each}
            </div>
            {#if status && status.installed > 0}
              <p>
                <span data-testid="catalog-pack-state">
                  <Badge tone="ok">installed v{status.installed}</Badge>
                </span>
              </p>
              {@render changes(status.changes)}
            {:else}
              <button
                disabled={!!busy || !canEdit}
                title={!canEdit ? 'Requires the editor role' : undefined}
                data-testid={`install-pack-${entry.name}`}
                onclick={() => void installFirstParty(entry)}
              >
                {busy === `install-${entry.name}` ? 'Installing…' : 'Install'}
              </button>
            {/if}
          </article>
        {/each}
      </div>
    </section>

    <section class="panel" aria-label="Packs in this workspace">
      <div class="section-head">
        <div>
          <p class="eyebrow">This workspace</p>
          <h2>Registered packs</h2>
        </div>
      </div>
      {#if packs.length === 0}
        <EmptyState
          title="No packs"
          hint="Install a first-party pack above, or register a published one below."
        />
      {:else}
        <ul class="cards">
          {#each packs as pack (pack.name)}
            <li class="card" data-testid="pack-row">
              <div class="row">
                <strong>{pack.name}</strong>
                <span data-testid="pack-installed">
                  {#if pack.installed > 0}
                    <Badge tone="ok">installed v{pack.installed}</Badge>
                  {:else}
                    <Badge tone="neutral">not installed</Badge>
                  {/if}
                </span>
              </div>
              {#if pack.installed > 0}
                {@render changes(pack.changes)}
              {/if}
              <table class="versions">
                <thead>
                  <tr>
                    <th>Version</th><th>Trusted on</th><th>Manifest</th><th>Flows</th><th></th>
                  </tr>
                </thead>
                <tbody>
                  {#each pack.versions as v (v.version)}
                    {const action = $derived(actionFor(pack, v.version))}
                    <tr>
                      <td>v{v.version} · {v.title}</td>
                      <td>
                        {#if v.origin === 'builtin'}
                          ships with the server
                        {:else}
                          signature of <strong>{v.publisher}</strong>
                        {/if}
                      </td>
                      <td class="mono" title={`sha256: ${v.digest}`}>{v.digest.slice(0, 12)}…</td>
                      <td>{v.flows.map((f) => f.slug).join(', ')}</td>
                      <td class="actions">
                        {#if action && canEdit}
                          <button
                            class="secondary"
                            disabled={!!busy}
                            onclick={() => void preview(pack.name, v.version, action)}
                          >
                            {ACTION_LABELS.get(action)} v{v.version}…
                          </button>
                        {/if}
                      </td>
                    </tr>
                  {/each}
                </tbody>
              </table>

              {#if plan && plan.name === pack.name}
                <div class="plan" data-testid="pack-plan">
                  <h3>
                    {ACTION_LABELS.get(planAction)} v{plan.version}: what would be proposed
                  </h3>
                  {#each plan.flows as f (f.slug)}
                    <div class="plan-flow" data-testid="pack-plan-flow">
                      <p>
                        <strong>{f.slug}</strong> —
                        {#if f.action === 'unchanged'}
                          the published flow already matches; nothing is proposed.
                        {:else if !f.exists}
                          a new flow.
                        {:else if f.base_version === 0}
                          the flow exists with no published version; its content is proposed.
                        {:else}
                          {f.proposed.length} change{f.proposed.length === 1 ? '' : 's'} against published
                          v{f.base_version}.
                        {/if}
                      </p>
                      {#if f.exists && f.base_version > 0 && f.proposed.length > 0}
                        <ul class="diff">
                          {#each f.proposed as d (d.kind + d.object)}<li>{describe(d)}</li>{/each}
                        </ul>
                      {/if}
                      {#if f.drift.length > 0}
                        <p class="warn" data-testid="pack-plan-drift">
                          This flow was changed in the workspace since the installed version of the
                          pack shipped it. The proposal replaces these changes:
                        </p>
                        <ul class="diff">
                          {#each f.drift as d (d.kind + d.object)}<li>{describe(d)}</li>{/each}
                        </ul>
                      {/if}
                    </div>
                  {/each}
                  {#if plan.dropped.length > 0}
                    <p class="muted">
                      Not part of v{plan.version} and left as they are: {plan.dropped.join(', ')}.
                    </p>
                  {/if}
                  <div class="actions">
                    <button disabled={!!busy} onclick={() => void applyPlan()}>
                      {ACTION_LABELS.get(planAction)} v{plan.version}
                    </button>
                    <button type="button" class="text-btn" onclick={() => (plan = null)}>
                      Cancel
                    </button>
                  </div>
                </div>
              {/if}

              {#if pack.installed > 0 && canOperate}
                {#if retiring === pack.name}
                  <form
                    class="action-form"
                    data-testid="pack-retire-form"
                    onsubmit={(e) => {
                      e.preventDefault();
                      void confirmRetire();
                    }}
                  >
                    <label>
                      Why the workspace stops tracking this pack
                      <input bind:value={reason} aria-label="Reason" />
                    </label>
                    <p class="muted">
                      The flows it proposed, their versions, and their open changesets stay as they
                      are.
                    </p>
                    <div class="actions">
                      <button disabled={!!busy || !reason.trim()}>Confirm retire</button>
                      <button type="button" class="text-btn" onclick={() => (retiring = '')}>
                        Cancel
                      </button>
                    </div>
                  </form>
                {:else}
                  <div class="actions">
                    <button
                      class="text-btn"
                      disabled={!!busy}
                      onclick={() => {
                        retiring = pack.name;
                        reason = '';
                      }}
                    >
                      Retire
                    </button>
                  </div>
                {/if}
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </section>

    <section class="panel" aria-label="Published packs">
      <div class="section-head">
        <div>
          <p class="eyebrow">From a publisher</p>
          <h2>Register a published pack</h2>
          <p class="muted">
            A published pack is registered only when its signature verifies against a key this
            deployment's operator configured. Nothing on this page adds a key.
          </p>
        </div>
      </div>
      {#if publishers.length === 0}
        <p class="muted" data-testid="pack-publishers">
          No publisher is trusted on this deployment, so no published pack can be registered. The
          operator trusts one with <code>INTRAKTIBLE_PACK_PUBLISHER_KEYS</code>.
        </p>
      {:else}
        <ul class="publishers" data-testid="pack-publishers">
          {#each publishers as p (p.publisher)}
            <li>
              <strong>{p.publisher}</strong>
              <span class="mono" title={`key sha256: ${p.fingerprint}`}>
                {p.fingerprint.slice(0, 16)}…
              </span>
            </li>
          {/each}
        </ul>
        {#if canEdit}
          <form
            class="inline-form"
            aria-label="Register a published pack"
            onsubmit={(e) => {
              e.preventDefault();
              void register();
            }}
          >
            <label>
              Signed pack document (the output of <code>intraktible packs sign</code>)
              <textarea rows="6" bind:value={signedDocument} aria-label="Signed pack document"
              ></textarea>
            </label>
            <button disabled={busy === 'register' || !signedDocument.trim()}>Register pack</button>
          </form>
        {/if}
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
  h3 {
    margin: 0 0 0.3rem;
    font-size: 1.05rem;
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
  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(18rem, 1fr));
    gap: 0.8rem;
    margin-top: 0.8rem;
  }
  .cards {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 0.6rem;
  }
  .card {
    padding: 0.8rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
  }
  .chips {
    display: flex;
    flex-wrap: wrap;
    gap: 0.3rem;
    margin: 0.5rem 0;
  }
  .chip {
    padding: 0.05rem 0.4rem;
    border: 1px solid var(--border);
    border-radius: 999px;
    font: 0.72rem var(--font-mono);
    color: var(--fg-muted);
  }
  .changes,
  .publishers {
    list-style: none;
    margin: 0.5rem 0;
    padding: 0;
    display: grid;
    gap: 0.3rem;
    font-size: 0.88rem;
  }
  .changes li,
  .publishers li {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }
  .versions {
    width: 100%;
    margin-top: 0.5rem;
    font-size: 0.88rem;
  }
  .actions {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
    justify-content: flex-end;
  }
  .plan,
  .action-form {
    margin-top: 0.7rem;
    padding-top: 0.7rem;
    border-top: 1px dashed var(--border);
    display: grid;
    gap: 0.4rem;
  }
  .plan-flow p {
    margin: 0.2rem 0;
  }
  .diff {
    margin: 0.2rem 0 0.4rem;
    padding-left: 1.4rem;
    font: 0.82rem var(--font-mono);
  }
  .warn {
    color: var(--danger);
    font-size: 0.88rem;
  }
  .muted {
    color: var(--fg-muted);
    font-size: 0.85rem;
  }
  .mono {
    font: 0.82rem var(--font-mono);
  }
  .action-form label,
  .inline-form label {
    display: grid;
    gap: 0.2rem;
    font-size: 0.85rem;
  }
  .inline-form {
    display: grid;
    gap: 0.6rem;
    margin-top: 0.6rem;
  }
  .error {
    color: var(--danger);
  }
</style>
