<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- What a fit reported about itself, on its artifact: the method, how much data it
     read, where it stopped, and which features carried it. Closed until asked for,
     so a card stays short. -->
<script lang="ts">
  import type { TrainReport } from '#lib/api';
  import { importanceMeasure, reportFacts, runtimeLabel } from '#lib/training';

  let { runtime, report }: { runtime: string; report: TrainReport } = $props();

  const facts = $derived(reportFacts(report));
  const widest = $derived(Math.max(...report.importance.map((entry) => entry.importance), 0));
</script>

<details data-testid="training-report">
  <summary>Training report · {runtimeLabel(runtime)}</summary>
  <dl>
    {#each facts as fact (fact.label)}
      <div>
        <dt>{fact.label}</dt>
        <dd>{fact.value}</dd>
      </div>
    {/each}
  </dl>
  <table>
    <caption>Feature importance, {importanceMeasure(report)}</caption>
    <thead>
      <tr>
        <th scope="col">Feature</th>
        <th scope="col" class="num">Importance</th>
        {#if report.trees === undefined}<th scope="col" class="num">Coefficient</th>{/if}
      </tr>
    </thead>
    <tbody>
      {#each report.importance as entry (entry.feature)}
        <tr>
          <th scope="row">{entry.feature}</th>
          <td class="num">
            <span
              class="bar"
              style:width={`${widest > 0 ? (entry.importance / widest) * 100 : 0}%`}
              aria-hidden="true"
            ></span>
            <span class="share">{(entry.importance * 100).toFixed(1)}%</span>
          </td>
          {#if report.trees === undefined}
            <td class="num">
              {entry.coefficient === undefined ? '' : entry.coefficient.toFixed(4)}
            </td>
          {/if}
        </tr>
      {/each}
    </tbody>
  </table>
</details>

<style>
  details {
    border-top: 1px solid var(--border);
    padding-top: 0.5rem;
  }
  summary {
    cursor: pointer;
    font-size: 0.82rem;
    color: var(--fg-muted);
  }
  dl {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(11rem, 1fr));
    gap: 0.5rem 1rem;
    margin: 0.6rem 0;
  }
  dt {
    font-size: 0.72rem;
    color: var(--fg-muted);
  }
  dd {
    margin: 0;
    font-variant-numeric: tabular-nums;
  }
  table {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.82rem;
  }
  caption {
    text-align: left;
    font-size: 0.72rem;
    color: var(--fg-muted);
    padding-bottom: 0.3rem;
  }
  th,
  td {
    padding: 0.25rem 0.4rem;
    text-align: left;
    font-weight: 400;
  }
  thead th {
    font-size: 0.72rem;
    color: var(--fg-muted);
    border-bottom: 1px solid var(--border);
  }
  .num {
    text-align: right;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  td.num {
    position: relative;
  }
  .bar {
    position: absolute;
    right: 0;
    top: 20%;
    bottom: 20%;
    background: var(--accent);
    opacity: 0.16;
    border-radius: 2px;
  }
  .share {
    position: relative;
  }
</style>
