<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- The Deploy tab of a flow: what serves each environment, promotion and its
     policy, shadowing, four-eyes deployment requests, schedules, grants, and a
     structural diff between published versions. -->
<script lang="ts">
  import {
    deployVersion,
    rollbackDeploy,
    scheduleDeploy,
    cancelSchedule,
    listGrants,
    addGrant,
    revokeGrant,
    type ScheduledDeploy,
    type FlowGrant,
    promoteFlow,
    setPromotionPolicy,
    getShadow,
    setShadow,
    type ShadowState,
    type EnvShadow,
    requestDeployment,
    approveDeployment,
    rejectDeployment,
    type Flow,
    type PromotionStagePolicy,
    type Environment,
    isRoleForbidden
  } from '#lib/api';
  import { toast } from '#lib/toast';
  import { appHref } from '#lib/paths';
  import { legacySplits } from '#lib/deployments';
  import { diffGraphs, diffIsEmpty } from '#lib/diff';
  import Icon from '#lib/Icon.svelte';
  import CommentThread from '#lib/CommentThread.svelte';
  import { roleAtLeast } from '#lib/roles';
  import { ENVIRONMENTS, msg } from './shared';
  import { user } from '#lib/session';

  // schedules are the page's: its review queue reads them too, so the page loads
  // them and onschedules asks it to again. active is whether this tab is showing.
  // onaction tells the page an action started; onreload asks it to read the flow
  // again; onpolicy hands it the promotion policy the server accepted.
  let {
    flow,
    flowId,
    schedules,
    active,
    onaction,
    onreload,
    onpolicy,
    onschedules
  }: {
    flow: Flow;
    flowId: string;
    schedules: ScheduledDeploy[];
    active: boolean;
    onaction: () => void;
    onreload: () => Promise<void>;
    onpolicy: (policy: Record<string, PromotionStagePolicy>) => void;
    onschedules: () => Promise<void>;
  } = $props();

  // API calls authenticate via the session cookie (empty key -> no X-Api-Key header).
  const key = '';

  // Version diff (client-side structural compare of two published versions)
  let diffA = $state('');
  let diffB = $state('');
  function versionGraph(v: string) {
    const n = parseInt(v, 10);
    return flow?.versions.find((x) => x.version === n)?.graph;
  }
  let graphDiff = $derived.by(() => {
    const a = versionGraph(diffA);
    const b = versionGraph(diffB);
    return a && b ? diffGraphs(a, b) : null;
  });

  let depVersion = $state('');
  let depEnv = $state<Environment>('sandbox');
  let deploying = $state(false);

  function liveVersion(environment: string): number | undefined {
    // Lookup via entries (not a computed object index) to stay clear of the
    // detect-object-injection lint — the deployments map comes from JSON.
    const found = Object.entries(flow?.deployments ?? {}).find(([e]) => e === environment);
    return found?.[1]?.version;
  }

  const splits = $derived(legacySplits(flow?.deployments));

  async function submitDeploy() {
    onaction();
    if (!flow) return;
    const version = parseInt(depVersion, 10) || flow.latest;
    const body = { environment: depEnv, version };
    deploying = true;
    try {
      // Production is gated by four-eyes: propose for review instead of deploying.
      if (depEnv === 'production') {
        const r = await requestDeployment(key, flowId, body);
        toast.success(`Proposed v${version} for production (request ${r.request_id.slice(0, 8)})`);
      } else {
        await deployVersion(key, flowId, body);
        toast.success(`Deployed v${version} to ${depEnv}`);
      }
      await onreload();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      deploying = false;
    }
  }

  // rollback reverts an environment to its previous live version (instant rollback).
  async function rollback(environment: string) {
    // Rollback changes which version serves live traffic — confirm first (like promote).
    if (!confirm(`Roll back ${environment} to its previous live version?`)) return;
    onaction();
    deploying = true;
    try {
      await rollbackDeploy(key, flowId, environment);
      toast.success(`Rolled back ${environment} to the previous version`);
      await onreload();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      deploying = false;
    }
  }

  let schEnv = $state('sandbox');
  let schVersion = $state('');
  let schAt = $state('');
  let schUntil = $state('');
  let schBusy = $state(false);

  async function addSchedule() {
    onaction();
    schBusy = true;
    try {
      const body = {
        environment: schEnv,
        version: parseInt(schVersion, 10) || flow?.latest || 1,
        at: new Date(schAt).toISOString(),
        until: schUntil ? new Date(schUntil).toISOString() : undefined
      };
      if (schEnv === 'production') {
        const r = await requestDeployment(key, flowId, {
          ...body,
          environment: 'production'
        });
        toast.success(
          `Proposed scheduled production deploy for review (request ${r.request_id.slice(0, 8)})`
        );
        await onreload();
      } else {
        await scheduleDeploy(key, flowId, body);
        toast.success('Deploy scheduled');
      }
      schAt = '';
      schUntil = '';
      await onschedules();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      schBusy = false;
    }
  }
  async function dropSchedule(scheduleId: string) {
    if (!confirm('Cancel this scheduled deploy?')) return;
    try {
      await cancelSchedule(key, flowId, scheduleId);
      toast.success('Scheduled deploy cancelled');
      await onschedules();
    } catch (e) {
      toast.error(msg(e));
    }
  }

  // Per-flow access grants (admin).
  let grants = $state<FlowGrant[]>([]);
  let grantActor = $state('');
  let grantEnv = $state('*');
  let grantBusy = $state(false);
  let grantsLoaded = $state(false);
  let grantsForbidden = $state(false);
  let grantsError = $state('');
  async function loadGrants() {
    const requested = flowId;
    grantsLoaded = false;
    grantsForbidden = false;
    grantsError = '';
    if (!roleAtLeast($user?.role, 'admin')) {
      grants = [];
      grantsForbidden = true;
      return;
    }
    try {
      const g = await listGrants(key, flowId);
      if (flowId !== requested) return; // dropped: a newer flow loaded mid-request
      grants = g;
      grantsLoaded = true;
    } catch (e) {
      if (flowId !== requested) return;
      grants = [];
      if (isRoleForbidden(e)) grantsForbidden = true;
      else grantsError = msg(e);
    }
  }
  async function grant() {
    onaction();
    grantBusy = true;
    try {
      await addGrant(key, flowId, grantActor.trim(), grantEnv);
      grantActor = '';
      toast.success('Grant added');
      await loadGrants();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      grantBusy = false;
    }
  }
  async function ungrant(grantId: string) {
    if (!confirm('Revoke this access grant?')) return;
    try {
      await revokeGrant(key, flowId, grantId);
      toast.success('Grant revoked');
      await loadGrants();
    } catch (e) {
      toast.error(msg(e));
    }
  }

  let promoteFrom = $state('sandbox');
  let promoteTo = $state('staging');
  let promoteForce = $state(false);
  let promoting = $state(false);
  let policySaving = $state(false);

  function promotionPolicyFor(environment: string): PromotionStagePolicy {
    const found = Object.entries(flow?.promotion_policy ?? {}).find(([e]) => e === environment);
    return (
      found?.[1] ?? {
        require_assertions: true,
        require_no_firing_monitors: true,
        allow_force: true,
        require_review: environment === 'production'
      }
    );
  }

  async function updatePromotionPolicy(environment: string, patch: Partial<PromotionStagePolicy>) {
    onaction();
    if (!flow) return;
    policySaving = true;
    try {
      const policy = Object.fromEntries(
        ENVIRONMENTS.map((e) => [
          e,
          {
            ...promotionPolicyFor(e),
            ...(e === environment ? patch : {}),
            ...(e === 'production' ? { require_review: true } : {})
          }
        ])
      ) as Record<string, PromotionStagePolicy>;
      const next = await setPromotionPolicy(key, flowId, policy);
      onpolicy(next);
      toast.success('Promotion policy saved');
    } catch (e) {
      toast.error(msg(e));
    } finally {
      policySaving = false;
    }
  }

  // --- Shadow deploys (evaluate a candidate version alongside live decisions) ---
  let shadow = $state<ShadowState>({ shadows: {}, report: {}, cohorts: {} });
  let shadowSaving = $state(false);
  let shadowLoaded = $state(false);
  let shadowError = $state('');
  async function loadShadow() {
    const requested = flowId;
    shadowLoaded = false;
    shadowError = '';
    try {
      const s = await getShadow(key, flowId);
      if (flowId !== requested) return; // dropped: a newer flow loaded mid-request
      shadow = s;
      shadowLoaded = true;
    } catch (e) {
      if (flowId === requested) {
        shadow = { shadows: {}, report: {}, cohorts: {} };
        shadowError = msg(e);
      }
    }
  }
  // Entries lookups (not computed indexing) to stay clear of detect-object-injection.
  function shadowVersionFor(environment: string): number {
    return Object.entries(shadow.shadows).find(([k]) => k === environment)?.[1] ?? 0;
  }
  function shadowReportFor(environment: string): EnvShadow | undefined {
    return Object.entries(shadow.report).find(([k]) => k === environment)?.[1];
  }
  function shadowCohortsFor(environment: string): EnvShadow[] {
    return Object.values(shadow.cohorts)
      .filter((cohort) => cohort.environment === environment)
      .sort(
        (a, b) =>
          (b.experiment_cohort ?? 0) - (a.experiment_cohort ?? 0) ||
          b.live_version - a.live_version ||
          b.shadow_version - a.shadow_version
      );
  }
  function championVersionFor(environment: string): number {
    const deployed = Object.entries(flow?.deployments ?? {}).find(([k]) => k === environment)?.[1]
      ?.version;
    return deployed ?? (environment === 'sandbox' ? (flow?.latest ?? 0) : 0);
  }
  async function updateShadow(environment: string, version: number) {
    onaction();
    shadowSaving = true;
    try {
      await setShadow(key, flowId, environment, version);
      toast.success(version ? `Shadowing v${version} in ${environment}` : `Shadow cleared`);
      await loadShadow();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      shadowSaving = false;
    }
  }

  async function submitPromote() {
    onaction();
    if (!flow) return;
    // Promotion changes which version serves live traffic — confirm before doing it.
    const intoProd = promoteTo === 'production';
    const verb = intoProd ? 'open a four-eyes deploy request for' : 'promote the live version to';
    if (!confirm(`Really ${verb} ${promoteTo}? (from ${promoteFrom})`)) {
      return;
    }
    promoting = true;
    try {
      const r = await promoteFlow(key, flowId, promoteFrom, promoteTo, promoteForce);
      toast.success(
        r.promoted
          ? `Promoted v${r.version} ${promoteFrom} → ${promoteTo}`
          : `Proposed v${r.version} for ${promoteTo} (request ${(r.request_id ?? '').slice(0, 8)})`
      );
      await onreload();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      promoting = false;
    }
  }

  // All deployment requests (newest first) — pending and decided stay visible so
  // the approval/rejection explanation persists with the request.
  let allRequests = $derived([...(flow?.deployment_requests ?? [])].reverse());

  // The reason is collected inline in the request row (not a native prompt()):
  // the four-eyes decision is the governance showcase moment, so it reads like
  // product. `deciding` names the one request whose row is in reason-entry mode.
  let deciding = $state<{ reqId: string; verb: 'approve' | 'reject' } | null>(null);
  let decideReason = $state('');
  function startDecide(reqId: string, verb: 'approve' | 'reject') {
    deciding = { reqId, verb };
    decideReason = '';
  }
  async function confirmDecide() {
    if (!deciding) return;
    const { reqId, verb } = deciding;
    const request = flow?.deployment_requests?.find((r) => r.request_id === reqId);
    onaction();
    try {
      if (verb === 'approve') {
        await approveDeployment(key, flowId, reqId, decideReason.trim());
        toast.success(
          request?.at ? 'Scheduled deployment approved' : 'Deployment approved and live'
        );
      } else {
        await rejectDeployment(key, flowId, reqId, decideReason.trim());
        toast.success('Deployment request rejected');
      }
      deciding = null;
      await onreload();
      // Approving a future production request creates its schedule in a separate
      // projection. Refresh that panel in the same action so the checker sees the
      // governed result immediately rather than a stale "(0)" count.
      if (verb === 'approve' && request?.at) await onschedules();
    } catch (e) {
      toast.error(msg(e));
    }
  }

  // Shadow state belongs to one flow and is read as one caller.
  $effect(() => {
    void flowId;
    void $user?.actor;
    void loadShadow();
  });

  // Grants are role-gated and the demo can switch actors without navigating.
  // Re-evaluate both flow and role so a promotion to admin loads the real state,
  // while a downgrade clears previously visible grants immediately.
  $effect(() => {
    void flowId;
    void $user?.role;
    void loadGrants();
  });

  // The version diff starts on the two most recent versions (by version number,
  // independent of array order), and returns there when a version is published.
  const publishedVersions = $derived(
    flow.versions
      .map((v) => v.version)
      .sort((x, y) => x - y)
      .join(',')
  );
  $effect(() => {
    const versions = publishedVersions.split(',').filter(Boolean);
    if (versions.length === 0) return;
    diffB = versions[versions.length - 1];
    diffA = versions[versions.length >= 2 ? versions.length - 2 : versions.length - 1];
  });
</script>

{#if active}
  <section class="deploy" data-testid="deploy-panel">
    <h2>Deployment</h2>
    <div class="live">
      <span class="exportlabel"><Icon name="check" size={15} /> Live</span>
      {#each ['sandbox', 'staging', 'production'] as e (e)}
        <span class="env">
          {e}:
          {#if liveVersion(e) !== undefined}<b>v{liveVersion(e)}</b>
            <button
              class="linkbtn"
              onclick={() => rollback(e)}
              disabled={deploying || !roleAtLeast($user?.role, 'editor')}
              title={!roleAtLeast($user?.role, 'editor')
                ? 'Requires the editor role'
                : 'Revert to the previous live version'}
            >
              rollback
            </button>{:else}<span class="muted">—</span>{/if}
        </span>
      {/each}
    </div>
    {#each splits as split (split.environment)}
      <p class="notice" data-testid="legacy-split" data-environment={split.environment}>
        {split.environment} still sends {split.pct}% of decisions to v{split.challenger} instead of v{split.version}.
        A deployment no longer splits traffic, so this ends at the next deployment to {split.environment}.
        To keep comparing the two versions,
        <a href={appHref('/experiments')}>start an experiment</a>.
      </p>
    {/each}
    <div class="row">
      <input
        bind:value={depVersion}
        placeholder={`version (default latest v${flow?.latest ?? '?'})`}
        aria-label="deploy version"
        size="22"
        inputmode="numeric"
      />
      <select bind:value={depEnv} aria-label="deploy environment">
        <option value="sandbox">sandbox</option>
        <option value="staging">staging</option>
        <option value="production">production (four-eyes)</option>
      </select>
      <button
        class="primary"
        onclick={submitDeploy}
        disabled={!flow || deploying || !roleAtLeast($user?.role, 'editor')}
        title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
        data-testid="deploy-submit"
      >
        {#if deploying}Working…{:else if depEnv === 'production'}Propose for review{:else}Deploy{/if}
      </button>
    </div>
    <p class="hint muted">
      Production deploys require maker-checker approval: proposing creates a request that a
      <em>different</em> user must approve. Compare versions through
      <a href={appHref('/experiments')}>governed experiments</a>, which provide stable subject
      cohorts, reached-treatment exposure, and outcome-backed promotion evidence.
    </p>

    <div class="row promote-row">
      <span class="exportlabel"><Icon name="split" size={14} /> Promote</span>
      <select bind:value={promoteFrom} aria-label="promote from">
        {#each ['sandbox', 'staging', 'production'] as e (e)}<option value={e}>
            {e}
          </option>{/each}
      </select>
      <span aria-hidden="true">→</span>
      <select bind:value={promoteTo} aria-label="promote to">
        {#each ['sandbox', 'staging', 'production'] as e (e)}<option value={e}>
            {e}
          </option>{/each}
      </select>
      <button
        class="primary"
        onclick={submitPromote}
        disabled={!flow || promoting || !roleAtLeast($user?.role, 'editor')}
        title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
        data-testid="promote-submit"
      >
        {promoting ? 'Working…' : promoteTo === 'production' ? 'Promote (review)' : 'Promote'}
      </button>
      <label class="force">
        <input type="checkbox" bind:checked={promoteForce} aria-label="force promote" /> force
      </label>
      <span class="hint muted">
        ships the live version up the chain; blocked if monitors are firing (prod via review).
      </span>
    </div>
    <details class="promotion-policy" data-testid="promotion-policy">
      <summary><Icon name="shield" size={15} /> Promotion policy</summary>
      <div class="policy-grid">
        {#each ENVIRONMENTS as e (e)}
          {const p = $derived(promotionPolicyFor(e))}
          {const noPolicy = $derived(!roleAtLeast($user?.role, 'editor'))}
          {const policyTitle = $derived(noPolicy ? 'Requires the editor role' : undefined)}
          <div class="policy-stage">
            <b>{e}</b>
            <label title={policyTitle}>
              <input
                type="checkbox"
                checked={p.require_no_firing_monitors}
                disabled={policySaving || noPolicy}
                onchange={(ev) =>
                  updatePromotionPolicy(e, {
                    require_no_firing_monitors: ev.currentTarget.checked
                  })}
              />
              no firing monitors
            </label>
            <label title={policyTitle}>
              <input
                type="checkbox"
                checked={p.require_assertions}
                disabled={policySaving || noPolicy}
                onchange={(ev) =>
                  updatePromotionPolicy(e, { require_assertions: ev.currentTarget.checked })}
              />
              passing assertions
            </label>
            <label title={policyTitle}>
              <input
                type="checkbox"
                checked={p.allow_force}
                disabled={policySaving || noPolicy}
                onchange={(ev) =>
                  updatePromotionPolicy(e, { allow_force: ev.currentTarget.checked })}
              />
              force override
            </label>
            <label title={policyTitle}>
              <input
                type="checkbox"
                checked={p.require_review}
                disabled={policySaving || e === 'production' || noPolicy}
                onchange={(ev) =>
                  updatePromotionPolicy(e, { require_review: ev.currentTarget.checked })}
              />
              review request
            </label>
          </div>
        {/each}
      </div>
    </details>

    <details class="shadow-panel" data-testid="shadow-panel">
      <summary><Icon name="diagram" size={15} /> Shadow deploys</summary>
      <p class="hint muted">
        Run a candidate version alongside live decisions to measure how often it would diverge — its
        result is never returned to callers.
      </p>
      <p class="shadow-warning">
        Shadow runs use the same caller input and entity-feature snapshot, then invoke the
        candidate’s own connectors, agent releases, and models. Those calls can send data or incur
        cost; the normal consent, sharing, egress, model-approval, and governed-agent gates still
        apply.
      </p>
      {#if shadowError}
        <p class="err" data-testid="shadow-error">
          Shadow state unavailable: {shadowError}
          <button class="linkbtn" onclick={loadShadow}>Retry</button>
        </p>
      {/if}
      <div class="shadow-grid">
        {#each ENVIRONMENTS as e (e)}
          {const rep = $derived(shadowReportFor(e))}
          {const exactCohorts = $derived(shadowCohortsFor(e))}
          <div class="shadow-stage">
            <b>{e}</b>
            <select
              value={shadowVersionFor(e)}
              disabled={shadowSaving || !shadowLoaded || !roleAtLeast($user?.role, 'editor')}
              title={!roleAtLeast($user?.role, 'editor')
                ? 'Requires the editor role'
                : !shadowLoaded
                  ? 'Shadow state has not loaded'
                  : undefined}
              onchange={(ev) => updateShadow(e, parseInt(ev.currentTarget.value, 10))}
              aria-label={`shadow version for ${e}`}
            >
              <option value={0}>none</option>
              {#each flow?.versions ?? [] as v (v.version)}
                <option value={v.version} disabled={v.version === championVersionFor(e)}>
                  v{v.version}{v.version === championVersionFor(e) ? ' · live champion' : ''}
                </option>
              {/each}
            </select>
            {#if rep && rep.total > 0}
              <div class="shadow-evidence" data-testid={`shadow-cohort-${e}`}>
                <span class="shadow-stats">
                  {rep.matched}/{rep.total} match{rep.diverged
                    ? `, ${rep.diverged} diverged`
                    : ''}{rep.errored ? `, ${rep.errored} errored` : ''}
                </span>
                <span class="muted">
                  live v{rep.live_version} vs candidate v{rep.shadow_version} · {rep.match_basis ===
                  'policy'
                    ? `same policy outcome${rep.policy_version ? ` (policy v${rep.policy_version})` : ''}`
                    : 'same status and complete output'}
                </span>
                {#if rep.experiment_id}
                  <span class="muted">
                    experiment {rep.experiment_id} · cohort {rep.experiment_cohort} ·
                    {rep.experiment_arm}
                  </span>
                {/if}
                {#if (rep.samples?.length ?? 0) > 0}
                  <ul class="shadow-samples" data-testid={`shadow-samples-${e}`}>
                    {#each rep.samples ?? [] as sample (sample.decision_id)}
                      <li>
                        <a href={appHref(`/decisions/${sample.decision_id}`)}>
                          decision {sample.decision_id.slice(0, 10)}…
                        </a>
                        {#if sample.error}
                          <span class="err">candidate error: {sample.error}</span>
                        {:else if rep.match_basis === 'policy'}
                          <span class="muted">
                            {sample.live_disposition || sample.live_status}{sample.live_code
                              ? ` (${sample.live_code})`
                              : ''} →
                            {sample.shadow_disposition || sample.shadow_status}{sample.shadow_code
                              ? ` (${sample.shadow_code})`
                              : ''}
                          </span>
                          {#if sample.live_reason !== sample.shadow_reason}
                            <span class="muted">
                              reason: {sample.live_reason || 'none'} → {sample.shadow_reason ||
                                'none'}
                            </span>
                          {/if}
                        {:else if (sample.changed_fields?.length ?? 0) > 0}
                          <span class="muted">
                            changed: {sample.changed_fields?.join(', ')}
                          </span>
                        {:else}
                          <span class="muted">
                            {sample.live_status} → {sample.shadow_status || 'not run'}
                          </span>
                        {/if}
                      </li>
                    {/each}
                  </ul>
                {/if}
                {#if exactCohorts.length > 1}
                  <details class="shadow-cohorts">
                    <summary>{exactCohorts.length} exact comparison cohorts</summary>
                    <ul>
                      {#each exactCohorts as cohort (`${cohort.environment}:${cohort.live_version}:${cohort.shadow_version}:${cohort.policy_id ?? ''}:${cohort.policy_version ?? 0}:${cohort.experiment_id ?? ''}:${cohort.experiment_cohort ?? 0}:${cohort.experiment_arm ?? ''}`)}
                        <li>
                          v{cohort.live_version} → v{cohort.shadow_version} · {cohort.matched}/{cohort.total}
                          match
                          {#if cohort.experiment_id}
                            · {cohort.experiment_id} cohort {cohort.experiment_cohort}
                            {cohort.experiment_arm}
                          {:else}
                            · non-experiment traffic
                          {/if}
                        </li>
                      {/each}
                    </ul>
                  </details>
                {/if}
              </div>
            {:else}
              <span class="muted">no comparisons yet</span>
            {/if}
          </div>
        {/each}
      </div>
    </details>

    {#if allRequests.length > 0}
      <div class="requests" data-testid="deployment-requests">
        <h3>Deployment requests</h3>
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th>Env</th><th>Version / timing</th><th>Status</th><th>Proposed by</th><th></th>
              </tr>
            </thead>
            <tbody>
              {#each allRequests as r (r.request_id)}
                <tr>
                  <td>{r.environment}</td>
                  <td>
                    v{r.version}{#if r.challenger_version}
                      + v{r.challenger_version} @ {r.challenger_pct ?? 0}%{/if}
                    {#if r.at}
                      <span class="muted">
                        scheduled {new Date(r.at).toLocaleString()}{#if r.until}
                          → {new Date(r.until).toLocaleString()}{/if}
                      </span>
                    {/if}
                  </td>
                  <td><span class="reqstatus {r.status}">{r.status}</span></td>
                  <td>{r.requested_by}</td>
                  <td class="reqactions">
                    {#if r.status === 'pending' && deciding?.reqId === r.request_id}
                      <input
                        bind:value={decideReason}
                        aria-label="decision reason"
                        placeholder={deciding.verb === 'approve'
                          ? 'approval note (recorded with this decision)'
                          : 'reason for rejecting'}
                      />
                      <button class="primary" onclick={confirmDecide}>
                        Confirm {deciding.verb}
                      </button>
                      <button onclick={() => (deciding = null)}>Cancel</button>
                    {:else if r.status === 'pending'}
                      <button
                        class="primary"
                        onclick={() => startDecide(r.request_id, 'approve')}
                        disabled={!roleAtLeast($user?.role, 'approver') ||
                          r.requested_by === $user?.actor ||
                          (r.challenger_version ?? 0) > 0}
                        title={(r.challenger_version ?? 0) > 0
                          ? 'A deployment no longer splits traffic: reject this request and compare the versions in an experiment'
                          : !roleAtLeast($user?.role, 'approver')
                            ? 'Requires the approver role'
                            : r.requested_by === $user?.actor
                              ? 'Four-eyes: you requested this — a different approver must approve'
                              : undefined}
                      >
                        Approve
                      </button>
                      <button
                        onclick={() => startDecide(r.request_id, 'reject')}
                        disabled={!roleAtLeast($user?.role, 'approver')}
                        title={!roleAtLeast($user?.role, 'approver')
                          ? 'Requires the approver role'
                          : undefined}
                      >
                        Reject
                      </button>
                    {:else}
                      <span class="muted">
                        {r.status} by {r.decided_by ?? '—'}{#if r.reason}: {r.reason}{/if}
                      </span>
                    {/if}
                  </td>
                </tr>
                <tr class="threadrow">
                  <td colspan="5">
                    <CommentThread
                      subjectType="deployment_request"
                      subjectId={r.request_id}
                      title="Approval discussion"
                    />
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      </div>
    {/if}

    <details class="schedules" data-testid="schedules-panel">
      <summary>Scheduled deploys <span class="muted">({schedules.length})</span></summary>
      <p class="hint">
        Production schedules enter the deployment approval queue above; a different approver must
        approve before the scheduler can activate them.
      </p>
      <div class="row mon-form">
        <label>
          Env
          <select bind:value={schEnv} aria-label="schedule environment">
            <option value="sandbox">sandbox</option>
            <option value="staging">staging</option>
            <option value="production">production</option>
          </select>
        </label>
        <label>
          Version
          <input bind:value={schVersion} placeholder="latest" aria-label="schedule version" />
        </label>
        <label>
          At
          <input type="datetime-local" bind:value={schAt} aria-label="schedule at" />
        </label>
        <label>
          Until <input
            type="datetime-local"
            bind:value={schUntil}
            aria-label="until (optional, time-boxed)"
          />
        </label>
        <button
          onclick={addSchedule}
          disabled={schBusy || !schAt || !roleAtLeast($user?.role, 'editor')}
          title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
        >
          Schedule
        </button>
      </div>
      {#if schedules.length > 0}
        <ul class="mon-list">
          {#each schedules as sc (sc.schedule_id)}
            <li>
              <span>{sc.environment} v{sc.version} @ {new Date(sc.at).toLocaleString()}</span>
              {#if sc.until}<span class="muted">
                  → {new Date(sc.until).toLocaleString()}
                </span>{/if}
              <span class="reqstatus {sc.status}">{sc.status}</span>
              {#if sc.status === 'pending' || sc.status === 'active'}
                <button
                  class="linkbtn"
                  onclick={() => dropSchedule(sc.schedule_id)}
                  disabled={!roleAtLeast($user?.role, 'editor')}
                  title={!roleAtLeast($user?.role, 'editor')
                    ? 'Requires the editor role'
                    : undefined}
                >
                  cancel
                </button>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </details>

    <details class="grants" data-testid="grants-panel">
      <summary>Access grants <span class="muted">(admin · {grants.length})</span></summary>
      <p class="hint">
        With no grants, change-control follows the global roles. Add a grant to restrict who may
        deploy / roll back / schedule / promote this flow (per environment, or <code>*</code> for all).
      </p>
      {#if grantsForbidden}
        <p class="muted" data-testid="grants-forbidden">
          Access grants are restricted to the <strong>admin</strong> role.
        </p>
      {:else if grantsError}
        <p class="err" data-testid="grants-error">
          Access grants unavailable: {grantsError}
          <button class="linkbtn" onclick={loadGrants}>Retry</button>
        </p>
      {/if}
      <div class="row mon-form">
        <label class="grow">
          Actor <input bind:value={grantActor} placeholder="user id / email" />
        </label>
        <label>
          Env
          <select bind:value={grantEnv}>
            <option value="*">all (*)</option>
            <option value="sandbox">sandbox</option>
            <option value="staging">staging</option>
            <option value="production">production</option>
          </select>
        </label>
        <button
          onclick={grant}
          disabled={grantBusy ||
            !grantsLoaded ||
            !grantActor.trim() ||
            !roleAtLeast($user?.role, 'admin')}
          title={!roleAtLeast($user?.role, 'admin') ? 'Requires the admin role' : undefined}
        >
          Grant
        </button>
      </div>
      {#if grants.length > 0}
        <ul class="mon-list">
          {#each grants as g (g.grant_id)}
            <li>
              <span><b>{g.actor}</b> — {g.environment}</span>
              <button
                class="linkbtn"
                onclick={() => ungrant(g.grant_id)}
                disabled={!roleAtLeast($user?.role, 'admin')}
                title={!roleAtLeast($user?.role, 'admin') ? 'Requires the admin role' : undefined}
              >
                revoke
              </button>
            </li>
          {/each}
        </ul>
      {/if}
    </details>
  </section>

  {#if flow && flow.versions.length > 0}
    <section class="versions" data-testid="versions-panel">
      <h2>Versions</h2>
      <div class="vlist">
        {#each [...flow.versions].reverse() as v (v.version)}
          <span class="vchip">
            <b>v{v.version}</b>
            <code>{v.etag.slice(0, 8)}</code>
            {#if v.published_by}<span class="muted">by {v.published_by}</span>{/if}
          </span>
        {/each}
      </div>
      {#if flow.versions.length >= 2}
        <div class="row">
          <label>
            diff <select bind:value={diffA} aria-label="diff base version">
              {#each flow.versions as v (v.version)}<option value={String(v.version)}>
                  v{v.version}
                </option>{/each}
            </select>
          </label>
          <span>→</span>
          <select bind:value={diffB} aria-label="diff candidate version">
            {#each flow.versions as v (v.version)}<option value={String(v.version)}>
                v{v.version}
              </option>{/each}
          </select>
        </div>
        {#if graphDiff}
          {#if diffIsEmpty(graphDiff)}
            <p class="muted" data-testid="version-diff">v{diffA} and v{diffB} are identical.</p>
          {:else}
            <ul class="diff" data-testid="version-diff">
              {#each graphDiff.nodesAdded as id (id)}<li>
                  <span class="add">+ node</span>
                  {id}
                </li>{/each}
              {#each graphDiff.nodesRemoved as id (id)}<li>
                  <span class="del">− node</span>
                  {id}
                </li>{/each}
              {#each graphDiff.nodesChanged as id (id)}<li>
                  <span class="chg">~ node</span>
                  {id}
                </li>{/each}
              {#each graphDiff.edgesAdded as e (e)}<li>
                  <span class="add">+ edge</span>
                  {e}
                </li>{/each}
              {#each graphDiff.edgesRemoved as e (e)}<li>
                  <span class="del">− edge</span>
                  {e}
                </li>{/each}
            </ul>
          {/if}
        {/if}
      {:else}
        <p class="muted">Publish another version to compare.</p>
      {/if}
    </section>
  {/if}
{/if}

<style>
  button.primary {
    background: var(--accent);
    /* --on-accent is the per-persona contrast-safe ink on the accent fill; --accent-fg
       was never defined, so this fell back to white (2.15:1 on the builder's amber). */
    color: var(--on-accent);
    border: 1px solid var(--accent);
    font-weight: 600;
  }
  button.primary:disabled {
    opacity: 0.6;
  }
  .row {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
    margin: 0.5rem 0;
    align-items: center;
  }
  .force {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    font-size: 0.85rem;
    color: var(--fg-muted);
  }
  .check {
    display: flex;
    align-items: flex-start;
    gap: 0.4rem;
    font-size: 0.82rem;
    color: var(--fg-muted);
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
  .deploy {
    margin: 0.6rem 0;
    padding: 0.7rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
  }
  .deploy h2 {
    margin: 0 0 0.5rem;
    font-size: 1rem;
  }
  .deploy .live {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 1rem;
    margin-bottom: 0.6rem;
    font-size: 0.9rem;
  }
  .deploy .notice {
    margin: 0 0 0.6rem;
    padding: 0.5rem 0.7rem;
    border-left: 3px solid var(--warn);
    background: color-mix(in srgb, var(--warn) 9%, transparent);
    font-size: 0.9rem;
    max-width: 70ch;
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
  .deploy .hint {
    font-size: 0.8rem;
    margin: 0.4rem 0 0;
  }
  .promotion-policy {
    margin-top: 0.7rem;
    font-size: 0.86rem;
  }
  .promotion-policy summary {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    cursor: pointer;
    color: var(--fg-muted);
  }
  .policy-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(13rem, 1fr));
    gap: 0.6rem;
    margin-top: 0.55rem;
  }
  .policy-stage {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    padding: 0.5rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-1);
  }
  .policy-stage b {
    font-size: 0.8rem;
    text-transform: uppercase;
    color: var(--fg-subtle);
  }
  .policy-stage label {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    margin: 0;
    font-size: 0.78rem;
    color: var(--fg-muted);
  }
  .shadow-panel {
    margin-top: 0.7rem;
    font-size: 0.86rem;
  }
  .shadow-panel summary {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    cursor: pointer;
    color: var(--fg-muted);
  }
  .shadow-warning {
    margin: 0.55rem 0 0;
    padding: 0.55rem 0.65rem;
    border-left: 3px solid var(--warn);
    background: color-mix(in srgb, var(--warn) 9%, transparent);
    color: var(--fg-muted);
    font-size: 0.78rem;
    line-height: 1.45;
  }
  .shadow-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(13rem, 1fr));
    gap: 0.6rem;
    margin-top: 0.55rem;
  }
  .shadow-stage {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    padding: 0.5rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-1);
  }
  .shadow-stage b {
    font-size: 0.8rem;
    text-transform: uppercase;
    color: var(--fg-subtle);
  }
  .shadow-stats {
    font-size: 0.78rem;
    font-weight: 650;
  }
  .shadow-evidence {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    font-size: 0.75rem;
  }
  .shadow-samples {
    display: grid;
    gap: 0.25rem;
    margin: 0.25rem 0 0;
    padding: 0.4rem 0 0 1rem;
    border-top: 1px solid var(--border);
  }
  .shadow-samples li {
    display: grid;
    gap: 0.1rem;
  }
  .requests {
    margin-top: 0.8rem;
  }
  .requests h3 {
    font-size: 0.9rem;
    margin: 0 0 0.3rem;
  }
  .requests table {
    width: 100%;
    border-collapse: collapse;
  }
  .requests th,
  .requests td {
    text-align: left;
    padding: 0.4rem 0.5rem;
    border-bottom: 1px solid var(--border);
    font-size: 0.88rem;
  }
  .reqactions {
    display: flex;
    gap: 0.4rem;
    align-items: center;
  }
  .reqstatus {
    padding: 0.05rem 0.45rem;
    border-radius: 999px;
    font-size: 0.74rem;
    font-weight: 600;
    background: var(--surface-2);
    color: var(--fg-muted);
  }
  .reqstatus.pending {
    background: color-mix(in srgb, var(--warn) 18%, transparent);
    color: var(--warn);
  }
  .reqstatus.approved {
    background: color-mix(in srgb, var(--ok) 18%, transparent);
    color: var(--ok);
  }
  .reqstatus.rejected {
    background: color-mix(in srgb, var(--danger) 16%, transparent);
    color: var(--danger);
  }
  .versions {
    margin: 0.6rem 0;
    padding: 0.7rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
  }
  .versions h2 {
    margin: 0 0 0.5rem;
    font-size: 1rem;
  }
  .vlist {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    margin-bottom: 0.6rem;
  }
  .vchip {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.2rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 999px;
    font-size: 0.82rem;
  }
  .diff {
    list-style: none;
    padding: 0;
    margin: 0.5rem 0 0;
    font-family: var(--font-mono);
    font-size: 0.85rem;
  }
  .diff li {
    padding: 0.15rem 0;
  }
  .diff .add {
    color: var(--ok);
  }
  .diff .del {
    color: var(--danger);
  }
  .diff .chg {
    color: var(--accent);
  }
  .err {
    color: var(--danger);
  }
  .changed {
    color: var(--accent);
    font-weight: 600;
  }
  .muted {
    font-size: 0.8rem;
    color: var(--fg-subtle);
    margin: 0.5rem 0 0.2rem;
  }
</style>
