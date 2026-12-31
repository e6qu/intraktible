<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- Each input's distribution now against the baseline, over the groups its
     stability index was measured on. One row per input, the one that has moved
     furthest first: a pair of bars per group (baseline, then now), the index with
     its band, and the means as description. -->
<script lang="ts">
  import type { ModelDrift } from '#lib/api';
  import { binSummary, peakShare, stabilityReading } from '#lib/stability';

  let { drift }: { drift: ModelDrift } = $props();

  const span = $derived(
    drift.window_days > 0
      ? `the last ${drift.window_days} day${drift.window_days === 1 ? '' : 's'} with predictions`
      : 'all time'
  );
</script>

{#if drift.has_baseline && !drift.has_input_baseline}
  <p class="note" data-testid="input-baseline-missing">
    {#if drift.inputs_recorded}
      This baseline carries no input distributions: it was captured before this version of the model
      had recorded any. Capture it again to measure how its inputs move.
    {:else}
      No inputs are recorded for this model, so only its predictions are measured. A logistic or
      boosted model records what it was scored on; an expression or an external model does not.
    {/if}
  </p>
{:else if drift.features && drift.features.length > 0}
  <div class="inputs" data-testid="input-stability">
    <p class="sub">
      Input stability against the baseline, over {span}
      <span class="legend">
        <span class="key"><span class="swatch then"></span>baseline</span>
        <span class="key"><span class="swatch now"></span>now</span>
      </span>
    </p>
    <table>
      <thead>
        <tr>
          <th scope="col">Input</th>
          <th scope="col">Share of applicants, by baseline group</th>
          <th scope="col">PSI</th>
          <th scope="col">Mean, baseline → now</th>
        </tr>
      </thead>
      <tbody>
        {#each drift.features as input (input.feature)}
          {const peak = $derived(peakShare(input.bins))}
          <tr>
            <th scope="row">{input.feature}</th>
            <td>
              <div class="groups" role="img" aria-label={`${input.feature} by baseline group`}>
                {#each input.bins as bin, index (index)}
                  <div class="group" title={binSummary(input.bins, index)}>
                    <span class="bar then" style:height={`${(bin.baseline_share / peak) * 100}%`}
                    ></span>
                    <span class="bar now" style:height={`${(bin.share / peak) * 100}%`}></span>
                  </div>
                {/each}
              </div>
              <ul class="visually-hidden">
                {#each input.bins as _, index (index)}
                  <li>{binSummary(input.bins, index)}</li>
                {/each}
              </ul>
            </td>
            <td class="index">
              {#if input.psi !== undefined}
                {const reading = $derived(stabilityReading(input.psi, input.psi_noise))}
                <span class="value">{input.psi.toFixed(3)}</span>
                <span class="band {reading.tone}">{reading.label}</span>
              {:else}
                <span class="muted">no observations in this window</span>
              {/if}
            </td>
            <td class="means">
              {input.baseline_mean.toPrecision(4)} →
              {#if input.count > 0}{input.mean.toPrecision(4)}{:else}—{/if}
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

<style>
  .inputs,
  .note {
    margin-top: 0.6rem;
  }
  .note {
    font-size: 0.85rem;
    color: var(--fg-muted);
  }
  .sub {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.9rem;
    font-size: 0.8rem;
    color: var(--fg-subtle);
    margin: 0.4rem 0 0.2rem;
  }
  .legend {
    display: inline-flex;
    gap: 0.7rem;
    color: var(--fg-muted);
  }
  .key {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
  }
  .swatch {
    width: 0.6rem;
    height: 0.6rem;
    border-radius: 2px;
  }
  .then {
    background: var(--border-strong);
  }
  .now {
    background: var(--accent);
  }
  table {
    border-collapse: collapse;
    font-size: 0.85rem;
  }
  th,
  td {
    text-align: left;
    padding: 0.3rem 1rem 0.3rem 0;
    vertical-align: middle;
    font-weight: 400;
  }
  thead th {
    font-size: 0.72rem;
    color: var(--fg-subtle);
  }
  th[scope='row'] {
    font-family: var(--font-mono);
  }
  .groups {
    display: flex;
    align-items: flex-end;
    gap: 5px;
    height: 2.2rem;
    border-bottom: 1px solid var(--border);
  }
  .group {
    display: flex;
    align-items: flex-end;
    gap: 2px;
    height: 100%;
    /* Wider than the bars, so a thin bar is still easy to point at. */
    padding: 0 1px;
  }
  .bar {
    width: 6px;
    min-height: 1px;
    border-radius: 2px 2px 0 0;
  }
  .index {
    white-space: nowrap;
  }
  .value {
    font-variant-numeric: tabular-nums;
    margin-right: 0.4rem;
  }
  .band {
    padding: 0.1rem 0.5rem;
    border-radius: 999px;
    font-size: 0.78rem;
    background: color-mix(in srgb, var(--ok) 16%, transparent);
    color: var(--ok);
  }
  .band.unjudged {
    background: var(--surface-2);
    color: var(--fg-muted);
  }
  .band.moderate {
    background: color-mix(in srgb, var(--warn) 18%, transparent);
    color: var(--warn);
  }
  .band.significant {
    background: color-mix(in srgb, var(--danger) 16%, transparent);
    color: var(--danger);
  }
  .means {
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    color: var(--fg-muted);
  }
  .muted {
    color: var(--fg-muted);
  }
  .visually-hidden {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
</style>
