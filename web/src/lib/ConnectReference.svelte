<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!--
  The reference a Connect node fetches through, with what that reference is
  served from in each environment. A reference is a provider (served from the
  version deployed in the decision's environment) or a connector no provider
  binds (served in the sandbox only). The same rules are enforced by the
  backend when the node runs; this shows them while the flow is being drawn.
-->
<script lang="ts">
  import { onMount } from 'svelte';
  import {
    listConnectors,
    listProviders,
    PROVIDER_ENVIRONMENTS,
    type Connector,
    type ProviderView
  } from '#lib/api';

  let { value, onchange }: { value: string; onchange: (next: string) => void } = $props();

  let providers = $state<ProviderView[]>([]);
  let connectors = $state<Connector[]>([]);
  let loaded = $state(false);
  let error = $state('');

  onMount(async () => {
    try {
      [providers, connectors] = await Promise.all([listProviders(''), listConnectors('')]);
      loaded = true;
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    }
  });

  const providerNames = $derived([...new Set(providers.map((p) => p.name))].sort());
  const boundDefinitions = $derived(
    new Map(
      providers.flatMap((p) =>
        Object.values(p.bindings).map((b) => [b.connector, p.name] as [string, string])
      )
    )
  );
  const unbound = $derived(
    connectors
      .map((c) => c.name)
      .filter((name) => !boundDefinitions.has(name) && !providerNames.includes(name))
      .sort()
  );

  // serving says, per environment, which version of the named provider holds it.
  const serving = $derived(
    PROVIDER_ENVIRONMENTS.map((environment) => {
      for (const p of providers) {
        if (p.name !== value) continue;
        const stage = Object.entries(p.deployments).find(([e]) => e === environment)?.[1];
        if (stage === 'deployed' || stage === 'paused') {
          return { environment, text: `v${p.version} ${stage}`, served: stage === 'deployed' };
        }
      }
      return { environment, text: 'not deployed', served: false };
    })
  );
</script>

<label>
  connector <input
    {value}
    oninput={(e) => onchange(e.currentTarget.value)}
    aria-label="connector"
    list="connect-references"
  />
</label>
<datalist id="connect-references">
  {#each providerNames as name (name)}<option value={name}>provider</option>{/each}
  {#each unbound as name (name)}<option value={name}>connector, sandbox only</option>{/each}
</datalist>
{#if error}
  <p class="note refused" role="alert">Could not load providers and connectors: {error}</p>
{:else if loaded && value}
  {#if providerNames.includes(value)}
    <p class="note" data-testid="connect-reference-status">
      Provider.
      {#each serving as s (s.environment)}
        <span class={{ refused: !s.served }}>{s.environment}: {s.text}</span>
      {/each}
    </p>
  {:else if boundDefinitions.has(value)}
    <p class="note refused" data-testid="connect-reference-status">
      This definition is bound by the provider {boundDefinitions.get(value)}. Name the provider: a
      fetch by the definition's own name is refused.
    </p>
  {:else if connectors.some((c) => c.name === value)}
    <p class="note" data-testid="connect-reference-status">
      A connector no provider binds. It is served in the sandbox only; a staging or production
      decision that reaches this node fails until a provider binds and deploys it.
    </p>
  {:else}
    <p class="note refused" data-testid="connect-reference-status">
      No provider or connector has this name.
    </p>
  {/if}
{/if}

<style>
  .note {
    margin: 0.2rem 0 0.4rem;
    color: var(--fg-muted);
    font-size: 0.78rem;
    line-height: 1.4;
  }
  .note span {
    display: inline-block;
    margin-right: 0.5rem;
  }
  .refused {
    color: var(--danger);
  }
</style>
