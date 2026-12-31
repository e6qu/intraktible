<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- The bench under a flow's Test tab: backtest a dataset, sweep one input,
     keep and run assertions, decide a batch, and promote a batch to pre-approvals. -->
<script lang="ts">
  import {
    batchDecide,
    preapproveBatch,
    getAssertions,
    setAssertions,
    runAssertions,
    type AssertionReport,
    backtestFlow,
    whatif,
    type SweepReport,
    type Flow,
    type BacktestReport,
    type BatchReport,
    type PreApproveBatchReport,
    type Disposition,
    type Environment
  } from '#lib/api';
  import { toast } from '#lib/toast';
  import { appHref } from '#lib/paths';
  import { roleAtLeast } from '#lib/roles';
  import { msg, sampleValue, type SchemaProp } from './shared';
  import { user } from '#lib/session';

  // env and the entity are the ones chosen for a test run; inputSchema is the
  // draft's. active is whether the Test tab is showing; datasets and reports are
  // kept while it is not. onaction tells the page an action started; onrecorded
  // that decisions were recorded, so its metrics are stale.
  let {
    flow,
    flowId,
    env,
    inputSchema,
    hasInputSchema,
    entityType,
    entityID,
    active,
    onaction,
    onrecorded
  }: {
    flow: Flow;
    flowId: string;
    env: Environment;
    inputSchema: unknown;
    hasInputSchema: boolean;
    entityType: string;
    entityID: string;
    active: boolean;
    onaction: () => void;
    onrecorded: () => Promise<void>;
  } = $props();

  // API calls authenticate via the session cookie (empty key -> no X-Api-Key header).
  const key = '';

  // A varied N-row dataset derived from the same schema: numbers spread ±40%
  // deterministically, enums cycle, booleans alternate — enough dispersion for a
  // backtest/what-if/batch to show real outcome mix instead of N identical rows.
  function sampleRow(i: number): Record<string, unknown> {
    const props = (inputSchema as { properties?: Record<string, SchemaProp> } | undefined)
      ?.properties;
    if (!props) throw new Error('sample dataset requires a published input schema');
    return Object.fromEntries(
      Object.entries(props).map(([k, p]) => {
        if (Array.isArray(p?.enum) && p.enum.length) return [k, p.enum[i % p.enum.length]];
        const v = sampleValue(p);
        if (typeof v === 'number') {
          const spread = v * (0.6 + (0.8 * ((i * 7) % 10)) / 9);
          return [k, p?.type === 'integer' ? Math.round(spread) : Math.round(spread * 100) / 100];
        }
        if (typeof v === 'boolean') return [k, i % 2 === 0];
        return [k, v];
      })
    );
  }
  const sampleDatasetJson = () =>
    JSON.stringify(
      Array.from({ length: 8 }, (_, i) => sampleRow(i)),
      null,
      2
    );
  const firstNumericField = $derived.by(() => {
    const props = (inputSchema as { properties?: Record<string, SchemaProp> } | undefined)
      ?.properties;
    if (!props) return null;
    const hit = Object.entries(props).find(
      ([, p]) => p?.type === 'number' || p?.type === 'integer'
    );
    return hit ? { name: hit[0], base: Number(sampleValue(hit[1])) } : null;
  });
  function sampleWhatIf() {
    const f = firstNumericField;
    if (!f) throw new Error('what-if sample requires a numeric schema field');
    wiField = f.name;
    wiValues = [0.5, 0.75, 1, 1.25, 1.5].map((m) => Math.round(f.base * m * 100) / 100).join(', ');
    wiBase = JSON.stringify(sampleRow(0), null, 2);
  }

  let btDataset = $state('[\n  {}\n]');
  let btCompare = $state('');
  let btReport = $state<BacktestReport | null>(null);
  let btRunning = $state(false);
  async function runBacktest() {
    onaction();
    btReport = null;
    if (!flow) return;
    btRunning = true;
    try {
      const dataset = JSON.parse(btDataset) as Record<string, unknown>[];
      const body: { compare_version?: number; dataset: Record<string, unknown>[] } = { dataset };
      const cv = parseInt(btCompare, 10);
      if (!Number.isNaN(cv) && cv > 0) body.compare_version = cv;
      btReport = await backtestFlow(key, flowId, body);
      toast.success(`Backtested ${btReport.summary.total} records`);
    } catch (e) {
      toast.error(msg(e));
    } finally {
      btRunning = false;
    }
  }

  // What-if: sweep one input field across values and see how the outcome shifts
  let wiBase = $state('{}');
  let wiField = $state('');
  let wiValues = $state('');
  let wiReport = $state<SweepReport | null>(null);
  let wiRunning = $state(false);
  async function runWhatif() {
    onaction();
    wiReport = null;
    if (!flow) return;
    wiRunning = true;
    try {
      const base = JSON.parse(wiBase) as Record<string, unknown>;
      // Values are comma-separated; numbers parse as numbers, everything else as a string.
      const values = wiValues
        .split(',')
        .map((v) => v.trim())
        .filter(Boolean)
        .map((v) => (Number.isNaN(Number(v)) ? v : Number(v)));
      if (!wiField.trim() || values.length === 0) {
        toast.error('Enter a field and at least one value');
        return;
      }
      wiReport = await whatif(key, flowId, { base, field: wiField.trim(), values });
      toast.success(`Swept ${values.length} values — ${wiReport.transitions} transition(s)`);
    } catch (e) {
      toast.error(msg(e));
    } finally {
      wiRunning = false;
    }
  }

  // Batch decisioning: decide a whole dataset, each row a recorded decision
  let batchDataset = $state('[\n  {}\n]');
  let batchReport = $state<BatchReport | null>(null);
  let batchRunning = $state(false);
  async function runBatch() {
    onaction();
    batchReport = null;
    if (!flow) return;
    batchRunning = true;
    try {
      const dataset = JSON.parse(batchDataset) as Record<string, unknown>[];
      const entity = entityType && entityID ? { type: entityType, id: entityID } : undefined;
      batchReport = await batchDecide(key, flow.slug, env, dataset, entity);
      toast.success(
        `Decided ${batchReport.total} (${batchReport.completed} ok, ${batchReport.rejected} rejected)`
      );
      await onrecorded();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      batchRunning = false;
    }
  }

  // Promote a batch into pre-approvals: grant a time-boxed pre-decision for
  // every row the bound policy approves, keyed by a field in each row. ---
  let paEntityType = $state('applicant');
  let paEntityKey = $state('applicant_id');
  let paDisposition = $state<Disposition>('approve');
  let paValidDays = $state(30);
  let paReport = $state<PreApproveBatchReport | null>(null);
  let paRunning = $state(false);
  async function runPreapproveBatch() {
    onaction();
    paReport = null;
    if (!flow) return;
    // A cleared number input binds as null in Svelte 5; reject it rather than
    // posting valid_days:null (or a non-positive window) to the API.
    if (!Number.isInteger(paValidDays) || paValidDays < 1) {
      toast.error('Valid days must be a whole number of at least 1.');
      return;
    }
    paRunning = true;
    try {
      const dataset = JSON.parse(batchDataset) as Record<string, unknown>[];
      paReport = await preapproveBatch(key, flow.slug, env, {
        dataset,
        entity_type: paEntityType.trim(),
        entity_key: paEntityKey.trim(),
        disposition: paDisposition,
        valid_days: paValidDays
      });
      toast.success(
        `Granted ${paReport.granted} pre-approval${paReport.granted === 1 ? '' : 's'} of ${paReport.total}`
      );
      await onrecorded();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      paRunning = false;
    }
  }

  const ASSERT_PLACEHOLDER =
    '[\n  {\n    "name": "example",\n    "input": {},\n    "expect": {}\n  }\n]';
  let assertText = $state(ASSERT_PLACEHOLDER);
  let assertReport = $state<AssertionReport | null>(null);
  let assertBusy = $state(false);
  async function loadAssertions() {
    const requested = flowId;
    try {
      const cases = await getAssertions(key, flowId);
      if (flowId !== requested) return; // dropped: a newer flow loaded mid-request
      // A flow with no cases resets to the placeholder — otherwise the previous
      // flow's assertions would stay editable (and saveable) onto this flow.
      assertText = cases.length ? JSON.stringify(cases, null, 2) : ASSERT_PLACEHOLDER;
    } catch (e) {
      if (flowId !== requested) return;
      // Reset the editor (the previous flow's cases must not be saveable here)
      // and surface the failure rather than quietly showing the placeholder.
      assertText = ASSERT_PLACEHOLDER;
      toast.error(msg(e));
    }
  }
  async function saveAssertions() {
    onaction();
    assertBusy = true;
    try {
      const cases = JSON.parse(assertText);
      await setAssertions(key, flowId, cases);
      toast.success('Assertions saved');
    } catch (e) {
      toast.error(msg(e));
    } finally {
      assertBusy = false;
    }
  }
  async function runAssertionsNow() {
    onaction();
    assertReport = null;
    assertBusy = true;
    try {
      assertReport = await runAssertions(key, flowId);
      toast.success(`${assertReport.passed}/${assertReport.total} assertions passed`);
    } catch (e) {
      toast.error(msg(e));
    } finally {
      assertBusy = false;
    }
  }

  // The saved cases belong to one flow and are read as one caller.
  $effect(() => {
    void flowId;
    void $user?.actor;
    btReport = null;
    wiReport = null;
    batchReport = null;
    paReport = null;
    assertReport = null;
    // Synchronously, not just when loadAssertions settles: the previous flow's
    // cases must not be editable or saveable onto this flow even mid-fetch.
    assertText = ASSERT_PLACEHOLDER;
    void loadAssertions();
  });
</script>

{#if active}
  <section>
    <h2>Backtest</h2>
    <p class="muted">
      Replay a dataset of inputs through the published flow — nothing is recorded. Leave the compare
      version blank to check the latest version, or set it to diff two versions before deploying.
    </p>
    <div class="row">
      <input
        bind:value={btCompare}
        placeholder="compare version (optional)"
        aria-label="compare version"
        size="20"
        inputmode="numeric"
      />
      <button onclick={runBacktest} disabled={!flow || btRunning} data-testid="run-backtest">
        {btRunning ? 'Running…' : 'Run backtest'}
      </button>
      <button
        type="button"
        class="link"
        onclick={() => (btDataset = sampleDatasetJson())}
        disabled={!hasInputSchema}
        title={hasInputSchema
          ? 'Prefill a varied 8-row dataset from the input schema'
          : 'This version has no input schema — publish one to generate a sample'}
        data-testid="sample-backtest"
      >
        Sample dataset
      </button>
    </div>
    <textarea
      bind:value={btDataset}
      aria-label="backtest dataset"
      rows="4"
      placeholder={'[\n  {"score": 720},\n  {"score": 540}\n]'}></textarea>
    {#if btReport}
      <div class="metrics" data-testid="backtest-summary">
        <span>{btReport.summary.total} records</span>
        <span class="ok">{btReport.summary.baseline_completed} completed</span>
        {#if btReport.summary.baseline_failed > 0}
          <span class="err">{btReport.summary.baseline_failed} failed</span>
        {/if}
        {#if btReport.summary.compare}
          <span class="changed">{btReport.summary.changed} changed</span>
        {/if}
      </div>
      {#if btReport.summary.compare && btReport.records.length > 0}
        <div class="table-wrap">
          <table class="bt-table">
            <thead>
              <tr><th>#</th><th>Baseline</th><th>Candidate</th></tr>
            </thead>
            <tbody>
              {#each btReport.records as rec (rec.index)}
                <tr>
                  <td>{rec.index}</td>
                  <td>{rec.baseline.error || JSON.stringify(rec.baseline.output)}</td>
                  <td>{rec.candidate?.error || JSON.stringify(rec.candidate?.output)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    {/if}
  </section>

  <section>
    <h2>What-if</h2>
    <p class="muted">
      Sweep one input field across a range and see how the decision shifts — nothing is recorded. A
      transition flags where the outcome changes (e.g. where an approve flips to a decline).
    </p>
    <div class="row">
      <input
        bind:value={wiField}
        placeholder="field (e.g. score)"
        aria-label="whatif field"
        size="16"
      />
      <input
        bind:value={wiValues}
        placeholder="values, comma-separated (e.g. 600, 650, 700)"
        aria-label="whatif values"
        size="30"
      />
      <button onclick={runWhatif} disabled={!flow || wiRunning} data-testid="run-whatif">
        {wiRunning ? 'Running…' : 'Run what-if'}
      </button>
      <button
        type="button"
        class="link"
        onclick={sampleWhatIf}
        disabled={!firstNumericField}
        title={firstNumericField
          ? 'Prefill a sweep over the schema’s first numeric field'
          : 'Needs a numeric field in the published input schema'}
        data-testid="sample-whatif"
      >
        Sample sweep
      </button>
    </div>
    <textarea
      bind:value={wiBase}
      aria-label="whatif base input"
      rows="2"
      placeholder={'{ "other_field": 1 }'}></textarea>
    {#if wiReport}
      <div class="metrics" data-testid="whatif-summary">
        <span>{wiReport.points.length} values</span>
        <span class="changed">{wiReport.transitions} transition(s)</span>
      </div>
      <div class="table-wrap">
        <table class="bt-table" data-testid="whatif-table">
          <thead>
            <tr><th>{wiReport.field}</th><th>Outcome</th></tr>
          </thead>
          <tbody>
            {#each wiReport.points as pt, i (i)}
              <tr class={{ 'changed-row': pt.changed }}>
                <td>{JSON.stringify(pt.value)}</td>
                <td>{pt.error || JSON.stringify(pt.output)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <section>
    <h2>Assertions</h2>
    <p class="muted">
      Stored input→expected tests, run through the pure engine (no recorded decision). A case passes
      when every field in <code>expect</code> equals the flow's output. Failing assertions block a
      <b>promote</b> (override with force).
    </p>
    <div class="row">
      <button
        onclick={saveAssertions}
        disabled={!flow || assertBusy || !roleAtLeast($user?.role, 'editor')}
        title={!roleAtLeast($user?.role, 'editor') ? 'Requires the editor role' : undefined}
        data-testid="save-assertions"
      >
        Save tests
      </button>
      <button
        onclick={runAssertionsNow}
        disabled={!flow || assertBusy}
        data-testid="run-assertions"
      >
        Run tests
      </button>
    </div>
    <textarea bind:value={assertText} aria-label="assertion cases" rows="6" spellcheck="false"
    ></textarea>
    {#if assertReport}
      <div class="metrics" data-testid="assert-summary">
        <span>{assertReport.total} cases</span>
        <span class="ok">{assertReport.passed} passed</span>
        {#if assertReport.failed > 0}<span class="err">{assertReport.failed} failed</span>{/if}
      </div>
      <div class="table-wrap">
        <table class="bt-table">
          <thead>
            <tr><th>Case</th><th>Result</th><th>Detail</th></tr>
          </thead>
          <tbody>
            {#each assertReport.results as r (r.name)}
              <tr>
                <td>{r.name}</td>
                <td class={r.passed ? 'ok' : 'err'}>{r.passed ? 'pass' : 'fail'}</td>
                <td>
                  {r.error ||
                    (r.mismatch && r.mismatch.length ? `mismatch: ${r.mismatch.join(', ')}` : 'ok')}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <section>
    <h2>Batch decide</h2>
    <p class="muted">
      Decide a whole dataset on the <b>{env}</b> environment (from Test run above) — each row is a
      <b>recorded</b> decision (it shows in history, metrics, and the audit log), unlike a backtest. Up
      to 500 rows.
    </p>
    <div class="row">
      <button
        onclick={runBatch}
        disabled={!flow || batchRunning || !roleAtLeast($user?.role, 'operator')}
        title={!roleAtLeast($user?.role, 'operator')
          ? 'Each row is a recorded decision — requires the operator role'
          : undefined}
        data-testid="run-batch"
      >
        {batchRunning ? 'Deciding…' : 'Run batch'}
      </button>
      <button
        type="button"
        class="link"
        onclick={() => (batchDataset = sampleDatasetJson())}
        disabled={!hasInputSchema}
        title={hasInputSchema
          ? 'Prefill a varied 8-row dataset from the input schema'
          : 'This version has no input schema — publish one to generate a sample'}
        data-testid="sample-batch"
      >
        Sample dataset
      </button>
    </div>
    <textarea
      bind:value={batchDataset}
      aria-label="batch dataset"
      rows="4"
      placeholder={'[\n  {"score": 720},\n  {"score": 540}\n]'}></textarea>
    {#if batchReport}
      <div class="metrics" data-testid="batch-summary">
        <span>{batchReport.total} decided</span>
        <span class="ok">{batchReport.completed} completed</span>
        {#if batchReport.failed > 0}<span class="err">{batchReport.failed} failed</span>{/if}
        {#if batchReport.rejected > 0}<span class="changed">
            {batchReport.rejected} rejected
          </span>{/if}
      </div>
      <div class="table-wrap">
        <table class="bt-table">
          <thead>
            <tr>
              <th>#</th><th>Status</th><th>Disposition</th><th>Decision</th><th>Detail</th>
            </tr>
          </thead>
          <tbody>
            {#each batchReport.results as r (r.index)}
              <tr>
                <td>{r.index}</td>
                <td
                  class={r.status === 'completed'
                    ? 'ok'
                    : r.status === 'failed'
                      ? 'err'
                      : 'changed'}
                >
                  {r.status}
                </td>
                <td>{r.disposition ?? '—'}</td>
                <td>
                  {#if r.decision_id}<a href={appHref(`/decisions/${r.decision_id}`)}>
                      view
                    </a>{:else}—{/if}
                </td>
                <td>{r.error || JSON.stringify(r.data)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <section>
    <h2>Promote to pre-approvals</h2>
    <p class="muted">
      Run the dataset above through the flow's bound <a href={appHref('/policies')}>policy</a>
      and grant a time-boxed <a href={appHref('/preapprovals')}>pre-approval</a> for every row it disposes
      to the chosen disposition — keyed by a field in each row. Each grant's decision output becomes the
      stored offer terms, honored instantly the next time that entity is decided.
    </p>
    <div class="row pa-controls">
      <label>
        Entity type
        <input
          bind:value={paEntityType}
          aria-label="pre-approve entity type"
          placeholder="applicant"
        />
      </label>
      <label>
        Key field
        <input
          bind:value={paEntityKey}
          aria-label="pre-approve entity key"
          placeholder="applicant_id"
        />
      </label>
      <label>
        Grant on
        <select bind:value={paDisposition} aria-label="pre-approve disposition">
          <option value="approve">approve</option>
          <option value="decline">decline</option>
        </select>
      </label>
      <label>
        Valid (days)
        <input
          type="number"
          min="1"
          max="3650"
          bind:value={paValidDays}
          aria-label="pre-approve valid days"
        />
      </label>
      <button
        onclick={runPreapproveBatch}
        disabled={!flow ||
          paRunning ||
          !paEntityType.trim() ||
          !paEntityKey.trim() ||
          !roleAtLeast($user?.role, 'editor')}
        title={!roleAtLeast($user?.role, 'editor')
          ? 'Granting pre-approvals from a run requires the editor role'
          : undefined}
        data-testid="run-preapprove"
      >
        {paRunning ? 'Granting…' : 'Promote'}
      </button>
    </div>
    {#if paReport}
      <div class="metrics" data-testid="preapprove-summary">
        <span>{paReport.total} rows</span>
        <span class="ok">{paReport.granted} granted</span>
        {#if paReport.skipped > 0}<span class="changed">{paReport.skipped} skipped</span>{/if}
        {#if paReport.failed > 0}<span class="err">{paReport.failed} failed</span>{/if}
        {#if paReport.rejected > 0}<span class="changed">
            {paReport.rejected} rejected
          </span>{/if}
      </div>
      <div class="table-wrap">
        <table class="bt-table">
          <thead>
            <tr>
              <th>#</th><th>Entity</th><th>Disposition</th><th>Granted</th><th>Detail</th>
            </tr>
          </thead>
          <tbody>
            {#each paReport.results as r (r.index)}
              <tr>
                <td>{r.index}</td>
                <td>{r.entity_id || '—'}</td>
                <td>{r.disposition ?? '—'}</td>
                <td class={r.granted ? 'ok' : 'changed'}>{r.granted ? 'yes' : 'no'}</td>
                <td>{r.error || r.reason || (r.granted ? 'pre-approved' : '')}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>
{/if}

<style>
  .row {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
    margin: 0.5rem 0;
    align-items: center;
  }
  .pa-controls {
    align-items: flex-end;
  }
  .pa-controls label {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    font-size: 0.8rem;
    color: var(--fg-subtle);
  }
  .pa-controls input {
    width: 9rem;
  }
  input,
  button,
  select,
  textarea {
    font: inherit;
    padding: 0.3rem 0.5rem;
  }
  textarea {
    width: 100%;
    font-family: var(--font-mono);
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
  button.link {
    background: none;
    border: none;
    padding: 0.15rem 0.2rem;
    color: var(--fg);
    cursor: pointer;
    text-align: left;
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    flex: 1;
    min-width: 0;
    justify-content: flex-start;
  }
  button.link:hover {
    color: var(--link);
    background: none;
  }
  .metrics {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.9rem;
    margin: 0.5rem 0;
    padding: 0.5rem 0.7rem;
    border: 1px solid var(--border);
    border-radius: var(--radius);
    background: var(--surface);
    font-size: 0.88rem;
  }
  .err {
    color: var(--danger);
  }
  .ok {
    color: var(--ok);
  }
  .changed {
    color: var(--accent);
    font-weight: 600;
  }
  .bt-table {
    width: 100%;
    border-collapse: collapse;
    margin-top: 0.5rem;
    font-size: 0.82rem;
  }
  .bt-table th,
  .bt-table td {
    border: 1px solid var(--border);
    padding: 0.35rem 0.5rem;
    text-align: left;
    vertical-align: top;
    word-break: break-word;
  }
  .bt-table th {
    color: var(--fg-subtle);
    font-weight: 600;
  }
  .changed-row td {
    background: color-mix(in srgb, var(--accent) 12%, transparent);
  }
  .muted {
    font-size: 0.8rem;
    color: var(--fg-subtle);
    margin: 0.5rem 0 0.2rem;
  }
</style>
