<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!--
  Says whether the actor a key is about to be minted for is entitled to it. A
  key is only issued to an active member of the workspace, at or below the
  membership's role, so the form shows where the actor stands before the
  request is refused, and an administrator can grant or raise the membership
  in place. Shared by every surface that mints keys.
-->
<script lang="ts">
  import { onMount } from 'svelte';
  import { user } from '#lib/session';
  import { appHref } from '#lib/paths';
  import {
    listMemberships,
    grantMembership,
    changeMembershipRole,
    ROLES,
    type Role,
    type TenancyMembership
  } from '#lib/api';

  let { actor, role }: { actor: string; role: Role } = $props();

  let memberships = $state<TenancyMembership[] | null>(null);
  let error = $state('');
  let busy = $state(false);

  const name = $derived(actor.trim());
  const place = $derived($user ? `${$user.org}/${$user.workspace}` : '');
  const member = $derived(
    memberships?.find((m) => m.actor === name && m.status !== 'removed') ?? null
  );
  const exceeds = $derived(member !== null && ROLES.indexOf(member.role) < ROLES.indexOf(role));

  async function load() {
    if (!$user) return;
    memberships = await listMemberships('', $user.org, $user.workspace);
  }

  async function run(command: (org: string, workspace: string) => Promise<unknown>) {
    if (busy || !$user) return;
    busy = true;
    error = '';
    try {
      await command($user.org, $user.workspace);
      await load();
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      busy = false;
    }
  }

  onMount(() => {
    load().catch((e: unknown) => {
      error = e instanceof Error ? e.message : String(e);
    });
  });
</script>

{#if error}
  <p class="holder error" role="alert">{error}</p>
{:else if name && memberships}
  <p class="holder" data-testid="key-holder-membership">
    {#if !member}
      <code>{name}</code> has no membership of <code>{place}</code>, and a key is only minted for a
      member.
      <button
        type="button"
        class="link"
        disabled={busy}
        onclick={() => void run((org, ws) => grantMembership('', org, ws, name, role))}
      >
        Grant {role} membership
      </button>
    {:else if member.status === 'suspended'}
      The membership of <code>{name}</code> is suspended; its keys are refused until it is resumed
      under <a href={appHref('/tenancy')}>Tenancy</a>.
    {:else if exceeds}
      <code>{name}</code> is a member as {member.role}, which a {role} key would exceed.
      <button
        type="button"
        class="link"
        disabled={busy}
        onclick={() => void run((org, ws) => changeMembershipRole('', org, ws, name, role))}
      >
        Change the membership to {role}
      </button>
    {:else}
      <code>{name}</code> is a member of <code>{place}</code> as {member.role}.
    {/if}
  </p>
{/if}

<style>
  .holder {
    margin: 0.4rem 0 0;
    color: var(--fg-muted);
    font-size: 0.85rem;
  }
  .holder.error {
    color: var(--danger);
  }
  .link {
    padding: 0;
    border: none;
    background: none;
    color: var(--accent-text);
    font: inherit;
    text-decoration: underline;
    cursor: pointer;
  }
  .link:disabled {
    cursor: progress;
    opacity: 0.6;
  }
</style>
