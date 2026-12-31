<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!--
  What an AI node runs, with where it may run. A node names a governed agent
  template (the reviewed release deployed in the decision's environment answers
  it) or an agent in the drafting registry (which nothing reviews, so it serves
  the sandbox only). The backend enforces both when a version goes live and
  when a decision runs; this shows them while the flow is being drawn.
-->
<script lang="ts">
  import { onMount } from 'svelte';
  import {
    listAgentDeployments,
    listAgentTemplates,
    listAgents,
    type Agent,
    type AgentDeployment,
    type AgentTemplate
  } from '#lib/api';
  import { agentBinding, bindingPatch, templateServing } from '#lib/agent-node';
  import { appHref } from '#lib/paths';

  let {
    config,
    apiKey,
    onpatch
  }: {
    config: Record<string, unknown>;
    apiKey: string;
    onpatch: (patch: Record<string, unknown>) => void;
  } = $props();

  let templates = $state<AgentTemplate[]>([]);
  let deployments = $state<AgentDeployment[]>([]);
  let drafts = $state<Agent[]>([]);
  let loaded = $state(false);
  let error = $state('');
  // A node that names nothing yet is drawn as a template node: the form opens
  // on the choice that can go live.
  let drafting = $state(false);

  onMount(async () => {
    try {
      [templates, deployments, drafts] = await Promise.all([
        listAgentTemplates(apiKey),
        listAgentDeployments(apiKey),
        listAgents(apiKey)
      ]);
      loaded = true;
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    }
  });

  const binding = $derived(agentBinding(config));
  const kind = $derived(binding.kind === 'none' ? (drafting ? 'agent' : 'template') : binding.kind);
  const name = $derived(
    binding.kind === 'template' ? binding.template : binding.kind === 'agent' ? binding.agent : ''
  );
  const version = $derived(binding.kind === 'agent' ? binding.version : 0);
  const serving = $derived(templateServing(name, deployments));
  const known = $derived(
    kind === 'template'
      ? templates.some((t) => t.template_id === name)
      : drafts.some((a) => a.name === name)
  );

  function choose(next: 'template' | 'agent') {
    drafting = next === 'agent';
    // The name is kept only when the other registry has the same one, which is
    // how a draft and the template released from it are usually paired.
    const carries =
      next === 'template'
        ? templates.some((t) => t.template_id === name)
        : drafts.some((a) => a.name === name);
    onpatch(bindingPatch(next, carries ? name : ''));
  }
</script>

<fieldset class="runs">
  <legend>runs</legend>
  <label class="choice">
    <input
      type="radio"
      name="ai-node-binding"
      checked={kind === 'template'}
      onchange={() => choose('template')}
    />
    a governed release
  </label>
  <label class="choice">
    <input
      type="radio"
      name="ai-node-binding"
      checked={kind === 'agent'}
      onchange={() => choose('agent')}
    />
    a registry draft
  </label>
</fieldset>

{#if kind === 'template'}
  <label>
    agent template <input
      value={name}
      oninput={(e) => onpatch(bindingPatch('template', e.currentTarget.value))}
      aria-label="agent template"
      list="ai-node-templates"
    />
  </label>
  <datalist id="ai-node-templates">
    {#each templates as t (t.template_id)}<option value={t.template_id}>{t.name}</option>{/each}
  </datalist>
{:else}
  <label>
    agent <input
      value={name}
      oninput={(e) => onpatch(bindingPatch('agent', e.currentTarget.value, version))}
      aria-label="agent"
      list="ai-node-drafts"
    />
  </label>
  <datalist id="ai-node-drafts">
    {#each drafts as a (a.name)}<option value={a.name}></option>{/each}
  </datalist>
  <label>
    version <input
      type="number"
      min="0"
      step="1"
      value={version}
      oninput={(e) => onpatch(bindingPatch('agent', name, Number(e.currentTarget.value) || 0))}
      aria-label="agent version"
    />
  </label>
{/if}

{#if error}
  <p class="note refused" role="alert">Could not load agents and templates: {error}</p>
{:else if loaded && kind === 'template'}
  {#if !name}
    <p class="note" data-testid="agent-reference-status">
      Name a template. The release deployed in the decision's environment answers this node.
    </p>
  {:else if !known}
    <p class="note refused" data-testid="agent-reference-status">
      No governed agent template has this id.
    </p>
  {:else}
    <p class="note" data-testid="agent-reference-status">
      <a href={appHref(`/agents/governance/${name}`)}>Governed template.</a>
      {#each serving as s (s.environment)}
        <span class={{ refused: s.status !== 'active' }}>
          {s.environment}:
          {s.status === 'none'
            ? 'not deployed'
            : s.status === 'active'
              ? `release ${s.release}`
              : `release ${s.release} ${s.status}`}
        </span>
      {/each}
    </p>
    {#if serving.some((s) => s.status !== 'active')}
      <p class="note">
        A version with this node cannot go live in an environment where no release is active.
      </p>
    {/if}
  {/if}
{:else if loaded}
  <p class="note" data-testid="agent-reference-status">
    {#if name && !known}<span class="refused">No registry agent has this name.</span>{/if}
    A registry draft is reviewed by no one, so a version with this node serves the sandbox only: it cannot
    be deployed, promoted, shadowed, or trialled in staging or production. Release the draft as a governed
    template to take it further. Version <code>0</code> follows the draft's latest version.
  </p>
{/if}

<style>
  .runs {
    display: flex;
    gap: 0.9rem;
    margin: 0 0 0.4rem;
    padding: 0;
    border: 0;
  }
  .runs legend {
    padding: 0;
    color: var(--fg-muted);
    font-size: 0.78rem;
  }
  .choice {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
  }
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
