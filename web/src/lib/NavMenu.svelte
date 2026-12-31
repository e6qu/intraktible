<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- One job in the header navigation: a button that opens the destinations a
     persona has under that job. The list is a native popover, so it opens above
     the header whatever clips the bar, and the browser handles Escape, an
     outside click, and where focus goes next. -->
<script lang="ts">
  import Icon from '#lib/Icon.svelte';
  import { appHref } from '#lib/paths';
  import type { NavGroup } from '#lib/persona';

  let { group, current }: { group: NavGroup; current: (href: string) => boolean } = $props();

  const menuID = $derived(`nav-${group.id}`);
  const here = $derived(group.items.find((item) => current(item.href)));
  let button = $state<HTMLButtonElement | null>(null);
  let menu = $state<HTMLUListElement | null>(null);

  // A popover sits in the top layer with no relation to its button, so it is
  // placed under the button before it is shown: from the button's left edge, or
  // from its right edge when the button is in the right half of the viewport.
  function place(event: ToggleEvent): void {
    if (event.newState !== 'open' || !button || !menu) return;
    const anchor = button.getBoundingClientRect();
    const fromLeft = anchor.left + anchor.width / 2 < window.innerWidth / 2;
    menu.style.top = `${anchor.bottom + 6}px`;
    menu.style.left = fromLeft ? `${Math.max(8, anchor.left)}px` : 'auto';
    menu.style.right = fromLeft ? 'auto' : `${Math.max(8, window.innerWidth - anchor.right)}px`;
  }
</script>

<svelte:window onresize={() => menu?.hidePopover()} />

<button
  bind:this={button}
  type="button"
  class={['navlink', 'navmenu', { active: here !== undefined }]}
  popovertarget={menuID}
  title={group.label}
  data-testid={`nav-group-${group.id}`}
>
  <Icon name={group.icon} size={16} />
  <span class="navlabel">{group.label}</span>
  <span class="caret"><Icon name="chevron-down" size={12} /></span>
</button>
<ul bind:this={menu} id={menuID} popover="auto" class="menu" onbeforetoggle={place}>
  {#each group.items as item (item.href)}
    <li>
      <a
        href={appHref(item.href)}
        class={{ active: current(item.href) }}
        aria-current={current(item.href) ? 'page' : undefined}
        onclick={() => menu?.hidePopover()}
      >
        <Icon name={item.icon} size={16} />
        {item.label}
      </a>
    </li>
  {/each}
</ul>

<style>
  .navmenu {
    border: none;
    background: none;
    font-family: inherit;
    cursor: pointer;
  }
  .caret {
    display: inline-flex;
    margin-left: -0.15rem;
    opacity: 0.7;
  }
  .menu {
    position: fixed;
    inset: auto;
    margin: 0;
    min-width: 12rem;
    max-width: calc(100vw - 16px);
    padding: 0.35rem;
    list-style: none;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
    color: var(--fg);
    box-shadow: var(--shadow, 0 8px 24px rgb(0 0 0 / 0.18));
  }
  .menu a {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.45rem 0.6rem;
    border-radius: var(--radius-sm);
    color: var(--fg-muted);
    font-size: 0.9rem;
    font-weight: 500;
    white-space: nowrap;
  }
  .menu a:hover,
  .menu a:focus-visible {
    background: var(--surface-2);
    color: var(--fg);
    text-decoration: none;
  }
  .menu a.active {
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    color: var(--accent-ink);
  }
  @media (max-width: 560px) {
    .caret {
      display: none;
    }
  }
</style>
