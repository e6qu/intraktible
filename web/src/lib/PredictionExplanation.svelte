<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- Why a model scored an applicant as it did, read from what the decision
     recorded. One row per input: a bar from the centre line, right when the input
     raised the probability and left when it lowered it, with the signed movement
     beside it. Nothing is shown for a prediction the model did not explain. -->
<script lang="ts">
  import { explanations, percent, signed } from '#lib/prediction';

  let { output }: { output: unknown } = $props();

  const explained = $derived(explanations(output));
</script>

{#each explained as explanation (explanation.output)}
  {const widest = $derived(
    Math.max(...explanation.contributions.map((row) => Math.abs(row.value)), 0)
  )}
  <figure data-testid="prediction-explanation">
    <figcaption>
      <strong>{explanation.output}</strong> gives the reference applicant
      {percent(explanation.referenceProbability)} and this one
      <strong>{percent(explanation.probability)}</strong>{#if explanation.points !== undefined},
        <strong data-testid="prediction-points">
          {Math.round(explanation.points)} points
        </strong>{/if}.
    </figcaption>
    {#if explanation.contributions.length}
      <table>
        <thead>
          <tr>
            <th scope="col">Input</th>
            <th scope="col" class="scale">
              <span>lowers</span><span>raises the probability</span>
            </th>
            <th scope="col" class="num">Log-odds</th>
          </tr>
        </thead>
        <tbody>
          {#each explanation.contributions as row (row.feature)}
            {const share = $derived(widest > 0 ? (Math.abs(row.value) / widest) * 50 : 0)}
            <tr>
              <th scope="row">{row.feature}</th>
              <td class="track" aria-hidden="true">
                <span
                  class="bar"
                  style:width={`${share}%`}
                  style:left={row.value < 0 ? `${50 - share}%` : '50%'}
                ></span>
              </td>
              <td class="num">{signed(row.value)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    {/if}
  </figure>
{/each}

<style>
  figure {
    margin: 0.5rem 0 0;
    padding: 0.6rem 0.7rem;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: var(--surface-1);
  }
  figcaption {
    font-size: 0.82rem;
    color: var(--fg-muted);
  }
  figcaption strong {
    color: var(--fg);
    font-weight: 600;
  }
  table {
    width: 100%;
    border-collapse: collapse;
    margin-top: 0.5rem;
    font-size: 0.8rem;
  }
  th,
  td {
    padding: 0.2rem 0.4rem;
    text-align: left;
    font-weight: 400;
  }
  thead th {
    font-size: 0.7rem;
    color: var(--fg-muted);
    border-bottom: 1px solid var(--border);
  }
  th[scope='row'] {
    font-family: var(--font-mono);
    white-space: nowrap;
    width: 1%;
  }
  .scale {
    display: flex;
    justify-content: space-between;
  }
  .num {
    text-align: right;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    width: 1%;
  }
  .track {
    position: relative;
    height: 1.3rem;
    /* The centre line: no movement. */
    background: linear-gradient(var(--border-strong), var(--border-strong)) center / 1px 100%
      no-repeat;
  }
  .bar {
    position: absolute;
    top: 22%;
    bottom: 22%;
    min-width: 2px;
    background: var(--accent);
    border-radius: 2px;
  }
</style>
