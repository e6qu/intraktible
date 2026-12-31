<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!--
  The decision calls one deployment has served: flows whose AI node names this
  template run the release deployed in the decision's environment. Prompts and
  outputs stay in each decision's own record; this shows the count, the cost at
  the reviewed rates, and why calls failed.
-->
<script lang="ts">
  import { listAgentNodeRuns, type AgentNodeRun, type AgentNodeRunTotals } from '#lib/api';
  import Badge from '#lib/Badge.svelte';
  import RelativeTime from '#lib/RelativeTime.svelte';

  let { deploymentID, apiKey }: { deploymentID: string; apiKey: string } = $props();

  let totals = $state<AgentNodeRunTotals | null>(null);
  let runs = $state<AgentNodeRun[]>([]);
  let error = $state('');

  $effect(() => {
    const id = deploymentID;
    totals = null;
    error = '';
    listAgentNodeRuns(apiKey, id).then(
      (body) => {
        if (id !== deploymentID) return;
        totals = body.totals;
        runs = body.node_runs ?? [];
      },
      (e: unknown) => {
        if (id !== deploymentID) return;
        error = e instanceof Error ? e.message : String(e);
      }
    );
  });
</script>

{#if error}
  <p class="calls refused" role="alert">Could not load decision calls: {error}</p>
{:else if totals && totals.runs === 0}
  <p class="calls" data-testid="node-runs">No decision has called this deployment.</p>
{:else if totals}
  <details class="calls" data-testid="node-runs">
    <summary>
      <b>{totals.runs}</b> decision {totals.runs === 1 ? 'call' : 'calls'}
      · <span class={{ refused: totals.failed > 0 }}>{totals.failed} failed</span>
      {#if totals.running > 0}· {totals.running} running{/if}
      · ${totals.cost_usd.toFixed(4)}
      · {totals.prompt_tokens + totals.output_tokens} tokens
    </summary>
    <table>
      <thead>
        <tr><th>When</th><th>Node</th><th>Status</th><th>Latency</th><th>Cost</th><th></th></tr>
      </thead>
      <tbody>
        {#each runs as run (run.run_id)}
          <tr>
            <td><RelativeTime value={run.requested_at} /></td>
            <td><code>{run.node_id}</code></td>
            <td>
              <Badge
                tone={run.status === 'completed'
                  ? 'ok'
                  : run.status === 'failed'
                    ? 'danger'
                    : 'neutral'}
              >
                {run.status}
              </Badge>
            </td>
            <td>{run.status === 'running' ? '—' : `${run.latency_ms} ms`}</td>
            <td>${run.cost_usd.toFixed(4)}</td>
            <td class="reason">{run.reason ?? ''}</td>
          </tr>
        {/each}
      </tbody>
    </table>
    {#if totals.runs > runs.length}
      <p class="muted">The {runs.length} most recent of {totals.runs}.</p>
    {/if}
  </details>
{/if}

<style>
  .calls {
    margin: 0.25rem 0 0;
    color: var(--fg-muted);
    font-size: 0.82rem;
  }
  .calls summary {
    cursor: pointer;
  }
  .calls table {
    width: 100%;
    margin-top: 0.4rem;
    font-size: 0.8rem;
  }
  .reason {
    color: var(--danger);
    overflow-wrap: anywhere;
  }
  .refused {
    color: var(--danger);
  }
</style>
