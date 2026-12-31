<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- The pages behind the single Models entry — the registry, governed training,
     and the model-risk inventory — as one row of sections, shown on each of
     them. Model risk is offered only to a role that can open it. -->
<script lang="ts">
  import { page } from '$app/state';
  import Icon from '#lib/Icon.svelte';
  import { appHref } from '#lib/paths';
  import { modelSectionsFor } from '#lib/persona';
  import { user } from '#lib/session';

  const sections = $derived(modelSectionsFor($user?.role));
  // The route id, not the pathname: it is the same under a base path.
  function current(href: string): boolean {
    return page.route.id === href;
  }
</script>

<nav aria-label="Models" class="sections" data-testid="model-sections">
  {#each sections as section (section.href)}
    <a
      href={appHref(section.href)}
      class={{ active: current(section.href) }}
      aria-current={current(section.href) ? 'page' : undefined}
    >
      <Icon name={section.icon} size={15} />
      {section.label}
    </a>
  {/each}
</nav>

<style>
  .sections {
    display: flex;
    gap: 0.25rem;
    margin-bottom: 1rem;
    border-bottom: 1px solid var(--border);
  }
  a {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.45rem 0.8rem;
    border-bottom: 2px solid transparent;
    margin-bottom: -1px;
    color: var(--fg-muted);
    font-size: 0.92rem;
    font-weight: 500;
    white-space: nowrap;
  }
  a:hover {
    color: var(--fg);
    text-decoration: none;
  }
  a.active {
    border-bottom-color: var(--accent);
    color: var(--accent-ink);
  }
</style>
