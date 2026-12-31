<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- The structured editor for the selected node's configuration: one form per
     node type that has one. The raw JSON stays available on the page for every type. -->
<script lang="ts">
  import type { ReusableComponent } from '#lib/api';
  import ConnectReference from '#lib/ConnectReference.svelte';
  import AgentReference from '#lib/AgentReference.svelte';
  import { asText, asNum, asCsv, fromCsv, asCellText, parseCell } from '#lib/nodeconfig';
  import type { EditNode } from './shared';

  // nodeCfg reads the selected node's configuration as an object; patchCfg merges
  // a change into it and writes it back. Both are the page's, which owns the graph.
  let {
    selected,
    reusableComponents,
    nodeCfg,
    patchCfg
  }: {
    selected: EditNode;
    reusableComponents: ReusableComponent[];
    nodeCfg: () => Record<string, unknown>;
    patchCfg: (patch: Record<string, unknown>) => void;
  } = $props();

  // API calls authenticate via the session cookie (empty key -> no X-Api-Key header).
  const key = '';

  // Rule node: rules[] = {when, then:[{target,expr}]} (two-level repeater)
  type Assign = { target?: string; expr?: string };
  type RuleClause = { when?: string; then?: Assign[] };
  function ruleClauses(): RuleClause[] {
    const r = nodeCfg().rules;
    return Array.isArray(r) ? (r as RuleClause[]) : [];
  }
  function ruleThen(i: number): Assign[] {
    const t = ruleClauses().at(i)?.then;
    return Array.isArray(t) ? t : [];
  }
  function addRule() {
    patchCfg({ rules: [...ruleClauses(), { when: '', then: [] }] });
  }
  function removeRule(i: number) {
    patchCfg({ rules: ruleClauses().filter((_, j) => j !== i) });
  }
  function setRuleWhen(i: number, when: string) {
    patchCfg({ rules: ruleClauses().map((c, j) => (j === i ? { ...c, when } : c)) });
  }
  function addRuleThen(i: number) {
    patchCfg({
      rules: ruleClauses().map((c, j) =>
        j === i ? { ...c, then: [...ruleThen(i), { target: '', expr: '' }] } : c
      )
    });
  }
  function removeRuleThen(i: number, k: number) {
    patchCfg({
      rules: ruleClauses().map((c, j) =>
        j === i ? { ...c, then: ruleThen(i).filter((_, m) => m !== k) } : c
      )
    });
  }
  function setRuleThen(i: number, k: number, patch: Assign) {
    patchCfg({
      rules: ruleClauses().map((c, j) =>
        j === i ? { ...c, then: ruleThen(i).map((t, m) => (m === k ? { ...t, ...patch } : t)) } : c
      )
    });
  }

  // Scorecard node: factors[] = {when, weight}, output?
  type Factor = { when?: string; weight?: number };
  function factors(): Factor[] {
    const f = nodeCfg().factors;
    return Array.isArray(f) ? (f as Factor[]) : [];
  }
  function addFactor() {
    patchCfg({ factors: [...factors(), { when: '', weight: 0 }] });
  }
  function removeFactor(i: number) {
    patchCfg({ factors: factors().filter((_, j) => j !== i) });
  }
  function setFactor(i: number, patch: Factor) {
    patchCfg({ factors: factors().map((f, j) => (j === i ? { ...f, ...patch } : f)) });
  }

  // Scorecard bands: bands[] = {min, label, reason_codes:[{code, description}]}; the
  // summed score falls into the highest band whose min it reaches, labelling the
  // outcome (a grade) and emitting that band's adverse-action reason codes.
  type BandCode = { code?: string; description?: string };
  type Band = { min?: number; label?: string; reason_codes?: BandCode[] };
  function bands(): Band[] {
    const b = nodeCfg().bands;
    return Array.isArray(b) ? (b as Band[]) : [];
  }
  function addBand() {
    patchCfg({ bands: [...bands(), { min: 0, label: '', reason_codes: [] }] });
  }
  function removeBand(i: number) {
    patchCfg({ bands: bands().filter((_, j) => j !== i) });
  }
  function setBand(i: number, patch: Band) {
    patchCfg({ bands: bands().map((b, j) => (j === i ? { ...b, ...patch } : b)) });
  }
  function bandCodes(i: number): BandCode[] {
    const c = bands().at(i)?.reason_codes;
    return Array.isArray(c) ? c : [];
  }
  function addBandCode(i: number) {
    setBand(i, { reason_codes: [...bandCodes(i), { code: '', description: '' }] });
  }
  function removeBandCode(i: number, k: number) {
    setBand(i, { reason_codes: bandCodes(i).filter((_, j) => j !== k) });
  }
  function setBandCode(i: number, k: number, patch: BandCode) {
    setBand(i, {
      reason_codes: bandCodes(i).map((c, j) => (j === k ? { ...c, ...patch } : c))
    });
  }

  // Reason node: reasons[] = {when, code, description}
  type Reason = { when?: string; code?: string; description?: string };
  function reasons(): Reason[] {
    const r = nodeCfg().reasons;
    return Array.isArray(r) ? (r as Reason[]) : [];
  }
  function addReason() {
    patchCfg({ reasons: [...reasons(), { when: '', code: '', description: '' }] });
  }
  function removeReason(i: number) {
    patchCfg({ reasons: reasons().filter((_, j) => j !== i) });
  }
  function setReason(i: number, patch: Reason) {
    patchCfg({ reasons: reasons().map((r, j) => (j === i ? { ...r, ...patch } : r)) });
  }

  // Decision table: rows[] = {when, outputs:[{target,expr}]}, mode?
  type TableRow = { when?: string; outputs?: Assign[] };
  function tableRows(): TableRow[] {
    const r = nodeCfg().rows;
    return Array.isArray(r) ? (r as TableRow[]) : [];
  }
  function rowOutputs(i: number): Assign[] {
    const o = tableRows().at(i)?.outputs;
    return Array.isArray(o) ? o : [];
  }
  function addTableRow() {
    patchCfg({ rows: [...tableRows(), { when: '', outputs: [] }] });
  }
  function removeTableRow(i: number) {
    patchCfg({ rows: tableRows().filter((_, j) => j !== i) });
  }
  function setRowWhen(i: number, when: string) {
    patchCfg({ rows: tableRows().map((r, j) => (j === i ? { ...r, when } : r)) });
  }
  function addRowOutput(i: number) {
    patchCfg({
      rows: tableRows().map((r, j) =>
        j === i ? { ...r, outputs: [...rowOutputs(i), { target: '', expr: '' }] } : r
      )
    });
  }
  function removeRowOutput(i: number, k: number) {
    patchCfg({
      rows: tableRows().map((r, j) =>
        j === i ? { ...r, outputs: rowOutputs(i).filter((_, m) => m !== k) } : r
      )
    });
  }
  function setRowOutput(i: number, k: number, patch: Assign) {
    patchCfg({
      rows: tableRows().map((r, j) =>
        j === i
          ? { ...r, outputs: rowOutputs(i).map((o, m) => (m === k ? { ...o, ...patch } : o)) }
          : r
      )
    });
  }

  // 2D matrix: rows[]/cols[] = {when}, cells[r][c] = literal, output?
  type AxisCond = { when?: string };
  function matrixRows(): AxisCond[] {
    const r = nodeCfg().rows;
    return Array.isArray(r) ? (r as AxisCond[]) : [];
  }
  function matrixCols(): AxisCond[] {
    const c = nodeCfg().cols;
    return Array.isArray(c) ? (c as AxisCond[]) : [];
  }
  function matrixCells(): unknown[][] {
    const c = nodeCfg().cells;
    return Array.isArray(c) ? (c as unknown[][]) : [];
  }
  function cellText(r: number, c: number): string {
    const row = matrixCells().at(r);
    return asCellText(Array.isArray(row) ? row.at(c) : undefined);
  }
  function addMatrixRow() {
    patchCfg({ rows: [...matrixRows(), { when: '' }] });
  }
  function addMatrixCol() {
    patchCfg({ cols: [...matrixCols(), { when: '' }] });
  }
  function setMatrixRowWhen(i: number, when: string) {
    patchCfg({ rows: matrixRows().map((a, j) => (j === i ? { when } : a)) });
  }
  function setMatrixColWhen(i: number, when: string) {
    patchCfg({ cols: matrixCols().map((a, j) => (j === i ? { when } : a)) });
  }
  // Rebuild a rectangular rows×cols cell grid, preserving existing values and
  // setting [r][c] to the parsed literal — no dynamic key writes.
  function setCell(r: number, c: number, raw: string) {
    const cur = matrixCells();
    const grid = matrixRows().map((_, ri) =>
      matrixCols().map((_, ci) => {
        if (ri === r && ci === c) return parseCell(raw);
        const row = cur.at(ri);
        return Array.isArray(row) ? row.at(ci) : undefined;
      })
    );
    patchCfg({ cells: grid });
  }

  // The selected assignment node's {target, expr} rows (empty when none/invalid).
  function assignmentRows(): { target?: string; expr?: string }[] {
    const a = nodeCfg().assignments;
    return Array.isArray(a) ? (a as { target?: string; expr?: string }[]) : [];
  }
  function setAssignment(i: number, patch: { target?: string; expr?: string }) {
    patchCfg({
      assignments: assignmentRows().map((row, j) => (j === i ? { ...row, ...patch } : row))
    });
  }
  function addAssignment() {
    patchCfg({ assignments: [...assignmentRows(), { target: '', expr: '' }] });
  }
  function removeAssignment(i: number) {
    patchCfg({ assignments: assignmentRows().filter((_, j) => j !== i) });
  }
</script>

{#if selected.type === 'split'}
  <label>
    condition <input
      value={asText(nodeCfg().condition)}
      oninput={(e) => patchCfg({ condition: e.currentTarget.value })}
      aria-label="condition"
    />
  </label>
{:else if selected.type === 'connect'}
  <ConnectReference
    value={asText(nodeCfg().connector)}
    onchange={(connector) => patchCfg({ connector })}
  />
  <label>
    output key <input
      value={asText(nodeCfg().output)}
      oninput={(e) => patchCfg({ output: e.currentTarget.value })}
      aria-label="connect output"
    />
  </label>
{:else if selected.type === 'ai'}
  <AgentReference config={nodeCfg()} apiKey={key} onpatch={patchCfg} />
  <label>
    output key <input
      value={asText(nodeCfg().output)}
      oninput={(e) => patchCfg({ output: e.currentTarget.value })}
      aria-label="ai output"
    />
  </label>
  <label>
    prompt <input
      value={asText(nodeCfg().prompt)}
      oninput={(e) => patchCfg({ prompt: e.currentTarget.value })}
      aria-label="ai prompt"
    />
  </label>
  <p class="muted">
    The prompt is this node's fixed instruction. A governed release also receives the decision's
    record so far as its input.
  </p>
{:else if selected.type === 'predict'}
  <label>
    model <input
      value={asText(nodeCfg().model)}
      oninput={(e) => patchCfg({ model: e.currentTarget.value })}
      aria-label="predict model"
      placeholder="risk"
    />
  </label>
  <label>
    output key <input
      value={asText(nodeCfg().output)}
      oninput={(e) => patchCfg({ output: e.currentTarget.value })}
      aria-label="predict output"
      placeholder="risk"
    />
  </label>
  <p class="muted">
    Reads <code>predict.&lt;output&gt;.probability</code> / <code>.score</code> downstream.
  </p>
{:else if selected.type === 'subflow'}
  {#if reusableComponents.filter((component) => !component.retired && component.latest > 0).length === 0}
    <p class="warn">Publish a reusable component before adding this reference.</p>
  {:else}
    <label>
      reusable component
      <select
        value={asText(nodeCfg().component_id)}
        onchange={(e) => {
          const component = reusableComponents.find(
            (item) => item.component_id === e.currentTarget.value
          );
          patchCfg({
            component_id: e.currentTarget.value,
            version: component?.latest
          });
        }}
        aria-label="reusable component"
      >
        <option value="">Choose a component</option>
        {#each reusableComponents.filter((component) => !component.retired && component.latest > 0) as component (component.component_id)}
          <option value={component.component_id}>{component.name}</option>
        {/each}
      </select>
    </label>
    {const selectedComponent = $derived(
      reusableComponents.find(
        (component) => component.component_id === asText(nodeCfg().component_id)
      )
    )}
    {#if selectedComponent}
      {const selectedVersion = $derived(
        selectedComponent.versions?.find(
          (version) => String(version.version) === asNum(nodeCfg().version)
        )
      )}
      <label>
        exact version
        <select
          value={asNum(nodeCfg().version)}
          onchange={(e) => patchCfg({ version: Number(e.currentTarget.value) })}
          aria-label="reusable component version"
        >
          {#each selectedComponent.versions ?? [] as version (version.version)}
            <option value={version.version}>
              v{version.version} · {version.etag.slice(0, 8)}
            </option>
          {/each}
        </select>
      </label>
      {#if selectedVersion}
        <details data-testid="subflow-runtime-contents">
          <summary>
            Pinned runtime contents · {selectedVersion.source_graph.nodes.length} nodes
          </summary>
          <ul>
            {#each selectedVersion.source_graph.nodes as node (node.id)}
              <li>
                <code>{node.id}</code> · {node.type}{node.name ? ` · ${node.name}` : ''}
              </li>
            {/each}
          </ul>
          <p class="muted">
            Contract:
            <code>{JSON.stringify(selectedVersion.input_schema ?? {})}</code>
            →
            <code>{JSON.stringify(selectedVersion.output_schema ?? {})}</code>
          </p>
        </details>
      {/if}
    {/if}
    <p class="muted">
      The exact immutable version is expanded and recorded when the changeset is reviewed.
    </p>
  {/if}
{:else if selected.type === 'manual_review'}
  <label>
    company_name expr <input
      value={asText(nodeCfg().company_name)}
      oninput={(e) => patchCfg({ company_name: e.currentTarget.value })}
      aria-label="company_name expr"
    />
  </label>
  <label>
    case_type expr <input
      value={asText(nodeCfg().case_type)}
      oninput={(e) => patchCfg({ case_type: e.currentTarget.value })}
      aria-label="case_type expr"
    />
  </label>
  <label>
    sla_days <input
      type="number"
      value={asText(nodeCfg().sla_days)}
      oninput={(e) =>
        patchCfg({
          sla_days: e.currentTarget.value === '' ? '' : Number(e.currentTarget.value)
        })}
      aria-label="sla_days"
    />
  </label>
  <label class="check">
    <input
      type="checkbox"
      checked={Boolean(nodeCfg().suspend)}
      onchange={(e) => patchCfg({ suspend: e.currentTarget.checked })}
      aria-label="suspend as a durable human task"
    /> Suspend — pause the decision here until a reviewer acts (a durable human task; it resumes from
    the decision's Resume control)
  </label>
  {#if nodeCfg().suspend}
    <label>
      output_key (where the reviewer's outcome is injected on resume) <input
        value={asText(nodeCfg().output_key)}
        oninput={(e) => patchCfg({ output_key: e.currentTarget.value })}
        placeholder="review"
        aria-label="output_key"
      />
    </label>
  {/if}
{:else if selected.type === 'output'}
  <label>
    fields (comma-separated; empty = whole context) <input
      value={asCsv(nodeCfg().fields)}
      oninput={(e) => patchCfg({ fields: fromCsv(e.currentTarget.value) })}
      aria-label="output fields"
    />
  </label>
{:else if selected.type === 'code'}
  <label>
    code (Starlark)
    <textarea
      value={asText(nodeCfg().code)}
      oninput={(e) => patchCfg({ code: e.currentTarget.value })}
      aria-label="code"
      rows="4"></textarea>
  </label>
{:else if selected.type === 'assignment'}
  <p class="muted">assignments</p>
  {#each assignmentRows() as row, i (i)}
    <div class="row">
      <input
        value={asText(row.target)}
        oninput={(e) => setAssignment(i, { target: e.currentTarget.value })}
        aria-label={`assignment ${i} target`}
        placeholder="target"
      />
      <input
        value={asText(row.expr)}
        oninput={(e) => setAssignment(i, { expr: e.currentTarget.value })}
        aria-label={`assignment ${i} expr`}
        placeholder="expr"
      />
      <button class="x" aria-label={`remove assignment ${i}`} onclick={() => removeAssignment(i)}>
        ✕
      </button>
    </div>
  {/each}
  <button onclick={addAssignment}>Add assignment</button>
{:else if selected.type === 'rule'}
  <p class="muted">rules (when → then assignments)</p>
  {#each ruleClauses() as clause, i (i)}
    <div class="clause">
      <div class="row">
        <input
          value={asText(clause.when)}
          oninput={(e) => setRuleWhen(i, e.currentTarget.value)}
          aria-label={`rule ${i} when`}
          placeholder="when"
        />
        <button class="x" aria-label={`remove rule ${i}`} onclick={() => removeRule(i)}> ✕ </button>
      </div>
      {#each ruleThen(i) as t, k (k)}
        <div class="row indent">
          <input
            value={asText(t.target)}
            oninput={(e) => setRuleThen(i, k, { target: e.currentTarget.value })}
            aria-label={`rule ${i} then ${k} target`}
            placeholder="target"
          />
          <input
            value={asText(t.expr)}
            oninput={(e) => setRuleThen(i, k, { expr: e.currentTarget.value })}
            aria-label={`rule ${i} then ${k} expr`}
            placeholder="expr"
          />
          <button
            class="x"
            aria-label={`remove rule ${i} then ${k}`}
            onclick={() => removeRuleThen(i, k)}
          >
            ✕
          </button>
        </div>
      {/each}
      <button onclick={() => addRuleThen(i)}>Add then</button>
    </div>
  {/each}
  <button onclick={addRule}>Add rule</button>
{:else if selected.type === 'scorecard'}
  <label>
    output key <input
      value={asText(nodeCfg().output)}
      oninput={(e) => patchCfg({ output: e.currentTarget.value })}
      aria-label="scorecard output"
    />
  </label>
  <p class="muted">factors (when → weight)</p>
  {#each factors() as f, i (i)}
    <div class="row">
      <input
        value={asText(f.when)}
        oninput={(e) => setFactor(i, { when: e.currentTarget.value })}
        aria-label={`factor ${i} when`}
        placeholder="when"
      />
      <input
        type="number"
        step="any"
        value={asNum(f.weight)}
        oninput={(e) =>
          setFactor(i, {
            weight: e.currentTarget.value === '' ? 0 : Number(e.currentTarget.value)
          })}
        aria-label={`factor ${i} weight`}
        placeholder="weight"
        size="6"
      />
      <button class="x" aria-label={`remove factor ${i}`} onclick={() => removeFactor(i)}>
        ✕
      </button>
    </div>
  {/each}
  <button onclick={addFactor}>Add factor</button>
  <label>
    band output key <input
      value={asText(nodeCfg().band)}
      oninput={(e) => patchCfg({ band: e.currentTarget.value })}
      aria-label="scorecard band output"
      placeholder="band"
    />
  </label>
  <p class="muted">bands (score ≥ min → grade + reason codes)</p>
  {#each bands() as b, i (i)}
    <div class="band">
      <div class="row">
        <input
          type="number"
          step="any"
          value={asNum(b.min)}
          oninput={(e) =>
            setBand(i, {
              min: e.currentTarget.value === '' ? 0 : Number(e.currentTarget.value)
            })}
          aria-label={`band ${i} min`}
          placeholder="min"
          size="6"
        />
        <input
          value={asText(b.label)}
          oninput={(e) => setBand(i, { label: e.currentTarget.value })}
          aria-label={`band ${i} label`}
          placeholder="grade"
        />
        <button class="x" aria-label={`remove band ${i}`} onclick={() => removeBand(i)}> ✕ </button>
      </div>
      {#each bandCodes(i) as c, k (k)}
        <div class="row bandcode">
          <input
            value={asText(c.code)}
            oninput={(e) => setBandCode(i, k, { code: e.currentTarget.value })}
            aria-label={`band ${i} code ${k}`}
            placeholder="code"
            size="8"
          />
          <input
            value={asText(c.description)}
            oninput={(e) => setBandCode(i, k, { description: e.currentTarget.value })}
            aria-label={`band ${i} code ${k} description`}
            placeholder="description"
          />
          <button
            class="x"
            aria-label={`remove band ${i} code ${k}`}
            onclick={() => removeBandCode(i, k)}
          >
            ✕
          </button>
        </div>
      {/each}
      <button onclick={() => addBandCode(i)}>Add reason code</button>
    </div>
  {/each}
  <button onclick={addBand}>Add band</button>
{:else if selected.type === 'reason'}
  <p class="muted">reason codes (when → code + description)</p>
  {#each reasons() as r, i (i)}
    <div class="row">
      <input
        value={asText(r.when)}
        oninput={(e) => setReason(i, { when: e.currentTarget.value })}
        aria-label={`reason ${i} when`}
        placeholder="when"
      />
      <input
        value={asText(r.code)}
        oninput={(e) => setReason(i, { code: e.currentTarget.value })}
        aria-label={`reason ${i} code`}
        placeholder="code"
        size="8"
      />
      <input
        value={asText(r.description)}
        oninput={(e) => setReason(i, { description: e.currentTarget.value })}
        aria-label={`reason ${i} description`}
        placeholder="description"
      />
      <button class="x" aria-label={`remove reason ${i}`} onclick={() => removeReason(i)}>
        ✕
      </button>
    </div>
  {/each}
  <button onclick={addReason}>Add reason</button>
{:else if selected.type === 'decision_table'}
  <label>
    hit policy
    <select
      value={asText(nodeCfg().hit) || 'first'}
      onchange={(e) => patchCfg({ hit: e.currentTarget.value, mode: undefined })}
      aria-label="decision table hit policy"
    >
      <option value="first">first match</option>
      <option value="unique">unique (one match, else conflict)</option>
      <option value="any">any (matches must agree)</option>
      <option value="rule_order">rule order (collect, ordered)</option>
      <option value="collect">collect (aggregate)</option>
    </select>
  </label>
  {#if (asText(nodeCfg().hit) || 'first') === 'collect'}
    <label>
      aggregate
      <select
        value={asText(nodeCfg().aggregate) || ''}
        onchange={(e) => patchCfg({ aggregate: e.currentTarget.value })}
        aria-label="decision table aggregate"
      >
        <option value="">list (all values)</option>
        <option value="sum">sum</option>
        <option value="min">min</option>
        <option value="max">max</option>
        <option value="count">count</option>
      </select>
    </label>
  {/if}
  <p class="muted">rows (when → outputs)</p>
  {#each tableRows() as row, i (i)}
    <div class="clause">
      <div class="row">
        <input
          value={asText(row.when)}
          oninput={(e) => setRowWhen(i, e.currentTarget.value)}
          aria-label={`row ${i} when`}
          placeholder="when"
        />
        <button class="x" aria-label={`remove row ${i}`} onclick={() => removeTableRow(i)}>
          ✕
        </button>
      </div>
      {#each rowOutputs(i) as o, k (k)}
        <div class="row indent">
          <input
            value={asText(o.target)}
            oninput={(e) => setRowOutput(i, k, { target: e.currentTarget.value })}
            aria-label={`row ${i} output ${k} target`}
            placeholder="target"
          />
          <input
            value={asText(o.expr)}
            oninput={(e) => setRowOutput(i, k, { expr: e.currentTarget.value })}
            aria-label={`row ${i} output ${k} expr`}
            placeholder="expr"
          />
          <button
            class="x"
            aria-label={`remove row ${i} output ${k}`}
            onclick={() => removeRowOutput(i, k)}
          >
            ✕
          </button>
        </div>
      {/each}
      <button onclick={() => addRowOutput(i)}>Add output</button>
    </div>
  {/each}
  <button onclick={addTableRow}>Add row</button>
{:else if selected.type === '2d_matrix'}
  <label>
    output key <input
      value={asText(nodeCfg().output)}
      oninput={(e) => patchCfg({ output: e.currentTarget.value })}
      aria-label="matrix output"
    />
  </label>
  <p class="muted">row conditions</p>
  {#each matrixRows() as r, i (i)}
    <div class="row">
      <input
        value={asText(r.when)}
        oninput={(e) => setMatrixRowWhen(i, e.currentTarget.value)}
        aria-label={`matrix row ${i} when`}
        placeholder="row when"
      />
    </div>
  {/each}
  <button onclick={addMatrixRow}>Add row</button>
  <p class="muted">column conditions</p>
  {#each matrixCols() as c, i (i)}
    <div class="row">
      <input
        value={asText(c.when)}
        oninput={(e) => setMatrixColWhen(i, e.currentTarget.value)}
        aria-label={`matrix col ${i} when`}
        placeholder="col when"
      />
    </div>
  {/each}
  <button onclick={addMatrixCol}>Add column</button>
  {#if matrixRows().length && matrixCols().length}
    <p class="muted">cells [row][col] (literal values)</p>
    {#each matrixRows() as r, i (i)}
      <div class="row">
        <span class="cellrow">{asText(r.when) || `row ${i}`}</span>
        {#each matrixCols() as c, j (j)}
          <input
            value={cellText(i, j)}
            oninput={(e) => setCell(i, j, e.currentTarget.value)}
            aria-label={`matrix cell ${i} ${j}`}
            title={asText(c.when)}
            size="6"
          />
        {/each}
      </div>
    {/each}
  {/if}
{/if}

<style>
  .row {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
    margin: 0.5rem 0;
    align-items: center;
  }
  .check {
    display: flex;
    align-items: flex-start;
    gap: 0.4rem;
    font-size: 0.82rem;
    color: var(--fg-muted);
  }
  .check input {
    width: auto;
    margin-top: 0.15rem;
    flex: none;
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
  ul li {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 0.15rem 0.3rem;
  }
  button.x {
    border: none;
    background: none;
    color: var(--fg-subtle);
    cursor: pointer;
    /* ≥24px touch/click target even though the glyph is small (WCAG 2.5.8). */
    min-width: 24px;
    min-height: 24px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 0.15rem;
  }
  button.x:hover {
    color: var(--danger);
    background: none;
  }
  .muted {
    font-size: 0.8rem;
    color: var(--fg-subtle);
    margin: 0.5rem 0 0.2rem;
  }
  .clause {
    border-left: 2px solid #8883;
    padding-left: 0.5rem;
    margin: 0.3rem 0;
  }
  .row.indent {
    margin-left: 1rem;
  }
  .band {
    border-left: 2px solid #8883;
    padding-left: 0.5rem;
    margin: 0.35rem 0;
  }
  .row.bandcode {
    margin-left: 1rem;
  }
  .cellrow {
    font-size: 0.75rem;
    color: var(--fg-subtle);
    min-width: 5rem;
  }
</style>
