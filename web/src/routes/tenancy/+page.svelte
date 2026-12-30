<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- Admin surface: tenant administration. The deployment's operator creates
     organizations, sets their quotas and binds sign-on domains to workspaces; an
     organization's administrators run its workspaces and their memberships. Every
     state here governs access: a suspended workspace or membership is refused on
     its next request, and a quota at its limit refuses the metered work. -->
<script lang="ts">
  import { onMount } from 'svelte';
  import EmptyState from '#lib/EmptyState.svelte';
  import Skeleton from '#lib/Skeleton.svelte';
  import Badge from '#lib/Badge.svelte';
  import CodeSnippet from '#lib/CodeSnippet.svelte';
  import { user } from '#lib/session';
  import {
    listOrganizations,
    createOrganization,
    organizationAction,
    configureOrganization,
    organizationUsage,
    listWorkspaces,
    createWorkspace,
    workspaceAction,
    configureWorkspace,
    workspaceUsage,
    listMemberships,
    grantMembership,
    revokeMembership,
    suspendMembership,
    resumeMembership,
    changeMembershipRole,
    listSSOBindings,
    createSSOBinding,
    removeSSOBinding,
    isRoleForbidden,
    type TenancyOrganization,
    type TenancyWorkspace,
    type TenancyMembership,
    type TenancyRole,
    type TenancySSOBinding,
    type TenancyMeter,
    type TenancyUsage
  } from '#lib/api';

  const key = '';
  const ROLES: TenancyRole[] = ['viewer', 'operator', 'editor', 'approver', 'admin'];

  // The operator of the deployment sees every organization. Everyone else
  // administers the organization they are signed in to, or only their own
  // workspace when they are not one of the organization's administrators.
  let operator = $state(false);
  let orgs = $state<TenancyOrganization[]>([]);
  let selectedOrg = $state('');
  let orgAdmin = $state(true);
  let workspaces = $state<TenancyWorkspace[]>([]);
  let selectedWorkspace = $state('');
  let memberships = $state<TenancyMembership[]>([]);
  let bindings = $state<TenancySSOBinding[]>([]);
  let period = $state('');
  let orgUsage = $state<TenancyUsage | null>(null);
  let workspaceUsages = $state<TenancyUsage[]>([]);
  let loading = $state(true);
  let error = $state('');
  let forbidden = $state(false);
  let busy = $state('');

  // Create-org form.
  let newOrgKey = $state('');
  let newOrgDisplay = $state('');
  let newOrgAdmin = $state('');
  // Quota forms: 0 is no limit.
  let orgQuota = $state({ workspaces: 0, decisions: 0, artifacts: 0 });
  let wsQuota = $state({ decisions: 0, artifacts: 0 });
  // Create-workspace form.
  let newWsKey = $state('');
  let newWsDisplay = $state('');
  // Grant-membership form.
  let newMember = $state('');
  let newMemberRole = $state<TenancyRole>('viewer');
  // Sign-on binding form.
  let newBinding = $state({
    provider: '',
    domain: '',
    workspace: '',
    role: 'viewer' as TenancyRole
  });
  // The just-created org's one-time admin secret.
  let revealed = $state<{ org: string; keyId: string; secret: string } | null>(null);

  const organization = $derived(orgs.find((org) => org.key === selectedOrg));
  const workspace = $derived(workspaces.find((ws) => ws.key === selectedWorkspace));
  const selectedUsage = $derived(workspaceUsages.find((u) => u.workspace === selectedWorkspace));
  const orgBindings = $derived(bindings.filter((binding) => binding.org_key === selectedOrg));

  function msg(e: unknown): string {
    return e instanceof Error ? e.message : String(e);
  }

  function usageOf(ws: string): TenancyUsage | undefined {
    return workspaceUsages.find((u) => u.workspace === ws);
  }

  // A quota with a limit that its use has reached: the metered work is refused.
  function atLimit(value: TenancyMeter): boolean {
    return value.limit > 0 && value.used >= value.limit;
  }

  function reasonFor(what: string): string {
    return (window.prompt(`Reason for ${what}`) ?? '').trim();
  }

  // act runs one administrative command, then reloads what it may have changed.
  async function act(tag: string, command: () => Promise<unknown>, reload: () => Promise<void>) {
    if (busy) return;
    error = '';
    busy = tag;
    try {
      await command();
      await reload();
    } catch (e) {
      error = msg(e);
    } finally {
      busy = '';
    }
  }

  async function load() {
    loading = true;
    error = '';
    forbidden = false;
    try {
      try {
        orgs = await listOrganizations(key);
        operator = true;
        bindings = await listSSOBindings(key);
      } catch (e) {
        if (!isRoleForbidden(e)) throw e;
        operator = false;
        orgs = [];
        bindings = [];
      }
      if (selectedOrg === '') selectedOrg = operator ? (orgs[0]?.key ?? '') : ($user?.org ?? '');
      await loadOrganization();
    } catch (e) {
      error = msg(e);
    } finally {
      loading = false;
    }
  }

  // loadOrganization reads the selected organization's workspaces and usage.
  // A caller who administers only their own workspace is shown that one.
  async function loadOrganization() {
    workspaces = [];
    workspaceUsages = [];
    orgUsage = null;
    memberships = [];
    if (!selectedOrg) return;
    try {
      workspaces = await listWorkspaces(key, selectedOrg);
      const usage = await organizationUsage(key, selectedOrg);
      period = usage.period;
      orgUsage = usage.organization;
      workspaceUsages = usage.workspaces;
      orgAdmin = true;
    } catch (e) {
      if (!isRoleForbidden(e)) throw e;
      orgAdmin = false;
      selectedWorkspace = $user?.workspace ?? '';
    }
    if (orgAdmin && !workspaces.some((ws) => ws.key === selectedWorkspace)) {
      // The caller's own workspace when it is one of these, else the first that exists.
      const live = workspaces.filter((ws) => ws.status !== 'deleted');
      selectedWorkspace = (live.find((ws) => ws.key === $user?.workspace) ?? live[0])?.key ?? '';
    }
    const config = organization?.config;
    orgQuota = {
      workspaces: config?.max_workspaces ?? 0,
      decisions: config?.max_decisions_per_month ?? 0,
      artifacts: config?.max_artifacts ?? 0
    };
    await loadWorkspace();
  }

  async function loadWorkspace() {
    memberships = [];
    if (!selectedOrg || !selectedWorkspace) return;
    wsQuota = {
      decisions: workspace?.config.max_decisions_per_month ?? 0,
      artifacts: workspace?.config.max_artifacts ?? 0
    };
    try {
      memberships = await listMemberships(key, selectedOrg, selectedWorkspace);
      if (!orgAdmin) {
        const usage = await workspaceUsage(key, selectedOrg, selectedWorkspace);
        period = usage.period;
        workspaceUsages = [usage.workspace];
      }
    } catch (e) {
      if (!isRoleForbidden(e)) throw e;
      forbidden = !orgAdmin;
    }
  }

  async function selectOrg(org: string) {
    selectedOrg = org;
    selectedWorkspace = '';
    await guarded(loadOrganization);
  }

  async function selectWorkspace(ws: string) {
    selectedWorkspace = ws;
    await guarded(loadWorkspace);
  }

  async function guarded(read: () => Promise<void>) {
    error = '';
    try {
      await read();
    } catch (e) {
      error = msg(e);
    }
  }

  async function createOrg() {
    if (!newOrgKey.trim() || !newOrgDisplay.trim() || !newOrgAdmin.trim()) return;
    await act(
      'create-org',
      async () => {
        const created = await createOrganization(key, {
          key: newOrgKey.trim(),
          display: newOrgDisplay.trim(),
          config: {},
          admin_actor: newOrgAdmin.trim()
        });
        revealed = {
          org: created.org_key,
          keyId: created.admin_key_id,
          secret: created.admin_key_secret
        };
        selectedOrg = created.org_key;
        selectedWorkspace = '';
        newOrgKey = '';
        newOrgDisplay = '';
        newOrgAdmin = '';
      },
      load
    );
  }

  async function orgLifecycle(org: string, action: 'suspend' | 'resume' | 'delete') {
    const reason = action === 'resume' ? '' : reasonFor(`${action} on ${org}`);
    if (action !== 'resume' && !reason) return;
    await act(`org-${action}-${org}`, () => organizationAction(key, org, action, reason), load);
  }

  async function saveOrgQuota() {
    await act(
      'org-quota',
      () =>
        configureOrganization(key, selectedOrg, {
          max_workspaces: orgQuota.workspaces,
          max_decisions_per_month: orgQuota.decisions,
          max_artifacts: orgQuota.artifacts
        }),
      load
    );
  }

  async function createWs() {
    if (!selectedOrg || !newWsKey.trim() || !newWsDisplay.trim()) return;
    await act(
      'create-ws',
      async () => {
        await createWorkspace(key, selectedOrg, {
          key: newWsKey.trim(),
          display: newWsDisplay.trim(),
          config: {}
        });
        selectedWorkspace = newWsKey.trim();
        newWsKey = '';
        newWsDisplay = '';
      },
      loadOrganization
    );
  }

  async function wsLifecycle(ws: string, action: 'suspend' | 'resume' | 'delete') {
    const reason = action === 'resume' ? '' : reasonFor(`${action} on ${ws}`);
    if (action !== 'resume' && !reason) return;
    await act(
      `ws-${action}-${ws}`,
      () => workspaceAction(key, selectedOrg, ws, action, reason),
      loadOrganization
    );
  }

  async function saveWsQuota() {
    await act(
      'ws-quota',
      () =>
        configureWorkspace(key, selectedOrg, selectedWorkspace, {
          max_decisions_per_month: wsQuota.decisions,
          max_artifacts: wsQuota.artifacts
        }),
      loadOrganization
    );
  }

  async function grant() {
    if (!selectedWorkspace || !newMember.trim()) return;
    await act(
      'grant',
      async () => {
        await grantMembership(key, selectedOrg, selectedWorkspace, newMember.trim(), newMemberRole);
        newMember = '';
      },
      loadWorkspace
    );
  }

  async function memberAction(actor: string, action: 'suspend' | 'resume' | 'revoke') {
    const reason = action === 'resume' ? '' : reasonFor(`${action} of ${actor}`);
    if (action !== 'resume' && !reason) return;
    await act(
      `${action}-${actor}`,
      () =>
        action === 'suspend'
          ? suspendMembership(key, selectedOrg, selectedWorkspace, actor, reason)
          : action === 'resume'
            ? resumeMembership(key, selectedOrg, selectedWorkspace, actor)
            : revokeMembership(key, selectedOrg, selectedWorkspace, actor, reason),
      loadWorkspace
    );
  }

  async function setRole(actor: string, role: TenancyRole) {
    await act(
      `role-${actor}`,
      () => changeMembershipRole(key, selectedOrg, selectedWorkspace, actor, role),
      loadWorkspace
    );
  }

  async function bind() {
    const provider = newBinding.provider.trim();
    const domain = newBinding.domain.trim().toLowerCase();
    if (!provider || !domain || !newBinding.workspace) return;
    await act(
      'bind',
      async () => {
        await createSSOBinding(key, {
          provider,
          domain,
          org_key: selectedOrg,
          workspace: newBinding.workspace,
          default_role: newBinding.role
        });
        newBinding = { provider: '', domain: '', workspace: '', role: 'viewer' };
      },
      load
    );
  }

  async function unbind(binding: TenancySSOBinding) {
    const reason = reasonFor(`removing the ${binding.provider} binding of ${binding.domain}`);
    if (!reason) return;
    await act(
      `unbind-${binding.provider}-${binding.domain}`,
      () => removeSSOBinding(key, binding.provider, binding.domain, reason),
      load
    );
  }

  onMount(load);
</script>

<svelte:head><title>Tenancy · intraktible</title></svelte:head>

<!-- One quota: what is used of its limit. A limit of 0 is no limit, so there
     is no bar to fill; at the limit the metered work is refused, and the meter
     says so in words as well as colour. -->
{#snippet meter(label: string, value: TenancyMeter | undefined)}
  {#if value}
    <div class="meter" data-testid="meter" data-quota={label}>
      <div class="figures">
        <span>{label}</span>
        <span>
          <b>{value.used.toLocaleString()}</b>
          {value.limit > 0 ? `of ${value.limit.toLocaleString()}` : '· no limit'}
        </span>
      </div>
      {#if value.limit > 0}
        <div
          class={['bar', { full: atLimit(value) }]}
          role="meter"
          aria-label={label}
          aria-valuemin="0"
          aria-valuemax={value.limit}
          aria-valuenow={Math.min(value.used, value.limit)}
        >
          <i style={`width:${Math.min(100, (value.used / value.limit) * 100)}%`}></i>
        </div>
        {#if atLimit(value)}<Badge tone="danger">at its limit: new work is refused</Badge>{/if}
      {/if}
    </div>
  {/if}
{/snippet}

<main class="page-shell" data-testid="tenancy-page">
  <header class="page-head">
    <div>
      <p class="eyebrow">Admin</p>
      <h1>Tenant administration</h1>
      <p class="lede">
        Organizations, their workspaces, and who may act in each. What is set here is enforced: a
        suspended organization, workspace or membership is refused on its next request, with its
        queued work held until it is resumed, and a quota at its limit refuses new decisions or
        model artifacts.
      </p>
    </div>
    <button class="secondary" disabled={loading} onclick={() => void load()}>Reload</button>
  </header>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if loading}
    <Skeleton rows={8} />
  {:else if forbidden}
    <EmptyState
      title="Restricted to administrators"
      hint="Tenant administration is for the deployment's operator and for administrators of an organization or a workspace."
    />
  {:else}
    {#if revealed}
      <div class="panel reveal" data-testid="org-admin-secret">
        <h2>Organization created — save this credential now</h2>
        <p>
          This is the only time the administrator key for <b>{revealed.org}</b> is shown. Store it in
          a secret manager and unset any bootstrap key.
        </p>
        <CodeSnippet code={`admin key id:  ${revealed.keyId}\nadmin secret:  ${revealed.secret}`} />
        <button class="text-btn" onclick={() => (revealed = null)}>I have stored it safely</button>
      </div>
    {/if}

    <div class="split">
      <section class="panel" aria-label="Organizations">
        <div class="section-head">
          <div>
            <p class="eyebrow">{operator ? 'Deployment' : 'Your organization'}</p>
            <h2>{operator ? 'Organizations' : selectedOrg}</h2>
          </div>
          {#if period}<span class="muted">usage for {period} (UTC)</span>{/if}
        </div>
        {#if operator}
          {#if orgs.length === 0}
            <EmptyState title="No organizations" hint="Create the first organization below." />
          {:else}
            <ul class="cards">
              {#each orgs as org (org.key)}
                <li class={['card', { on: selectedOrg === org.key }]}>
                  <button class="card-head" onclick={() => void selectOrg(org.key)}>
                    <strong>{org.display}</strong>
                    <Badge tone={org.status === 'active' ? 'ok' : 'danger'}>{org.status}</Badge>
                  </button>
                  <p class="muted">
                    <code>{org.key}</code>{org.reason ? ` · ${org.reason}` : ''}
                  </p>
                  <div class="row-actions">
                    {#if org.status === 'active'}
                      <button
                        class="text-btn"
                        disabled={!!busy}
                        onclick={() => void orgLifecycle(org.key, 'suspend')}
                      >
                        Suspend
                      </button>
                    {:else if org.status === 'suspended'}
                      <button
                        class="text-btn"
                        disabled={!!busy}
                        onclick={() => void orgLifecycle(org.key, 'resume')}
                      >
                        Resume
                      </button>
                    {/if}
                    {#if org.status !== 'deleted'}
                      <button
                        class="text-btn danger-btn"
                        disabled={!!busy}
                        title="Refused while any of its workspaces is not deleted"
                        onclick={() => void orgLifecycle(org.key, 'delete')}
                      >
                        Delete
                      </button>
                    {/if}
                  </div>
                </li>
              {/each}
            </ul>
          {/if}
        {/if}

        {#if orgUsage}
          <div data-testid="org-usage">
            <h3>{selectedOrg} against its quotas</h3>
            <div class="meters">
              {@render meter('Workspaces', orgUsage.workspaces)}
              {@render meter('Decisions this month', orgUsage.decisions_per_month)}
              {@render meter('Model artifacts', orgUsage.artifacts)}
            </div>
          </div>
        {/if}

        {#if operator && organization && organization.status !== 'deleted'}
          <form
            class="quota-form"
            aria-label="Organization quotas"
            onsubmit={(e) => {
              e.preventDefault();
              void saveOrgQuota();
            }}
          >
            <label>
              Max workspaces
              <input type="number" min="0" bind:value={orgQuota.workspaces} />
            </label>
            <label>
              Max decisions / month
              <input type="number" min="0" bind:value={orgQuota.decisions} />
            </label>
            <label>
              Max artifacts
              <input type="number" min="0" bind:value={orgQuota.artifacts} />
            </label>
            <button disabled={!!busy} title="0 is no limit">Set quotas</button>
          </form>
        {/if}

        {#if operator}
          <form
            class="inline-form"
            onsubmit={(e) => {
              e.preventDefault();
              void createOrg();
            }}
          >
            <h3>Create organization</h3>
            <label>Key<input bind:value={newOrgKey} placeholder="acme" /></label>
            <label>Display name<input bind:value={newOrgDisplay} placeholder="Acme Corp" /></label>
            <label>
              First administrator<input bind:value={newOrgAdmin} placeholder="alice" />
            </label>
            <button disabled={!!busy}>Create & mint admin key</button>
          </form>
        {/if}
      </section>

      <section class="panel" aria-label="Workspaces">
        <div class="section-head">
          <div>
            <p class="eyebrow">{selectedOrg || 'select an organization'}</p>
            <h2>Workspaces</h2>
          </div>
        </div>
        {#if !selectedOrg}
          <EmptyState
            title="Select an organization"
            hint="Pick one on the left to manage its workspaces."
          />
        {:else if !orgAdmin}
          <p class="muted">
            You administer <code>{selectedWorkspace}</code>. The organization's other workspaces are
            run by the administrators of its <code>main</code> workspace.
          </p>
          <div class="meters">
            {@render meter('Decisions this month', selectedUsage?.decisions_per_month)}
            {@render meter('Model artifacts', selectedUsage?.artifacts)}
          </div>
        {:else if workspaces.length === 0}
          <EmptyState
            title="No workspaces"
            hint="Create the first workspace for this organization."
          />
        {:else}
          <ul class="cards">
            {#each workspaces as ws (ws.key)}
              <li class={['card', { on: selectedWorkspace === ws.key }]}>
                <button class="card-head" onclick={() => void selectWorkspace(ws.key)}>
                  <strong>{ws.display}</strong>
                  <Badge tone={ws.status === 'active' ? 'ok' : 'danger'}>{ws.status}</Badge>
                </button>
                <p class="muted"><code>{ws.key}</code>{ws.reason ? ` · ${ws.reason}` : ''}</p>
                {#if ws.status !== 'deleted'}
                  <div class="meters">
                    {@render meter('Decisions this month', usageOf(ws.key)?.decisions_per_month)}
                    {@render meter('Model artifacts', usageOf(ws.key)?.artifacts)}
                  </div>
                  <div class="row-actions">
                    {#if ws.status === 'active'}
                      <button
                        class="text-btn"
                        disabled={!!busy}
                        onclick={() => void wsLifecycle(ws.key, 'suspend')}
                      >
                        Suspend
                      </button>
                    {:else}
                      <button
                        class="text-btn"
                        disabled={!!busy}
                        onclick={() => void wsLifecycle(ws.key, 'resume')}
                      >
                        Resume
                      </button>
                    {/if}
                    <button
                      class="text-btn danger-btn"
                      disabled={!!busy}
                      title={ws.key === 'main'
                        ? 'The main workspace is deleted last'
                        : 'Its keys and sessions stop; the key is never reused'}
                      onclick={() => void wsLifecycle(ws.key, 'delete')}
                    >
                      Delete
                    </button>
                  </div>
                {/if}
              </li>
            {/each}
          </ul>
        {/if}

        {#if orgAdmin && workspace && workspace.status !== 'deleted'}
          <form
            class="quota-form"
            aria-label="Workspace quotas"
            onsubmit={(e) => {
              e.preventDefault();
              void saveWsQuota();
            }}
          >
            <label>
              {workspace.key}: max decisions / month
              <input type="number" min="0" bind:value={wsQuota.decisions} />
            </label>
            <label>
              {workspace.key}: max artifacts
              <input type="number" min="0" bind:value={wsQuota.artifacts} />
            </label>
            <button disabled={!!busy} title="0 is no limit">Set quotas</button>
          </form>
        {/if}

        {#if orgAdmin}
          <form
            class="inline-form"
            onsubmit={(e) => {
              e.preventDefault();
              void createWs();
            }}
          >
            <h3>Create workspace</h3>
            <label>Key<input bind:value={newWsKey} placeholder="west" /></label>
            <label>Display name<input bind:value={newWsDisplay} placeholder="West" /></label>
            <button disabled={!!busy || !selectedOrg}>Create workspace</button>
          </form>
        {/if}
      </section>
    </div>

    <section class="panel" aria-label="Memberships">
      <div class="section-head">
        <div>
          <p class="eyebrow">{selectedOrg}/{selectedWorkspace || '—'}</p>
          <h2>Memberships</h2>
        </div>
        <span class="muted">
          A credential acts with the lower of its own role and its membership's.
        </span>
      </div>
      {#if !selectedOrg || !selectedWorkspace}
        <EmptyState title="Select a workspace" hint="Pick a workspace to manage its memberships." />
      {:else if memberships.length === 0}
        <EmptyState title="No memberships" hint="Grant the first membership below." />
      {:else}
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th>Actor</th><th>Role</th><th>Status</th><th>Granted</th><th></th>
              </tr>
            </thead>
            <tbody>
              {#each memberships as m (m.actor)}
                <tr data-testid="membership" data-actor={m.actor}>
                  <td><code>{m.actor}</code></td>
                  <td>
                    {#if m.status === 'removed'}
                      {m.role}
                    {:else}
                      <select
                        aria-label={`role of ${m.actor}`}
                        value={m.role}
                        disabled={!!busy}
                        onchange={(e) =>
                          void setRole(m.actor, e.currentTarget.value as TenancyRole)}
                      >
                        {#each ROLES as r (r)}<option value={r}>{r}</option>{/each}
                      </select>
                    {/if}
                  </td>
                  <td>
                    <Badge
                      tone={m.status === 'active'
                        ? 'ok'
                        : m.status === 'suspended'
                          ? 'warn'
                          : 'danger'}
                    >
                      {m.status === 'removed' ? 'revoked' : m.status}
                    </Badge>
                    {#if m.reason && m.status !== 'active'}
                      <div class="muted">{m.reason}</div>
                    {/if}
                  </td>
                  <td>
                    {m.source.startsWith('sso:')
                      ? `by sign-on through ${m.source.slice(4)}`
                      : `by ${m.granted_by}`}
                  </td>
                  <td>
                    <div class="row-actions">
                      {#if m.status === 'active'}
                        <button
                          class="text-btn"
                          disabled={!!busy}
                          onclick={() => void memberAction(m.actor, 'suspend')}
                        >
                          Suspend
                        </button>
                      {:else if m.status === 'suspended'}
                        <button
                          class="text-btn"
                          disabled={!!busy}
                          onclick={() => void memberAction(m.actor, 'resume')}
                        >
                          Resume
                        </button>
                      {/if}
                      {#if m.status !== 'removed'}
                        <button
                          class="text-btn danger-btn"
                          disabled={!!busy}
                          onclick={() => void memberAction(m.actor, 'revoke')}
                        >
                          Revoke
                        </button>
                      {/if}
                    </div>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}

      <form
        class="inline-form"
        onsubmit={(e) => {
          e.preventDefault();
          void grant();
        }}
      >
        <h3>Grant membership</h3>
        <label>Actor<input bind:value={newMember} placeholder="carol" /></label>
        <label>
          Role
          <select bind:value={newMemberRole} aria-label="role to grant">
            {#each ROLES as r (r)}<option value={r}>{r}</option>{/each}
          </select>
        </label>
        <button disabled={!!busy || !selectedWorkspace}>Grant</button>
      </form>
    </section>

    {#if operator && selectedOrg}
      <section class="panel" aria-label="Sign-on bindings">
        <div class="section-head">
          <div>
            <p class="eyebrow">{selectedOrg}</p>
            <h2>Sign-on bindings</h2>
          </div>
          <span class="muted">
            A binding sends one provider's users with a verified address in an email domain to a
            workspace. Their first sign-on grants the membership.
          </span>
        </div>
        {#if orgBindings.length === 0}
          <EmptyState
            title="No sign-on bindings"
            hint="Without one, a provider's users land in the organization and workspace it is configured with."
          />
        {:else}
          <div class="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>Provider</th><th>Email domain</th><th>Workspace</th><th>Role</th><th></th>
                </tr>
              </thead>
              <tbody>
                {#each orgBindings as binding (binding.provider + '/' + binding.domain)}
                  <tr>
                    <td><code>{binding.provider}</code></td>
                    <td><code>{binding.domain}</code></td>
                    <td>{binding.workspace}</td>
                    <td>{binding.default_role}</td>
                    <td>
                      <button
                        class="text-btn danger-btn"
                        disabled={!!busy}
                        onclick={() => void unbind(binding)}
                      >
                        Remove
                      </button>
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
        <form
          class="binding-form"
          onsubmit={(e) => {
            e.preventDefault();
            void bind();
          }}
        >
          <label>Provider<input bind:value={newBinding.provider} placeholder="okta" /></label>
          <label>Email domain<input bind:value={newBinding.domain} placeholder="acme.com" /></label>
          <label>
            Workspace
            <select bind:value={newBinding.workspace} aria-label="binding workspace">
              <option value="" disabled>choose…</option>
              {#each workspaces.filter((ws) => ws.status !== 'deleted') as ws (ws.key)}
                <option value={ws.key}>{ws.key}</option>
              {/each}
            </select>
          </label>
          <label>
            Default role
            <select bind:value={newBinding.role} aria-label="binding role">
              {#each ROLES as r (r)}<option value={r}>{r}</option>{/each}
            </select>
          </label>
          <button disabled={!!busy}>Bind</button>
        </form>
      </section>
    {/if}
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
  .card-head {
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
  .split {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 1.2rem;
    align-items: start;
  }
  @media (max-width: 900px) {
    .split {
      grid-template-columns: 1fr;
    }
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
  .card.on {
    border-color: var(--accent);
  }
  .card-head {
    width: 100%;
    background: none;
    border: none;
    padding: 0;
    cursor: pointer;
    text-align: left;
    font: inherit;
    color: inherit;
  }
  .muted {
    color: var(--fg-muted);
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
  .error {
    color: var(--danger);
  }
  .reveal {
    border-color: var(--warn);
  }
  h3 {
    margin: 0;
    font-size: 1rem;
  }
  .meters {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(13rem, 1fr));
    gap: 0.8rem;
    margin: 0.6rem 0;
  }
  .meter {
    display: grid;
    gap: 0.25rem;
    font-size: 0.85rem;
  }
  .meter .figures {
    display: flex;
    justify-content: space-between;
    gap: 0.5rem;
    color: var(--fg-muted);
  }
  .meter .figures span:last-child {
    white-space: nowrap;
  }
  table {
    width: 100%;
    border-collapse: collapse;
  }
  th,
  td {
    padding: 0.45rem 0.6rem;
    border-bottom: 1px solid var(--border);
    text-align: left;
    vertical-align: middle;
  }
  th {
    color: var(--fg-subtle);
    font-size: 0.74rem;
    letter-spacing: 0.04em;
    text-transform: uppercase;
  }
  .meter .figures b {
    color: var(--fg);
    font-variant-numeric: tabular-nums;
  }
  .bar {
    height: 7px;
    overflow: hidden;
    border-radius: 999px;
    background: var(--surface-2);
  }
  .bar i {
    display: block;
    height: 100%;
    border-radius: 999px;
    background: var(--accent);
  }
  .bar.full i {
    background: var(--danger);
  }
  .quota-form {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(9rem, 1fr));
    gap: 0.6rem;
    align-items: end;
    margin-top: 0.6rem;
  }
  .quota-form label,
  .binding-form label {
    display: grid;
    gap: 0.2rem;
    font-size: 0.85rem;
  }
  .binding-form {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(10rem, 1fr));
    gap: 0.6rem;
    align-items: end;
    margin-top: 1rem;
    padding-top: 1rem;
    border-top: 1px solid var(--border);
  }
  .row-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
  }
</style>
