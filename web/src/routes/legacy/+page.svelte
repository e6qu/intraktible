<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- What this workspace still runs on a retired path. Retiring a path stops
     nothing that is live and changes no recorded decision; the stricter rule
     applies at the next deployment or approval. Each entry names its owner,
     what keeps working, what will be refused, and the step that replaces it. -->
<script lang="ts">
  import { onMount } from 'svelte';
  import Badge from '#lib/Badge.svelte';
  import EmptyState from '#lib/EmptyState.svelte';
  import Skeleton from '#lib/Skeleton.svelte';
  import { listLegacyDependencies, type LegacyDependency } from '#lib/api';
  import { legacyGroups, legacyNext, legacySubject, legacyWhere } from '#lib/legacy';
  import { appHref } from '#lib/paths';

  const key = '';
  let items = $state<LegacyDependency[]>([]);
  let loading = $state(true);
  let error = $state('');

  async function load() {
    loading = true;
    error = '';
    try {
      items = await listLegacyDependencies(key);
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      loading = false;
    }
  }
  onMount(load);

  const groups = $derived(legacyGroups(items));
</script>

<main>
  <div class="head">
    <div>
      <h1>Retired paths</h1>
      <p class="lede">
        Three older ways of doing things have been replaced. Nothing here has stopped: what is live
        keeps serving and every recorded decision replays unchanged. The stricter rule applies the
        next time each of these is deployed or approved, so the step is best taken before then.
      </p>
    </div>
    <button onclick={load} disabled={loading} title="Re-read the list">Reload</button>
  </div>

  {#if loading}
    <Skeleton rows={4} />
  {:else if error}
    <p class="err" role="alert">Could not load the list: {error}</p>
  {:else if groups.length === 0}
    <EmptyState
      icon="check"
      title="Nothing in this workspace runs on a retired path"
      hint="Every live AI node runs a governed release, every approved model records where it came from, and no deployment splits traffic."
    />
  {:else}
    {#each groups as group (group.kind)}
      <section data-testid={`legacy-${group.kind}`}>
        <h2>{group.title} <Badge tone="warn">{group.items.length}</Badge></h2>
        <p class="muted">{group.replacedBy}</p>
        <ul class="entries">
          {#each group.items as item, index (`${group.kind}-${index}`)}
            {const subject = $derived(legacySubject(item))}
            {const next = $derived(legacyNext(item))}
            <li>
              <div class="entry-head">
                <a class="subject" href={appHref(subject.href)}>{subject.label}</a>
                <span class="where">{legacyWhere(item)}</span>
                {#if item.owner}<span class="owner">owner <b>{item.owner}</b></span>{/if}
              </div>
              <dl>
                <dt>Keeps working</dt>
                <dd>{item.keeps}</dd>
                <dt>Will be refused</dt>
                <dd>{item.stops}</dd>
                <dt>What to do</dt>
                <dd>
                  {item.step}
                  <a class="next" href={appHref(next.href)}>{next.label} →</a>
                </dd>
              </dl>
            </li>
          {/each}
        </ul>
      </section>
    {/each}
  {/if}
</main>

<style>
  main {
    max-width: 64rem;
    margin: 2rem auto;
    padding: 0 1.25rem;
  }
  .head {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 1rem;
  }
  .lede {
    max-width: 62rem;
    color: var(--fg-muted);
  }
  section {
    margin-top: 1.6rem;
  }
  .entries {
    display: grid;
    gap: 0.7rem;
    margin: 0.6rem 0 0;
    padding: 0;
    list-style: none;
  }
  .entries li {
    padding: 0.8rem 1rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
  }
  .entry-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.8rem;
  }
  .subject {
    font-weight: 600;
  }
  .where,
  .owner {
    color: var(--fg-muted);
    font-size: 0.85rem;
  }
  .owner {
    margin-left: auto;
  }
  dl {
    display: grid;
    grid-template-columns: 9rem 1fr;
    gap: 0.3rem 1rem;
    margin: 0.6rem 0 0;
    font-size: 0.9rem;
  }
  dt {
    color: var(--fg-muted);
  }
  dd {
    margin: 0;
  }
  .next {
    margin-left: 0.4rem;
    white-space: nowrap;
  }
  .err {
    color: var(--danger);
  }
  @media (max-width: 640px) {
    dl {
      grid-template-columns: 1fr;
    }
    .owner {
      margin-left: 0;
    }
  }
</style>
