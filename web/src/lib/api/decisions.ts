// SPDX-License-Identifier: AGPL-3.0-or-later

// Decisions: running a flow, and reading what it recorded.

import type { Disposition, Environment, NodeType, RunStatus, Variant } from '../enums.generated';
import { authHeaders, errorOrStatus, jsonHeaders, recordingFetch } from './core';

// Composite / UI-only unions that build on the generated ones (not a 1:1 Go enum):
// A recorded decision is running while its synchronous owner holds the execution
// lease, retrying after recovery claims it, or abandoned when an indeterminate
// at-least-once effect makes automatic replay unsafe.
export type DecisionStatus = RunStatus | 'running' | 'retrying' | 'abandoned';

export type BatchStatus = RunStatus | 'rejected';

export interface DecideResult {
  decision_id: string;
  status: RunStatus;
  seq?: number; // absent for record-free Preview
  data?: Record<string, unknown>;
  disposition?: Disposition; // when a policy is bound
  disposition_reason?: string; // the matched band, or "pre-approval honored"
  preapproval_id?: string; // set when served instantly from a pre-approval (flow skipped)
  experiment_id?: string;
  experiment_cohort?: number;
  experiment_arm?: string;
  error?: string;
}

// exportDecision fetches a decision run rendered as a Mermaid sequence diagram.
// RunExportFormat is a decision-run export the UI offers.
export type RunExportFormat = 'mermaid' | 'dot' | 'json';

export async function exportDecision(
  key: string,
  decisionId: string,
  format: RunExportFormat = 'mermaid',
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/decisions/${decisionId}/export?format=${format}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, `export decision (${format}) failed`);
  }
  return res.text();
}

export interface NodeRecord {
  node_id: string;
  type: NodeType;
  output?: unknown;
}

export interface ReasonCode {
  code: string;
  description: string;
}

export interface DecisionEffect {
  effect_id: string;
  scope: 'live' | 'shadow';
  node_id: string;
  kind: 'connect' | 'ai' | 'predict';
  reference: string;
  // The pinned version of a registry agent, or the release of a governed agent
  // template that was deployed in the decision's environment when it was called.
  provider_version?: number;
  // Set for an AI call to a governed agent template: reference is the template.
  governed?: boolean;
  output_key: string;
  input_hash: string;
  attempt: number;
  delivery: 'replay_safe' | 'provider_idempotent' | 'at_least_once';
  status: 'requested' | 'succeeded' | 'failed';
  output?: unknown;
  error?: string;
  requested_at: string;
  ended_at?: string;
  duration_ms?: number;
}

export interface Decision {
  decision_id: string;
  flow_id: string;
  slug: string;
  version: number;
  environment: Environment;
  variant?: Variant;
  status: DecisionStatus;
  generation?: number;
  entity_type?: string;
  entity_id?: string;
  business_reference?: string;
  correlation_id?: string;
  metadata?: Record<string, unknown>;
  control?: { timeout_ms?: number };
  data?: unknown;
  output?: unknown;
  reason_codes?: ReasonCode[];
  disposition?: Disposition;
  disposition_reason?: string;
  policy_id?: string;
  policy_version?: number;
  preapproval_id?: string; // set when served instantly from a pre-approval
  experiment_id?: string;
  experiment_cohort?: number;
  experiment_arm?: string;
  experiment_arm_name?: string;
  experiment_subject_hash?: string;
  case_id?: string; // set when the decision routed to manual_review and opened a case
  human_reviewed?: boolean; // set when a suspended decision was resumed by a person
  error?: string;
  recovery_attempt?: number;
  recovery_owner?: string;
  recovery_lease_until?: string;
  recovery_after?: string;
  last_recovery_error?: string;
  nodes?: NodeRecord[];
  effects?: DecisionEffect[];
  started_at: string;
  ended_at?: string;
  duration_ms?: number;
}

export async function listDecisions(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Decision[]> {
  const res = await fetcher('/v1/decisions', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/decisions failed`);
  }
  return ((await res.json()) as { decisions: Decision[] }).decisions ?? [];
}

// DecisionFilter narrows the decisions list; empty fields are "any". A positive
// limit paginates (offset into the matched set); omit it for the full list.
export interface DecisionFilter {
  flow?: string;
  env?: Environment;
  status?: DecisionStatus;
  variant?: Variant;
  entity_type?: string;
  entity_id?: string;
  business_reference?: string;
  correlation_id?: string;
  metadata?: Record<string, string | number | boolean>;
  q?: string; // decision id/reference/correlation/entity search (substring)
  since?: string; // RFC3339
  until?: string; // RFC3339
  limit?: number;
  offset?: number;
}

export interface DecisionPage {
  decisions: Decision[];
  total: number;
  limit: number;
  offset: number;
}

export interface DecisionExecutionAttention {
  decision_id: string;
  slug: string;
  status: 'running' | 'retrying' | 'abandoned';
  recovery_attempt?: number;
  recovery_owner?: string;
  last_recovery_error?: string;
}

export interface DecisionExecutionSummary {
  total: number;
  running: number;
  retrying: number;
  suspended: number;
  completed: number;
  failed: number;
  abandoned: number;
  recovery_attempts: number;
  attention: DecisionExecutionAttention[];
}

export async function getDecisionExecutionSummary(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<DecisionExecutionSummary> {
  const res = await fetcher('/v1/decisions/summary', { headers: authHeaders(key) });
  if (!res.ok) return errorOrStatus(res, 'GET /v1/decisions/summary failed');
  return (await res.json()) as DecisionExecutionSummary;
}

// listDecisionsPage is the filtered/paginated decisions query backing the list UI.
export async function listDecisionsPage(
  key: string,
  filter: DecisionFilter = {},
  fetcher: typeof fetch = recordingFetch
): Promise<DecisionPage> {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(filter)) {
    if (k === 'metadata' && v && typeof v === 'object') {
      for (const [field, value] of Object.entries(v)) {
        qs.set(`metadata[${field}]`, String(value));
      }
    } else if (v !== undefined && v !== '' && v !== null) {
      qs.set(k, String(v));
    }
  }
  const url = `/v1/decisions${qs.toString() ? `?${qs}` : ''}`;
  const res = await fetcher(url, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/decisions failed`);
  }
  const d = (await res.json()) as Partial<DecisionPage>;
  return {
    decisions: d.decisions ?? [],
    total: d.total ?? d.decisions?.length ?? 0,
    limit: d.limit ?? 0,
    offset: d.offset ?? 0
  };
}

export async function getDecision(
  key: string,
  id: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Decision> {
  const res = await fetcher(`/v1/decisions/${id}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/decisions/${id} failed`);
  }
  return (await res.json()) as Decision;
}

// resumeDecision un-pauses a decision suspended at a durable human task, injecting the
// reviewer's outcome so the flow runs on to completion.
export async function resumeDecision(
  key: string,
  id: string,
  outcome: Record<string, unknown>,
  fetcher: typeof fetch = recordingFetch
): Promise<{ decision_id: string; status: RunStatus; disposition?: Disposition; seq: number }> {
  const res = await fetcher(`/v1/decisions/${id}/resume`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ outcome })
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/decisions/${id}/resume failed`);
  }
  return (await res.json()) as {
    decision_id: string;
    status: RunStatus;
    disposition?: Disposition;
    seq: number;
  };
}

// EntityRef optionally points a decision at a Context Layer entity so its
// features are folded into the input (referenced in expressions as features.*).
export interface EntityRef {
  type: string;
  id: string;
}

export interface DecisionInvocationOptions {
  idempotencyKey?: string;
  businessReference?: string;
  correlationId?: string;
  metadata?: Record<string, unknown>;
  control?: { timeout_ms?: number };
  // Preview-only authoritative values for reached dependency namespaces.
  mockData?: Record<string, unknown>;
}

export async function decide(
  key: string,
  slug: string,
  env: string,
  data: Record<string, unknown>,
  entity?: EntityRef,
  fetcher: typeof fetch = recordingFetch,
  // preview runs the flow WITHOUT recording a decision (no history/metrics/audit) —
  // used by the builder's test run. The result then carries no decision_id.
  preview = false,
  options: DecisionInvocationOptions = {}
): Promise<DecideResult> {
  const body: Record<string, unknown> = { data };
  if (preview) body.preview = true;
  if (options.businessReference) body.business_reference = options.businessReference;
  if (options.correlationId) body.correlation_id = options.correlationId;
  if (options.metadata) body.metadata = options.metadata;
  if (options.control) body.control = options.control;
  if (options.mockData) body.mock_data = options.mockData;
  if (entity?.type && entity?.id) {
    body.entity_type = entity.type;
    body.entity_id = entity.id;
  }
  const headers = jsonHeaders(key);
  if (options.idempotencyKey) headers['Idempotency-Key'] = options.idempotencyKey;
  const res = await fetcher(`/v1/flows/${slug}/${env}/decide`, {
    method: 'POST',
    headers,
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST decide failed`);
  }
  return (await res.json()) as DecideResult;
}

export interface BatchResult {
  index: number;
  decision_id?: string;
  status: BatchStatus;
  data?: Record<string, unknown>;
  disposition?: Disposition;
  error?: string;
  seq?: number;
}

export interface BatchReport {
  total: number;
  completed: number;
  failed: number;
  rejected: number;
  results: BatchResult[];
  seq?: number;
}

// batchDecide runs a dataset of inputs through a published flow — each row a real
// recorded decision (appears in history, metrics, audit), unlike a backtest.
export async function batchDecide(
  key: string,
  slug: string,
  env: string,
  dataset: Record<string, unknown>[],
  entity?: EntityRef,
  fetcher: typeof fetch = recordingFetch
): Promise<BatchReport> {
  const body: Record<string, unknown> = { dataset };
  if (entity?.type && entity?.id) {
    body.entity_type = entity.type;
    body.entity_id = entity.id;
  }
  const res = await fetcher(`/v1/flows/${slug}/${env}/decide/batch`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) return errorOrStatus(res, 'POST batch decide failed');
  return (await res.json()) as BatchReport;
}

export interface PreApproveResult {
  index: number;
  entity_id?: string;
  decision_id?: string;
  status: BatchStatus;
  disposition?: Disposition;
  granted: boolean;
  preapproval_id?: string;
  reason?: string;
  error?: string;
  seq?: number;
}

export interface PreApproveBatchReport {
  total: number;
  granted: number;
  skipped: number;
  failed: number;
  rejected: number;
  results: PreApproveResult[];
  seq?: number;
}

// preapproveBatch runs a population through the flow + its bound policy and grants
// a time-boxed pre-approval for every row the policy disposes to `disposition`
// (default approve), keyed by each row's `entityKey` field.
export async function preapproveBatch(
  key: string,
  slug: string,
  env: string,
  body: {
    dataset: Record<string, unknown>[];
    entity_type: string;
    entity_key: string;
    disposition?: Disposition;
    valid_days: number;
    note?: string;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<PreApproveBatchReport> {
  const res = await fetcher(`/v1/flows/${slug}/${env}/preapprove/batch`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) return errorOrStatus(res, 'POST preapprove batch failed');
  return (await res.json()) as PreApproveBatchReport;
}
