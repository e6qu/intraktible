<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- A flow-builder node rendered as a typed card: a colour rail + icon for the
     node type, its name, a one-line config summary, and (after a test run) the
     node's last output. Registered as the 'flow' node type on the canvas. -->
<script lang="ts">
  import { Handle, Position, type NodeProps } from '@xyflow/svelte';
  import Icon from '#lib/Icon.svelte';
  import { nodeAccent } from '#lib/nodevis';

  // Svelte Flow passes the node's data; we carry the type, name, config summary, an
  // optional last-run telemetry string, an optional heatmap stat (traversal count over
  // recorded decisions), and an optional replay state (the node is on a decision's path).
  type FlowData = {
    type: string;
    name: string;
    summary: string;
    telemetry?: string;
    heat?: { count: number; pct: number };
    replay?: 'head' | 'trail';
  };
  let { data, selected }: NodeProps & { data: FlowData } = $props();
  const accent = $derived(nodeAccent(data.type));
  const cold = $derived(data.heat != null && data.heat.count === 0);
</script>

<div
  class={[
    'node',
    {
      selected,
      cold,
      'replay-head': data.replay === 'head',
      'replay-trail': data.replay === 'trail'
    }
  ]}
  style="--rail: {accent}"
>
  {#if data.type !== 'input'}<Handle type="target" position={Position.Left} />{/if}
  <div class="strip">
    <span class="ic"><Icon name={data.type} size={15} /></span>
    <span class="type">{data.type}</span>
    {#if data.heat}<span class="heat" title="{data.heat.count} traversals">
        {data.heat.count}
      </span>{/if}
  </div>
  <div class="body">
    <span class="name">{data.name || data.type}</span>
    <span class="sub">{data.summary}</span>
    {#if data.telemetry}<span class="telem" title="last test-run output">
        <span aria-hidden="true">▸</span>
        {data.telemetry}
      </span>{/if}
  </div>
  {#if data.heat}<div class="heatbar">
      <span style="width: {Math.round(data.heat.pct * 100)}%"></span>
    </div>{/if}
  {#if data.type !== 'output'}<Handle type="source" position={Position.Right} />{/if}
</div>

<style>
  .node {
    display: flex;
    flex-direction: column;
    min-width: 12rem;
    max-width: 17rem;
    background: var(--surface, #fff);
    color: var(--fg);
    border: 1px solid var(--border-strong);
    border-left: 4px solid var(--rail);
    border-radius: 8px;
    box-shadow: var(--shadow, 0 1px 4px rgb(0 0 0 / 0.14));
    font-size: 0.82rem;
    overflow: hidden;
  }
  .node.selected {
    border-color: var(--rail);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--rail) 45%, transparent);
  }
  /* Heatmap: a never-traversed node reads as dashed + a "0" badge. We do NOT dim the
     node with opacity — that composites over the body text and drops it below AA. */
  .node.cold {
    border-style: dashed;
  }
  .node.cold .strip {
    /* Dim only the decorative strip (the type label is redundant with the rail + dash). */
    opacity: 0.7;
  }
  .heat {
    margin-left: auto;
    font-size: 0.66rem;
    font-weight: 700;
    font-variant-numeric: tabular-nums;
    padding: 0 0.35rem;
    border-radius: 999px;
    background: color-mix(in srgb, var(--rail) 18%, var(--surface, #fff));
    /* Lean on --fg for contrast (a cool rail mixed mostly with itself failed AA). */
    color: color-mix(in srgb, var(--rail) 38%, var(--fg));
  }
  .heatbar {
    height: 4px;
    background: color-mix(in srgb, var(--fg) 10%, transparent);
  }
  .heatbar span {
    display: block;
    height: 100%;
    background: linear-gradient(90deg, #f59e0b, #ef4444);
  }
  /* Replay: the node currently lit by a stepped-through decision (head) pulses; nodes
     already visited (trail) keep a steady ring. */
  .node.replay-trail {
    border-color: var(--rail);
    box-shadow: 0 0 0 2px color-mix(in srgb, var(--rail) 35%, transparent);
  }
  .node.replay-head {
    border-color: var(--rail);
    box-shadow: 0 0 0 3px color-mix(in srgb, var(--rail) 70%, transparent);
    animation: replay-pulse 0.9s ease-in-out infinite;
  }
  @keyframes replay-pulse {
    0%,
    100% {
      box-shadow: 0 0 0 3px color-mix(in srgb, var(--rail) 70%, transparent);
    }
    50% {
      box-shadow: 0 0 0 7px color-mix(in srgb, var(--rail) 22%, transparent);
    }
  }
  .strip {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.3rem 0.55rem;
    background: color-mix(in srgb, var(--rail) 16%, var(--surface, #fff));
    border-bottom: 1px solid color-mix(in srgb, var(--rail) 30%, transparent);
    /* Lean on --fg: an 80%-rail label failed AA on the cooler rails (split/ai ~3.7:1). */
    color: color-mix(in srgb, var(--rail) 35%, var(--fg));
  }
  .ic {
    display: inline-flex;
    color: var(--rail);
  }
  .type {
    font-size: 0.68rem;
    font-weight: 600;
    letter-spacing: 0.04em;
    text-transform: uppercase;
    font-family: var(--font-mono);
  }
  .body {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    min-width: 0;
    padding: 0.5rem 0.6rem;
  }
  .name {
    font-weight: 600;
    line-height: 1.2;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .sub {
    font-size: 0.72rem;
    color: var(--fg-subtle);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .telem {
    margin-top: 0.15rem;
    font-size: 0.7rem;
    font-variant-numeric: tabular-nums;
    color: color-mix(in srgb, var(--rail) 75%, var(--fg));
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
