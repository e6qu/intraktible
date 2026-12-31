<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<script lang="ts">
  import PredictionExplanation from '#lib/PredictionExplanation.svelte';
  import { page } from '$app/state';
  import Icon from '#lib/Icon.svelte';
  import Copyable from '#lib/Copyable.svelte';
  import { effectReference } from '#lib/agent-node';
  import Breadcrumb from '#lib/Breadcrumb.svelte';
  import CommentThread from '#lib/CommentThread.svelte';
  import Skeleton from '#lib/Skeleton.svelte';
  import {
    getDecision,
    exportDecision,
    resumeDecision,
    decisionCounterfactual,
    adverseActionNotice,
    issuedAdverseActionNotice,
    getAdverseAction,
    issueAdverseAction,
    listDeliveries,
    listWebhooks,
    redriveDelivery,
    ADVERSE_ACTION_DELIVERY_KIND,
    type Delivery,
    type Webhook,
    getReconsideration,
    recordReconsideration,
    decisionExplanation,
    getContest,
    recordContest,
    listOutcomes,
    recordOutcome,
    correctOutcome,
    ApiError,
    type Decision,
    type Counterfactual,
    type RunExportFormat,
    type AdverseActionIssuance,
    type Reconsideration,
    type Contest,
    type BusinessOutcome,
    type OutcomeKind
  } from '#lib/api';
  import { toast } from '#lib/toast';
  import { appHref } from '#lib/paths';
  import { user } from '#lib/session';
  import { roleAtLeast } from '#lib/roles';
  import Badge from '#lib/Badge.svelte';
  import { statusTone, dispositionTone, deliveryTone } from '#lib/badge';
  import { nodeAccent } from '#lib/nodevis';
  import Hint from '#lib/Hint.svelte';

  // API calls authenticate via the session cookie (empty key → no X-Api-Key).
  const key = '';
  // Derive from the route param so navigating between sibling decisions reloads.
  const id = $derived(page.params.decisionId ?? '');
  let d = $state<Decision | null>(null);
  let error = $state('');
  // A missing decision (real 404) gets the "stale link" copy; any other failure
  // surfaces the server's actual message rather than masquerading as not-found.
  let notFound = $state(false);
  let outcomes = $state<BusinessOutcome[]>([]);
  let outcomeBusy = $state(false);
  let outcomeEditing = $state<BusinessOutcome | null>(null);
  let outcomeKey = $state('');
  let outcomeKind = $state<OutcomeKind>('binary');
  let outcomeValue = $state(1);
  let outcomeTime = $state('');
  let outcomeWindow = $state(30);
  let outcomeSystem = $state('');
  let outcomeRecord = $state('');
  let outcomeLineage = $state('');
  let outcomeLabelVersion = $state('v1');
  let outcomeReason = $state('');

  function msg(e: unknown): string {
    return e instanceof Error ? e.message : String(e);
  }
  function localNow(): string {
    const date = new Date();
    return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
  }
  function editOutcome(outcome: BusinessOutcome): void {
    outcomeEditing = outcome;
    outcomeKey = outcome.key;
    outcomeKind = outcome.kind;
    outcomeValue = outcome.current.value;
    outcomeTime = localNow();
    outcomeWindow = outcome.current.observation_window_days ?? 0;
    outcomeSystem = outcome.current.source.system;
    outcomeRecord = outcome.current.source.record_id;
    outcomeLineage = outcome.current.source.lineage ?? '';
    outcomeLabelVersion = outcome.current.label_version;
    outcomeReason = '';
  }
  function resetOutcomeForm(): void {
    outcomeEditing = null;
    outcomeKey = '';
    outcomeKind = 'binary';
    outcomeValue = 1;
    outcomeTime = localNow();
    outcomeWindow = 30;
    outcomeSystem = '';
    outcomeRecord = '';
    outcomeLineage = '';
    outcomeLabelVersion = 'v1';
    outcomeReason = '';
  }
  async function submitOutcome(): Promise<void> {
    if (outcomeBusy) return;
    outcomeBusy = true;
    try {
      const observation = {
        value: outcomeValue,
        event_time: new Date(outcomeTime).toISOString(),
        observation_window_days: outcomeWindow,
        source: {
          system: outcomeSystem.trim(),
          record_id: outcomeRecord.trim(),
          lineage: outcomeLineage.trim() || undefined
        },
        label_version: outcomeLabelVersion.trim()
      };
      if (outcomeEditing) {
        await correctOutcome(
          key,
          outcomeEditing.outcome_id,
          { ...observation, reason: outcomeReason.trim() },
          globalThis.crypto.randomUUID()
        );
        toast.success('Outcome correction appended');
      } else {
        await recordOutcome(
          key,
          { decision_id: id, key: outcomeKey.trim(), kind: outcomeKind, ...observation },
          globalThis.crypto.randomUUID()
        );
        toast.success('Business outcome recorded');
      }
      resetOutcomeForm();
      outcomes = await listOutcomes(key, { decision_id: id });
    } catch (e) {
      toast.error(msg(e));
    } finally {
      outcomeBusy = false;
    }
  }

  let notifying = $state(false);
  // Download either the current preview or the immutable artifact retained at
  // issuance. Wrapping the app fetch in a Blob keeps both paths working in Wasm.
  async function downloadNotice(issued = false) {
    notifying = true;
    try {
      const text = issued
        ? await issuedAdverseActionNotice(key, id)
        : await adverseActionNotice(key, id);
      const url = URL.createObjectURL(new Blob([text], { type: 'text/markdown' }));
      const a = document.createElement('a');
      a.href = url;
      a.download = `adverse-action-${id}${issued ? '-issued' : '-preview'}.md`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 0);
      toast.success(
        issued ? 'Downloaded the exact issued artifact.' : 'Downloaded the current notice preview.'
      );
    } catch (e) {
      toast.error(msg(e));
    } finally {
      notifying = false;
    }
  }
  let explaining = $state(false);
  // Download the GDPR Article 22 "how this decision was made & your rights" explanation.
  async function downloadExplanation() {
    explaining = true;
    try {
      const text = await decisionExplanation(key, id);
      const url = URL.createObjectURL(new Blob([text], { type: 'text/markdown' }));
      const a = document.createElement('a');
      a.href = url;
      a.download = `decision-explanation-${id}.md`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 0);
      toast.success('Downloaded the decision explanation.');
    } catch (e) {
      toast.error(msg(e));
    } finally {
      explaining = false;
    }
  }
  // The recorded issuance, contest, and human review form one regulatory state:
  // none of them may be presented as absent when the reads actually failed.
  let issuance = $state<AdverseActionIssuance | null>(null);
  let regulatoryError = $state('');
  let regulatoryLoading = $state(false);
  let issueMethod = $state('mail');
  // Named delivery channels the notice can be sent through, the one chosen, and
  // the durable deliveries of this decision's notice (newest first).
  let channels = $state<Webhook[]>([]);
  let issueChannel = $state('');
  let noticeDeliveries = $state<Delivery[]>([]);
  let redriving = $state(false);
  async function redriveNotice(deliveryId: string) {
    redriving = true;
    try {
      await redriveDelivery(key, deliveryId);
      toast.success('Delivery reopened.');
      await loadRegulatory();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      redriving = false;
    }
  }
  let issueConsumerReport = $state(false);
  let issuing = $state(false);
  const canIssue = $derived(roleAtLeast($user?.role, 'operator'));

  async function loadRegulatory(reqId = id) {
    if (!reqId) return;
    regulatoryLoading = true;
    regulatoryError = '';
    try {
      const [res, nextReview, nextContest, nextDeliveries, nextChannels] = await Promise.all([
        getAdverseAction(key, reqId, issueConsumerReport),
        getReconsideration(key, reqId),
        getContest(key, reqId),
        listDeliveries(key, { kind: ADVERSE_ACTION_DELIVERY_KIND, ref: reqId }),
        listWebhooks(key)
      ]);
      if (id !== reqId) return;
      issuance = res.issuance ?? null;
      noticeDeliveries = nextDeliveries;
      channels = nextChannels.filter((c) => !!c.name);
      if (!issueChannel && channels.length > 0) issueChannel = channels[0].name ?? '';
      review = nextReview;
      contest = nextContest;
    } catch (e) {
      if (id === reqId) regulatoryError = msg(e);
    } finally {
      if (id === reqId) regulatoryLoading = false;
    }
  }
  async function submitIssue() {
    issuing = true;
    try {
      const viaChannel = issueMethod === 'channel';
      await issueAdverseAction(key, id, {
        method: issueMethod,
        channel: viaChannel ? issueChannel : undefined,
        based_on_consumer_report: issueConsumerReport
      });
      toast.success(
        viaChannel
          ? `Adverse-action notice issued and sent to ${issueChannel}.`
          : 'Adverse-action notice recorded as issued.'
      );
      await loadRegulatory();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      issuing = false;
    }
  }
  // The Article 22 / ECOA human review of a solely-automated decline (null = none yet).
  let review = $state<Reconsideration | null>(null);
  let reviewBasis = $state('applicant_contest');
  let reviewOutcome = $state('upheld');
  let reviewRationale = $state('');
  let reviewing = $state(false);
  // Eligible only when the decline ran end to end with no person in the loop.
  const solelyAutomated = $derived(!!d && !d.case_id && !d.human_reviewed);

  // A contest the subject lodged against this decision (null = none logged).
  let contest = $state<Contest | null>(null);
  let contestChannel = $state('phone');
  let contestNote = $state('');
  let contesting = $state(false);

  async function submitContest() {
    contesting = true;
    try {
      await recordContest(key, id, {
        channel: contestChannel,
        note: contestNote.trim() || undefined
      });
      toast.success('Contest logged — awaiting review.');
      contestNote = '';
      await loadRegulatory();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      contesting = false;
    }
  }
  async function submitReview() {
    if (!reviewRationale.trim()) {
      toast.error('A rationale is required — a review with no reasoning is a rubber stamp.');
      return;
    }
    reviewing = true;
    try {
      await recordReconsideration(key, id, {
        basis: reviewBasis,
        outcome: reviewOutcome,
        rationale: reviewRationale.trim()
      });
      toast.success('Human review recorded.');
      reviewRationale = '';
      await loadRegulatory();
    } catch (e) {
      toast.error(msg(e));
    } finally {
      reviewing = false;
    }
  }
  function pretty(v: unknown): string {
    return v === undefined || v === null ? '—' : JSON.stringify(v, null, 2);
  }
  function deliveryLabel(delivery: string): string {
    if (delivery === 'replay_safe') return 'replay safe';
    if (delivery === 'provider_idempotent') return 'provider idempotent';
    if (delivery === 'at_least_once') return 'at least once';
    return delivery;
  }
  // A split node records which way it routed as { branch: "yes" | "no" }; surface
  // that as the decisive routing rather than leaving it buried in the raw output.
  function branchOf(output: unknown): string | null {
    if (output && typeof output === 'object' && 'branch' in output) {
      const b = (output as { branch?: unknown }).branch;
      return typeof b === 'string' ? b : null;
    }
    return null;
  }
  let resuming = $state(false);
  // Resume a decision paused at a durable human task: the reviewer's outcome is injected
  // and the flow runs on to completion (the same decision, not a new one).
  async function resume(outcome: string) {
    if (resuming) return;
    resuming = true;
    error = '';
    try {
      await resumeDecision(key, id, { decision: outcome });
      await load();
      toast.success(`Resumed — ${outcome}`);
    } catch (e) {
      toast.error(msg(e));
    } finally {
      resuming = false;
    }
  }
  async function load() {
    error = '';
    notFound = false;
    // Sibling navigation changes id mid-flight; drop a stale response so a slower
    // load for the previous decision can't clobber the one now shown.
    const reqId = id;
    try {
      const [got, facts] = await Promise.all([
        getDecision(key, id),
        listOutcomes(key, { decision_id: id })
      ]);
      if (id !== reqId) return;
      d = got;
      outcomes = facts;
      outcomeTime ||= localNow();
      if (d.disposition === 'decline') {
        await loadRegulatory(reqId);
      }
    } catch (e) {
      if (id !== reqId) return;
      if (e instanceof ApiError && e.status === 404) notFound = true;
      else error = msg(e);
    }
  }
  const RUN_EXPORTS: { format: RunExportFormat; label: string; ext: string; mime: string }[] = [
    { format: 'mermaid', label: 'Sequence', ext: 'mmd', mime: 'text/plain' },
    { format: 'dot', label: 'DOT', ext: 'dot', mime: 'text/vnd.graphviz' },
    { format: 'json', label: 'JSON', ext: 'json', mime: 'application/json' }
  ];
  async function downloadTrace(e: (typeof RUN_EXPORTS)[number]) {
    try {
      const text = await exportDecision(key, id, e.format);
      const url = URL.createObjectURL(new Blob([text], { type: e.mime }));
      const a = document.createElement('a');
      a.href = url;
      a.download = e.format === 'json' ? `${id}.json` : `${id}-trace.${e.ext}`;
      a.click();
      // Revoke on a later tick: revoking synchronously after click() can race the
      // browser's blob fetch and abort the download (notably for larger traces).
      setTimeout(() => URL.revokeObjectURL(url), 0);
      toast.success(`Downloaded ${e.label}`);
    } catch (err) {
      toast.error(msg(err));
    }
  }
  async function copyTrace(format: RunExportFormat) {
    try {
      await navigator.clipboard.writeText(await exportDecision(key, id, format));
      toast.success('Copied to clipboard');
    } catch (e) {
      toast.error(msg(e));
    }
  }
  // Counterfactual: the smallest single-field input change that flips a non-favorable
  // decision — searched on demand (it re-runs the flow many times).
  let cf = $state<Counterfactual | null>(null);
  let cfBusy = $state(false);
  async function loadCf() {
    if (cfBusy) return;
    cfBusy = true;
    // The search re-runs the flow many times; drop a late result (or error) if
    // sibling navigation swapped the decision mid-flight.
    const reqId = id;
    try {
      const got = await decisionCounterfactual(key, reqId);
      if (id === reqId) cf = got;
    } catch (e) {
      if (id === reqId) toast.error(msg(e));
    } finally {
      cfBusy = false;
    }
  }
  function fmtNum(n: number): string {
    return n.toLocaleString(undefined, { maximumFractionDigits: 2 });
  }
  $effect(() => {
    void id; // reload on initial mount and sibling navigation
    cf = null;
    issuance = null;
    noticeDeliveries = [];
    review = null;
    contest = null;
    regulatoryError = '';
    regulatoryLoading = false;
    // Reset the rendered decision too — otherwise a failed sibling load keeps
    // showing the previous decision (including its Resume panel) under the new id.
    d = null;
    void load();
  });
</script>

<main>
  <Breadcrumb sectionHref="/decisions" sectionLabel="Decisions" current={id} />
  {#if notFound}
    <p class="err">This decision couldn't be loaded — it may not exist or the link is stale.</p>
  {:else if error}
    <p class="err">{error} <button class="link" onclick={() => load()}>Retry</button></p>
  {/if}
  {#if d}
    <div class="head">
      <h1>{d.slug} <Badge tone={statusTone(d.status)}>{d.status}</Badge></h1>
    </div>

    {#if d.status === 'running' || d.status === 'retrying' || d.status === 'abandoned'}
      <div class="recovery-state {d.status}" data-testid="decision-recovery-state">
        <b>
          {d.status === 'running'
            ? 'Execution is in progress'
            : d.status === 'retrying'
              ? 'Recovery worker owns this execution'
              : 'Automatic recovery stopped'}
        </b>
        {#if d.status === 'running'}
          <p>
            The synchronous owner still holds its bounded lease{d.recovery_after
              ? ` until ${new Date(d.recovery_after).toLocaleString()}`
              : ''}. A worker will claim it only if that owner disappears.
          </p>
        {:else if d.status === 'retrying'}
          <p>
            Attempt {d.recovery_attempt ?? '—'} · worker {d.recovery_owner ??
              '—'}{d.recovery_lease_until
              ? ` · lease until ${new Date(d.recovery_lease_until).toLocaleString()}`
              : ''}.
          </p>
        {:else}
          <p>
            An effect had an indeterminate at-least-once outcome, or recovery exhausted its bounded
            attempts. The platform refused to duplicate the provider call; inspect the effect
            evidence before resolving this business operation manually.
          </p>
        {/if}
        {#if d.last_recovery_error}<code>{d.last_recovery_error}</code>{/if}
      </div>
    {/if}

    {#if d.status === 'suspended'}
      {const cannotResume = $derived(resuming || !roleAtLeast($user?.role, 'operator'))}
      <div class="resume" data-testid="resume-panel">
        <div class="resume-body">
          <b><Icon name="manual_review" size={16} /> Paused for human review</b>
          <p>
            This decision is suspended at a human task — it is durable (recorded in the event log,
            holding no running process) and resumes when you record an outcome.
          </p>
        </div>
        <div
          class="resume-actions"
          title={!roleAtLeast($user?.role, 'operator')
            ? 'Recording a review outcome requires the operator role'
            : undefined}
        >
          <button disabled={cannotResume} onclick={() => resume('approve')}>Approve</button>
          <button disabled={cannotResume} onclick={() => resume('decline')}>Decline</button>
          <button class="ghost" disabled={cannotResume} onclick={() => resume('refer')}>
            Refer
          </button>
        </div>
      </div>
    {/if}

    {#if d.disposition}
      <div class="verdict {dispositionTone(d.disposition)}" data-testid="verdict">
        <span class="verdict-mark" aria-hidden="true">
          <Icon
            name={d.disposition === 'refer'
              ? 'manual_review'
              : d.disposition === 'decline'
                ? 'alert'
                : 'check'}
            size={22}
          />
        </span>
        <div class="verdict-body">
          <span class="verdict-disp">
            {d.disposition}
            {#if d.preapproval_id}<span class="pa-tag">pre-approval</span>{/if}
          </span>
          {#if d.disposition_reason}<span class="verdict-reason">{d.disposition_reason}</span>{/if}
        </div>
      </div>
    {/if}

    <dl class="fields">
      <dt>flow</dt>
      <dd><a href={appHref(`/engine/${d.flow_id}`)}>{d.slug}</a></dd>
      <dt>version</dt>
      <dd>v{d.version}</dd>
      <dt>environment</dt>
      <dd>{d.environment}</dd>
      <dt>variant</dt>
      <dd>{d.variant ?? '—'}</dd>
      {#if d.experiment_id}
        <dt>experiment</dt>
        <dd>
          <a href={appHref(`/experiments/${d.experiment_id}`)}>
            {d.experiment_arm_name ?? d.experiment_arm} · cohort #{d.experiment_cohort} →
          </a>
        </dd>
      {/if}
      <dt>generation</dt>
      <dd>{d.generation ?? 1}</dd>
      <dt>duration</dt>
      <dd>{d.duration_ms != null ? `${d.duration_ms} ms` : '—'}</dd>
      {#if d.business_reference}
        <dt>business reference</dt>
        <dd><Copyable value={d.business_reference} label="business reference" /></dd>
      {/if}
      {#if d.correlation_id}
        <dt>correlation id</dt>
        <dd><Copyable value={d.correlation_id} label="correlation id" /></dd>
      {/if}
      {#if d.entity_id}
        <dt>entity</dt>
        <dd>{d.entity_type ?? 'entity'} · <Copyable value={d.entity_id} label="entity id" /></dd>
      {/if}
      {#if d.control?.timeout_ms}
        <dt>execution timeout</dt>
        <dd>{d.control.timeout_ms} ms</dd>
      {/if}
      {#if d.policy_id}
        <dt>policy</dt>
        <dd>
          <a href={appHref('/policies')}>
            {d.policy_id}{d.policy_version ? ` v${d.policy_version}` : ''} →
          </a>
        </dd>
      {/if}
      {#if d.case_id}
        <dt>opened case</dt>
        <dd><a href={appHref(`/cases/${d.case_id}`)}>{d.case_id} →</a></dd>
      {/if}
      <dt>decision id</dt>
      <dd><Copyable value={d.decision_id} label="decision id" /></dd>
    </dl>

    <section class="business-outcomes">
      <div class="outcome-head">
        <div>
          <h2>Business outcomes</h2>
          <p>
            Observed facts linked to this exact decision. Treatment and model lineage are derived
            from the trace and cannot be supplied by the caller.
          </p>
        </div>
        <Badge tone="neutral">{outcomes.length}</Badge>
      </div>
      {#if outcomes.length}
        <table class="outcome-table">
          <thead>
            <tr>
              <th>Metric</th><th>Current</th><th>Source</th><th>Label</th><th>Revision</th><th></th>
            </tr>
          </thead>
          <tbody>
            {#each outcomes as outcome (outcome.outcome_id)}
              <tr>
                <td>{outcome.key}<small>{outcome.kind}</small></td>
                <td>{outcome.current.value}</td>
                <td>
                  {outcome.current.source.system}<small>{outcome.current.source.record_id}</small>
                </td>
                <td>{outcome.current.label_version}</td>
                <td>{outcome.current.revision} / {outcome.history.length}</td>
                <td>
                  {#if roleAtLeast($user?.role, 'operator')}<button
                      onclick={() => editOutcome(outcome)}
                    >
                      Correct
                    </button>{/if}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      {/if}
      {#if roleAtLeast($user?.role, 'operator') && d.status === 'completed'}
        <form
          class="outcome-form"
          onsubmit={(event) => {
            event.preventDefault();
            void submitOutcome();
          }}
        >
          <strong>
            {outcomeEditing ? `Append correction to ${outcomeEditing.key}` : 'Record observed fact'}
          </strong>
          {#if !outcomeEditing}
            <label>
              <span>Metric key</span><input
                bind:value={outcomeKey}
                required
                placeholder="converted"
              />
            </label>
            <label>
              <span>Kind</span><select bind:value={outcomeKind}>
                <option value="binary">binary</option><option value="continuous">continuous</option>
              </select>
            </label>
          {/if}
          <label>
            <span>Value</span><input type="number" step="any" bind:value={outcomeValue} />
          </label>
          <label>
            <span>Event time</span><input type="datetime-local" bind:value={outcomeTime} required />
          </label>
          <label>
            <span>Observation window days</span><input
              type="number"
              min="0"
              max="3650"
              bind:value={outcomeWindow}
            />
          </label>
          <label>
            <span>Source system</span><input
              bind:value={outcomeSystem}
              required
              placeholder="loan-core"
            />
          </label>
          <label><span>Source record ID</span><input bind:value={outcomeRecord} required /></label>
          <label><span>Source lineage</span><input bind:value={outcomeLineage} /></label>
          <label>
            <span>Label version</span><input bind:value={outcomeLabelVersion} required />
          </label>
          {#if outcomeEditing}<label>
              <span>Correction reason</span><input bind:value={outcomeReason} required />
            </label>{/if}
          <div class="outcome-actions">
            <button class="primary" disabled={outcomeBusy}>
              {outcomeBusy ? 'Saving…' : outcomeEditing ? 'Append correction' : 'Record outcome'}
            </button>
            {#if outcomeEditing}<button type="button" onclick={resetOutcomeForm}>
                Cancel
              </button>{/if}
          </div>
        </form>
      {/if}
    </section>

    {#if d.error}<p class="err">Error: {d.error}</p>{/if}
    {#if d.metadata && Object.keys(d.metadata).length > 0}
      <details class="caller-metadata">
        <summary>Caller metadata</summary>
        <pre>{pretty(d.metadata)}</pre>
      </details>
    {/if}

    <h2>
      Reason codes
      <Hint label="Reason codes">
        The machine-readable reasons behind this outcome — emitted by reason nodes, a manual-review
        step, or the policy. They make a decision explainable and auditable after the fact.
      </Hint>
    </h2>
    {#if d.reason_codes && d.reason_codes.length}
      <ul class="reasons" data-testid="reason-codes">
        {#each d.reason_codes as rc (rc.code)}
          <li><span class="rcode">{rc.code}</span> {rc.description}</li>
        {/each}
      </ul>
    {:else}
      <p class="muted">No reason codes were emitted for this decision.</p>
    {/if}
    {#if d.disposition}
      <div class="aa-row">
        <button class="notice-btn" onclick={downloadExplanation} disabled={explaining}>
          <Icon name="shield" />
          {explaining ? 'Generating…' : 'Decision explanation'}
        </button>
        <span class="muted small">
          How this decision was made and the data subject's rights — to obtain human intervention,
          to contest the outcome, and to an explanation — as required by Article 22 of the European
          Union's General Data Protection Regulation (and Articles 22A to 22D of the UK Data (Use
          and Access) Act 2025).
        </span>
      </div>
    {/if}
    {#if d.disposition === 'decline'}
      <h2>
        Adverse-action notice
        <Hint label="Adverse action">
          A declined applicant must be served a notice under the US Equal Credit Opportunity Act
          (Regulation B) stating the specific principal reasons — and, if a consumer report was
          used, the Section 615 disclosures of the US Fair Credit Reporting Act. Recording the
          issuance is the durable proof — who served it, when, how, and the exact immutable document
          with its integrity hash.
        </Hint>
      </h2>
      <div class="aa-row">
        <button
          class="notice-btn"
          onclick={() => downloadNotice(!!issuance?.content_type)}
          disabled={notifying || regulatoryLoading}
        >
          <Icon name="shield" />
          {notifying
            ? 'Downloading…'
            : issuance?.content_type
              ? 'Download issued artifact'
              : 'Download current preview'}
        </button>
        {#if issuance?.content_type}
          <button class="notice-btn" onclick={() => downloadNotice(false)} disabled={notifying}>
            Download current preview
          </button>
        {/if}
        {#if regulatoryLoading}
          <span class="badge">checking issuance…</span>
        {:else if regulatoryError}
          <span class="badge danger">issuance status unavailable</span>
        {:else if issuance}
          <span class="badge ok">issued</span>
        {:else}
          <span class="badge">not yet issued</span>
        {/if}
      </div>
      {#if regulatoryError}
        <p class="err regulatory-error">
          Regulatory records could not be loaded: {regulatoryError}
          <button class="link" onclick={() => loadRegulatory()}>Retry</button>
        </p>
      {/if}
      {#if issuance}
        <dl class="issuance">
          {#if issuance.method === 'channel'}
            <dt>Issued</dt>
            <dd>
              sent through channel <strong>{issuance.channel}</strong> · {issuance.issued_at?.slice(
                0,
                10
              )} · by {issuance.issued_by}
            </dd>
            <dt>Delivery</dt>
            <dd data-testid="notice-delivery">
              {#each noticeDeliveries as nd (nd.delivery_id)}
                <div>
                  <Badge tone={deliveryTone(nd.status)}>{nd.status.replace('_', '-')}</Badge>
                  {#if nd.status === 'accepted'}
                    the endpoint accepted it; no signed receipt yet
                  {:else if nd.status === 'delivered'}
                    receipt {nd.receipts?.[0]?.provider_reference}
                  {:else if nd.status === 'dead_lettered'}
                    {nd.dead_letter_reason}
                  {:else if nd.status === 'failed'}
                    the provider reported it failed
                  {:else}
                    {nd.attempts.length} of {nd.max_attempts} attempts made
                  {/if}
                  {#if canIssue && !nd.redriven_by && (nd.status === 'dead_lettered' || nd.status === 'failed')}
                    <button
                      class="link"
                      disabled={redriving}
                      onclick={() => redriveNotice(nd.delivery_id)}
                    >
                      Redrive
                    </button>
                  {/if}
                </div>
              {:else}
                <span class="muted">no delivery recorded</span>
              {/each}
              <a href={appHref('/deliveries')}>All deliveries</a>
            </dd>
          {:else}
            <dt>Served</dt>
            <dd>
              {issuance.method.replace('_', ' ')} · {issuance.issued_at?.slice(0, 10)} · by {issuance.issued_by}
              <span class="muted">(the issuer's statement; the platform did not send it)</span>
            </dd>
          {/if}
          <dt>Consumer report</dt>
          <dd>{issuance.based_on_consumer_report ? 'yes (FCRA disclosures included)' : 'no'}</dd>
          <dt>Reasons cited</dt>
          <dd>{issuance.principal_reasons.join('; ')}</dd>
          <dt>Document hash</dt>
          <dd class="mono" title={`${issuance.hash_algo}: ${issuance.content_hash}`}>
            ⛓ {issuance.content_hash.slice(0, 16)}…
          </dd>
          {#if !issuance.content_type}
            <dt>Artifact</dt>
            <dd class="muted">
              Exact bytes are unavailable for this legacy issuance; the current preview is not the
              historical document.
            </dd>
          {/if}
        </dl>
      {:else if canIssue && !regulatoryError && !regulatoryLoading}
        <div class="aa-issue">
          <label class="aa-check">
            <input
              type="checkbox"
              bind:checked={issueConsumerReport}
              onchange={() => loadRegulatory()}
            />
            Decision used a consumer / credit report (adds the US Fair Credit Reporting Act, Section 615
            disclosures)
          </label>
          <div class="aa-controls">
            <select bind:value={issueMethod} aria-label="delivery method">
              <option value="channel">send through a channel</option>
              <option value="mail">served by mail</option>
              <option value="email">served by email</option>
              <option value="in_app">served in app</option>
              <option value="hand_delivered">hand delivered</option>
            </select>
            {#if issueMethod === 'channel'}
              <select bind:value={issueChannel} aria-label="delivery channel">
                {#each channels as c (c.webhook_id)}
                  <option value={c.name}>{c.name}{c.stage === 'paused' ? ' (paused)' : ''}</option>
                {/each}
              </select>
            {/if}
            <button
              class="notice-btn"
              onclick={submitIssue}
              disabled={issuing || (issueMethod === 'channel' && !issueChannel)}
            >
              {#if issuing}
                Recording…
              {:else if issueMethod === 'channel'}
                Issue and send
              {:else}
                Record as issued
              {/if}
            </button>
          </div>
          {#if issueMethod === 'channel'}
            <p class="muted small">
              {#if channels.length === 0}
                No named channel exists. Add one on the
                <a href={appHref('/deliveries')}>Deliveries</a> page.
              {:else}
                The platform sends the issued bytes to the channel, retries an endpoint that is
                down, and marks the notice delivered only on the provider's signed receipt.
              {/if}
            </p>
          {:else}
            <p class="muted small">
              This records your statement that the notice was served outside the platform. The
              platform sends nothing.
            </p>
          {/if}
        </div>
      {/if}
      <p class="muted small">
        The current preview renders from these reason codes and the workspace creditor settings (set
        on the Fair lending page). Once recorded, the issued artifact remains byte-for-byte
        reproducible even if those settings change. Recording an issuance requires the operator
        role.
      </p>

      <h2>
        Human review
        <Hint label="Human review">
          A decline reached with no person in the loop can be contested: a human reviewer upholds or
          overturns it, with a stated rationale. This is the right to human intervention under
          Article 22 of the EU General Data Protection Regulation, and the reconsideration record
          under the US Equal Credit Opportunity Act — the original decision stays immutable.
        </Hint>
      </h2>
      {#if regulatoryLoading}
        <p class="muted small">Checking contest and human-review records…</p>
      {:else if regulatoryError}
        <p class="muted small">
          Contest and review status are unavailable until the regulatory records load succeeds.
        </p>
      {:else if contest}
        <p class="muted small">
          <span class="badge {contest.resolved ? 'ok' : ''}">
            {contest.resolved ? 'contest resolved' : 'contest — awaiting review'}
          </span>
          Lodged via {contest.channel.replace('_', ' ')} on {contest.received_at?.slice(
            0,
            10
          )}{contest.note ? ` — ${contest.note}` : ''}.
        </p>
      {:else if solelyAutomated && !review && canIssue}
        <div class="aa-issue">
          <span class="muted small">
            Log a contest the subject lodged (a later review resolves it):
          </span>
          <div class="aa-controls">
            <select bind:value={contestChannel} aria-label="contest channel">
              <option value="phone">phone</option>
              <option value="letter">letter</option>
              <option value="email">email</option>
              <option value="online_portal">online portal</option>
              <option value="in_person">in person</option>
            </select>
            <input bind:value={contestNote} placeholder="note (optional)" />
            <button class="notice-btn" onclick={submitContest} disabled={contesting}>
              {contesting ? 'Logging…' : 'Log contest'}
            </button>
          </div>
        </div>
      {/if}
      {#if !regulatoryLoading && !regulatoryError}
        {#if review}
          <dl class="issuance">
            <dt>Outcome</dt>
            <dd>
              {#if review.outcome === 'overturned'}
                <span class="badge overturned">overturned</span>
              {:else}
                <span class="badge">upheld</span>
              {/if}
            </dd>
            <dt>Basis</dt>
            <dd>{review.basis.replace('_', ' ')}</dd>
            <dt>Reviewer</dt>
            <dd>{review.reviewed_by} · {review.reviewed_at?.slice(0, 10)}</dd>
            <dt>Rationale</dt>
            <dd>{review.rationale}</dd>
          </dl>
        {:else if !solelyAutomated}
          <p class="muted small">
            This decision already had a person in the loop{d.case_id
              ? ' (routed to a review case)'
              : ''}
            — the human-intervention record (Article 22 of the EU General Data Protection Regulation)
            is for a solely-automated decline.
          </p>
        {:else if canIssue}
          <div class="aa-issue">
            <div class="aa-controls">
              <select bind:value={reviewBasis} aria-label="review basis">
                <option value="applicant_contest">applicant contest</option>
                <option value="proactive">proactive</option>
                <option value="regulator_inquiry">regulator inquiry</option>
              </select>
              <select bind:value={reviewOutcome} aria-label="review outcome">
                <option value="upheld">upheld</option>
                <option value="overturned">overturned</option>
              </select>
            </div>
            <textarea
              bind:value={reviewRationale}
              rows="2"
              placeholder="Rationale — what the human reviewer weighed (required)"></textarea>
            <button class="notice-btn" onclick={submitReview} disabled={reviewing}>
              {reviewing ? 'Recording…' : 'Record human review'}
            </button>
          </div>
        {:else}
          <p class="muted small">Recording a human review requires the operator role.</p>
        {/if}
      {/if}
    {/if}

    {#if d.disposition === 'decline' || d.disposition === 'refer'}
      <h2>
        What would change this?
        <Hint label="Counterfactual">
          The smallest single-field change to the input that would flip this decision to a more
          favorable outcome — a counterfactual that complements the adverse-action reason codes
          ("you'd be approved if…").
        </Hint>
      </h2>
      {#if !cf}
        <button
          onclick={loadCf}
          disabled={cfBusy || !roleAtLeast($user?.role, 'operator')}
          title={!roleAtLeast($user?.role, 'operator')
            ? 'Searching counterfactuals re-runs the flow (a recorded operation) — requires the operator role'
            : undefined}
          data-testid="cf-run"
        >
          {cfBusy ? 'Searching…' : 'Find what would flip it'}
        </button>
      {:else if cf.flips.length}
        <ul class="flips" data-testid="cf-flips">
          {#each cf.flips as f (f.field)}
            <li>
              <span class="flip-field">{f.field}</span>
              <span class="flip-change">
                {fmtNum(f.from)}
                <span class="arrow" aria-hidden="true">
                  {f.direction === 'increase' ? '↑' : '↓'}
                </span>
                <b>{fmtNum(f.to)}</b>
              </span>
              <Badge tone={dispositionTone(f.disposition)}>{f.disposition}</Badge>
            </li>
          {/each}
        </ul>
        <p class="muted">
          Each row is the smallest change to one input that flips the outcome, all else held equal ({cf.searched}
          re-runs).
        </p>
      {:else}
        <p class="muted">
          No single-field change flips this decision — the outcome held across {cf.searched} probes.
        </p>
      {/if}
    {/if}

    <h2>
      Effect evidence
      <Hint label="Effect evidence">
        Every reached connector, agent, or model call records its stable logical identity, delivery
        guarantee, attempt, and outcome. “At least once” calls are never replayed after an
        indeterminate crash; provider-idempotent calls reuse the same key.
      </Hint>
    </h2>
    {#if d.effects && d.effects.length}
      <ol class="effects" data-testid="effect-evidence">
        {#each d.effects as effect (`${effect.effect_id}:${effect.attempt}`)}
          <li>
            <div class="effect-head">
              <Badge tone={statusTone(effect.status)}>{effect.status}</Badge>
              <b>{effect.node_id}</b>
              <span>{effectReference(effect)}</span>
              <span class="muted">{effect.scope} · attempt {effect.attempt}</span>
            </div>
            <div class="effect-meta">
              <code>{deliveryLabel(effect.delivery)}</code>
              <span class={{ danger: effect.delivery === 'at_least_once' }}>
                {effect.delivery === 'at_least_once'
                  ? 'manual reconciliation if outcome is indeterminate'
                  : 'automatic recovery supported'}
              </span>
              {#if effect.duration_ms != null}<span>{effect.duration_ms} ms</span>{/if}
            </div>
            {#if effect.error}<pre class="err">{effect.error}</pre>{/if}
          </li>
        {/each}
      </ol>
    {:else}
      <p class="muted">This path reached no external connector, agent, or model effect.</p>
    {/if}

    <h2>
      Node trace
      <Hint label="Node trace">
        The node-by-node path the engine walked for this decision: each step is a node, its output,
        and (at a split) the branch taken. This is the recorded execution — replayed, not re-run.
      </Hint>
    </h2>
    {#if d.nodes && d.nodes.length}
      <ol class="trace">
        {#each d.nodes as n, i (i)}
          <li style="--accent: {nodeAccent(n.type)}">
            <span class="dot"><Icon name={n.type} size={14} /></span>
            <div class="step">
              <div class="step-head">
                <span class="nid">{n.node_id}</span>
                <span class="ntype">{n.type}</span>
                {#if branchOf(n.output)}<span class="branch" data-testid="trace-branch">
                    → {branchOf(n.output)}
                  </span>{/if}
              </div>
              {#if n.output !== undefined}<code class="nout">{pretty(n.output)}</code>{/if}
              {#if n.type === 'predict'}<PredictionExplanation output={n.output} />{/if}
            </div>
          </li>
        {/each}
      </ol>
    {:else}
      <p class="muted">No node trace recorded.</p>
    {/if}

    <div class="cols">
      <div>
        <h2>Input</h2>
        <pre>{pretty(d.data)}</pre>
      </div>
      <div>
        <h2>Output</h2>
        <pre>{pretty(d.output)}</pre>
      </div>
    </div>

    <div class="row">
      <span class="exportlabel"><Icon name="diagram" size={15} /> Export trace</span>
      {#each RUN_EXPORTS as e (e.format)}
        <span class="grp">
          <button onclick={() => downloadTrace(e)} title={`Download ${e.label}`}>
            <Icon name="download" size={14} />
            {e.label}
          </button>
          <button
            class="icon"
            aria-label={`Copy ${e.label}`}
            title={`Copy ${e.label}`}
            onclick={() => copyTrace(e.format)}
          >
            <Icon name="copy" size={14} />
          </button>
        </span>
      {/each}
    </div>

    <CommentThread subjectType="decision" subjectId={d.decision_id} title="Discussion" />
  {:else if !error && !notFound}
    <Skeleton rows={6} />
  {/if}
</main>

<style>
  main {
    max-width: 60rem;
    margin: 2rem auto;
    padding: 0 1.25rem;
  }
  .resume {
    display: flex;
    flex-wrap: wrap;
    gap: 1rem;
    align-items: center;
    justify-content: space-between;
    margin: 0.5rem 0 1rem;
    padding: 0.8rem 1rem;
    border: 1px solid color-mix(in srgb, var(--warn) 40%, var(--border));
    border-radius: 0.6rem;
    background: color-mix(in srgb, var(--warn) 10%, var(--surface));
  }
  .recovery-state {
    margin: 0.5rem 0 1rem;
    padding: 0.8rem 1rem;
    border: 1px solid color-mix(in srgb, var(--info, #4f7cff) 42%, var(--border));
    border-radius: 0.6rem;
    background: color-mix(in srgb, var(--info, #4f7cff) 9%, var(--surface));
  }
  .recovery-state.retrying {
    border-color: color-mix(in srgb, var(--warn) 45%, var(--border));
    background: color-mix(in srgb, var(--warn) 9%, var(--surface));
  }
  .recovery-state.abandoned {
    border-color: color-mix(in srgb, var(--danger) 45%, var(--border));
    background: color-mix(in srgb, var(--danger) 9%, var(--surface));
  }
  .recovery-state p {
    margin: 0.35rem 0;
  }
  .effects {
    display: grid;
    gap: 0.55rem;
    padding: 0;
    list-style: none;
  }
  .effects li {
    padding: 0.65rem 0.75rem;
    border: 1px solid var(--border);
    border-radius: 0.55rem;
    background: var(--surface);
  }
  .effect-head,
  .effect-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem 0.7rem;
  }
  .effect-meta {
    margin-top: 0.45rem;
    font-size: 0.82rem;
    color: var(--fg-muted);
  }
  .effect-meta .danger {
    color: var(--danger);
  }
  .resume-body p {
    margin: 0.3rem 0 0;
    color: var(--fg-muted);
    font-size: 0.9rem;
    max-width: 48ch;
  }
  .resume-actions {
    display: flex;
    gap: 0.5rem;
  }
  .resume-actions button {
    font: inherit;
    padding: 0.4rem 0.9rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    cursor: pointer;
  }
  .resume-actions button.ghost {
    background: transparent;
  }
  .head h1 {
    display: inline-flex;
    align-items: center;
    gap: 0.6rem;
  }
  .verdict {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    margin: 0.75rem 0 0.4rem;
    padding: 0.75rem 1rem;
    border-radius: 12px;
    border: 1px solid var(--tone, var(--border));
    background: color-mix(in srgb, var(--tone, var(--fg-muted)) 10%, var(--surface));
  }
  .verdict.ok {
    --tone: var(--ok);
  }
  .verdict.danger {
    --tone: var(--danger);
  }
  .verdict.warn {
    --tone: var(--warn);
  }
  .verdict.neutral {
    --tone: var(--fg-muted);
  }
  .verdict-mark {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 2.4rem;
    height: 2.4rem;
    border-radius: 999px;
    background: color-mix(in srgb, var(--tone) 20%, transparent);
    color: var(--tone);
    flex: none;
  }
  .verdict-body {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    min-width: 0;
  }
  .verdict-disp {
    font-size: 1.35rem;
    font-weight: 700;
    text-transform: capitalize;
    color: var(--tone);
    line-height: 1.1;
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
  }
  .verdict-reason {
    font-size: 0.9rem;
    color: var(--fg-muted);
  }
  dl.fields {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.3rem 1rem;
    margin: 0.8rem 0;
  }
  dl.fields dt {
    color: var(--fg-subtle);
    font-size: 0.9rem;
  }
  ul.reasons {
    list-style: none;
    padding: 0;
    margin: 0.4rem 0 0.8rem;
  }
  ul.flips {
    list-style: none;
    padding: 0;
    margin: 0.4rem 0 0.5rem;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  ul.flips li {
    display: flex;
    align-items: center;
    gap: 0.7rem;
    padding: 0.35rem 0.6rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: var(--surface-2);
  }
  .flip-field {
    font-family: var(--font-mono);
    font-weight: 600;
    min-width: 8rem;
  }
  .flip-change {
    font-variant-numeric: tabular-nums;
    flex: 1;
  }
  .flip-change .arrow {
    color: var(--accent-ink);
    font-weight: 700;
    margin: 0 0.15rem;
  }
  ul.reasons li {
    padding: 0.3rem 0;
    display: flex;
    align-items: baseline;
    gap: 0.6rem;
  }
  .pa-tag {
    padding: 0.05rem 0.45rem;
    border-radius: 999px;
    font-size: 0.7rem;
    font-weight: 600;
    text-transform: none;
    letter-spacing: 0.02em;
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    color: var(--accent-ink);
  }
  .rcode {
    font-family: var(--font-mono);
    font-weight: 600;
    color: var(--accent-ink);
    background: var(--surface-2);
    padding: 0.05rem 0.4rem;
    border-radius: 0.3rem;
  }
  ol.trace {
    list-style: none;
    padding: 0;
    margin: 0.4rem 0 1rem;
  }
  /* A vertical rail connects the steps; each step's dot/rail picks up the node
     type's accent (--accent is set inline from nodeAccent()). */
  ol.trace li {
    --accent: var(--fg-subtle);
    position: relative;
    display: flex;
    align-items: flex-start;
    gap: 0.7rem;
    padding: 0 0 0.9rem 0;
  }
  ol.trace li::before {
    content: '';
    position: absolute;
    left: 0.7rem;
    top: 1.5rem;
    bottom: -0.05rem;
    width: 2px;
    background: var(--border);
  }
  ol.trace li:last-child::before {
    display: none;
  }
  .dot {
    position: relative;
    z-index: 1;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 1.5rem;
    height: 1.5rem;
    border-radius: 999px;
    flex: none;
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 16%, var(--surface));
    border: 1px solid color-mix(in srgb, var(--accent) 45%, transparent);
  }
  .step {
    flex: 1;
    min-width: 0;
    padding-top: 0.1rem;
  }
  .step-head {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0.5rem;
  }
  .nid {
    font-weight: 600;
  }
  .ntype {
    font-size: 0.74rem;
    color: var(--fg-subtle);
    font-family: var(--font-mono);
  }
  .branch {
    font-size: 0.74rem;
    font-weight: 600;
    color: var(--accent-ink);
    background: color-mix(in srgb, var(--accent) 16%, transparent);
    padding: 0.05rem 0.4rem;
    border-radius: 999px;
  }
  .nout {
    display: block;
    margin-top: 0.3rem;
    background: var(--surface-2);
    padding: 0.2rem 0.5rem;
    border-radius: 6px;
    font-size: 0.82rem;
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: pre;
    overflow-x: auto;
  }
  .cols {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 1rem;
  }
  /* min-width: 0 lets each panel's <pre> scroll within its box (the global
     pre { overflow: auto }) instead of an unbroken JSON string widening the
     grid column — and the whole page — past the viewport. */
  .cols > div {
    min-width: 0;
  }
  @media (max-width: 640px) {
    .cols {
      grid-template-columns: 1fr;
    }
  }
  pre {
    min-height: 2rem;
    max-height: 18rem;
  }
  .row {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    margin-top: 1rem;
    flex-wrap: wrap;
  }
  .grp {
    display: inline-flex;
  }
  .grp button:first-child {
    border-top-right-radius: 0;
    border-bottom-right-radius: 0;
  }
  .grp button.icon {
    border-top-left-radius: 0;
    border-bottom-left-radius: 0;
    border-left: none;
  }
  .exportlabel {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 0.8rem;
    color: var(--fg-muted);
    font-weight: 550;
  }
  button.icon {
    padding: 0.4rem 0.5rem;
  }
  .muted {
    color: var(--fg-subtle);
  }
  .muted.small {
    font-size: 0.82rem;
    margin-top: 0.3rem;
  }
  .notice-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    margin-top: 0.6rem;
    padding: 0.4rem 0.75rem;
    font: inherit;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--surface);
    color: var(--fg);
    cursor: pointer;
  }
  .notice-btn:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .aa-row {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .badge {
    display: inline-block;
    padding: 0.05rem 0.5rem;
    border-radius: 999px;
    font-size: 0.78rem;
    background: var(--surface-2);
    color: var(--fg-muted);
  }
  .badge.ok {
    background: var(--ok-bg, #dcfce7);
    color: var(--ok, #166534);
  }
  .badge.overturned {
    background: var(--warn-bg, #fef3c7);
    color: var(--warn, #92400e);
  }
  .aa-issue textarea {
    font: inherit;
    padding: 0.4rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--surface);
    color: var(--fg);
    resize: vertical;
  }
  .issuance {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.25rem 1rem;
    margin: 0.6rem 0 0;
    font-size: 0.9rem;
  }
  .issuance dt {
    color: var(--fg-subtle);
  }
  .issuance dd {
    margin: 0;
  }
  .mono {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.82rem;
  }
  .aa-issue {
    margin-top: 0.6rem;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .aa-check {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.85rem;
    color: var(--fg-muted);
  }
  .aa-controls {
    display: flex;
    gap: 0.5rem;
    align-items: center;
  }
  .aa-controls select,
  .aa-controls input {
    font: inherit;
    padding: 0.35rem 0.5rem;
    border: 1px solid var(--border);
    border-radius: 6px;
    background: var(--surface);
    color: var(--fg);
  }
  .business-outcomes {
    margin: 1.25rem 0;
    padding: 1rem;
    border: 1px solid var(--border);
    border-radius: 0.7rem;
    background: var(--surface);
  }
  .outcome-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 1rem;
  }
  .outcome-head h2,
  .outcome-head p {
    margin-top: 0;
  }
  .outcome-head p,
  .outcome-table small,
  .outcome-form label span {
    color: var(--fg-muted);
  }
  .outcome-table {
    width: 100%;
    border-collapse: collapse;
  }
  .outcome-table th,
  .outcome-table td {
    padding: 0.55rem;
    text-align: left;
    border-bottom: 1px solid var(--border);
  }
  .outcome-table small {
    display: block;
  }
  .outcome-form {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.75rem;
    margin-top: 1rem;
    padding: 0.8rem;
    background: var(--surface-2);
    border-radius: 0.55rem;
  }
  .outcome-form > strong,
  .outcome-actions {
    grid-column: 1 / -1;
  }
  .outcome-form label {
    display: grid;
    gap: 0.25rem;
  }
  .outcome-form input,
  .outcome-form select {
    width: 100%;
    box-sizing: border-box;
  }
  .outcome-actions {
    display: flex;
    gap: 0.5rem;
  }
  @media (max-width: 720px) {
    .outcome-form {
      grid-template-columns: 1fr;
    }
    .business-outcomes {
      overflow-x: auto;
    }
  }
  .err {
    color: var(--danger);
  }
  button.link {
    background: none;
    border: none;
    color: var(--accent);
    cursor: pointer;
    padding: 0.2rem;
    font: inherit;
  }
  .ok {
    color: var(--ok);
  }
</style>
