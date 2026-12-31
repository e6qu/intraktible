<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!--
  Releases one version of a registry draft into agent governance. The draft's
  instructions, provider, model, output contract, and tool names are carried by
  the backend from the version itself; this form states only what a draft does
  not have: the input it accepts, the purposes it serves, how each tool is
  approved, what it may spend, and how its cases are judged. The cases kept
  beside the draft become the suite the release is evaluated on.
-->
<script lang="ts">
  import { releaseAgentDraft, type Agent, type AgentVersion, type DraftReleased } from '#lib/api';
  import { draftReleaseTerms } from '#lib/agent-node';
  import { appHref } from '#lib/paths';
  import { toast } from '#lib/toast';

  let {
    agent,
    versions,
    caseCount,
    apiKey,
    disabled
  }: {
    agent: Agent;
    versions: AgentVersion[];
    caseCount: number;
    apiKey: string;
    disabled: boolean;
  } = $props();

  let chosen = $state(0);
  let task = $state('');
  let edited = $state<string | null>(null);
  let busy = $state(false);
  let error = $state('');
  let released = $state<DraftReleased | null>(null);

  const version = $derived(
    versions.find((v) => v.version === chosen) ?? versions[versions.length - 1]
  );
  // The terms start from what this version needs stated and stay as edited
  // once the author changes them.
  const terms = $derived(edited ?? JSON.stringify(draftReleaseTerms(version, caseCount), null, 2));

  async function release() {
    error = '';
    busy = true;
    try {
      const stated = JSON.parse(terms) as Record<string, unknown>;
      released = await releaseAgentDraft(apiKey, agent.name, {
        ...stated,
        version: version.version,
        task: task.trim() || undefined
      });
      toast.success(`Release ${released.release} created in draft`);
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      busy = false;
    }
  }
</script>

<section class="actions" data-testid="release-draft">
  <h2>Release this draft</h2>
  <p class="muted">
    A draft runs in the sandbox only. Releasing a version carries its instructions, provider, model,
    output contract, and tools into a governed release, and its {caseCount}
    {caseCount === 1 ? 'case' : 'cases'} into the suite that release is evaluated on. The release then
    needs a campaign, an independent review, and a deployment before a flow can run it outside the sandbox.
  </p>
  <div class="row">
    <label>
      Draft version <select
        value={version.version}
        onchange={(e) => {
          chosen = Number(e.currentTarget.value);
          edited = null;
        }}
        aria-label="draft version to release"
      >
        {#each versions as v (v.version)}<option value={v.version}>v{v.version}</option>{/each}
      </select>
    </label>
    <label class="grow">
      Task <input
        bind:value={task}
        placeholder="What this agent is for (needed the first time)"
        aria-label="template task"
      />
    </label>
  </div>
  <textarea
    value={terms}
    oninput={(e) => (edited = e.currentTarget.value)}
    rows="14"
    aria-label="release terms"></textarea>
  <div class="row">
    <button class="primary" onclick={release} disabled={busy || disabled}>
      {busy ? 'Releasing…' : 'Release draft version'}
    </button>
  </div>
  {#if error}<p class="err" role="alert">{error}</p>{/if}
  {#if released}
    <p data-testid="draft-released">
      Release {released.release} of
      <a href={appHref(`/agents/governance/${released.template_id}`)}>{released.template_id}</a>
      is in draft{#if released.suite_id}, with {released.cases}
        {released.cases === 1 ? 'case' : 'cases'} published as
        <code>{released.suite_id}@{released.suite_version}</code>{/if}. Run its evaluation there
      next.
    </p>
  {/if}
</section>

<style>
  .row {
    display: flex;
    flex-wrap: wrap;
    gap: 0.6rem;
    align-items: end;
  }
  .grow {
    flex: 1;
    min-width: 14rem;
  }
  .grow input {
    width: 100%;
  }
  textarea {
    width: 100%;
    font-family: var(--font-mono, monospace);
    font-size: 0.8rem;
  }
</style>
