// SPDX-License-Identifier: AGPL-3.0-or-later

// Monitoring a flow: metrics, objectives, monitors, assertions, drift, webhooks,
// deliveries, and what the recorded decisions say about each node.

import type { Disposition, MonitorMetric, MonitorOp, RunStatus } from '../enums.generated';
import { authHeaders, errorOrStatus, jsonHeaders, recordingFetch } from './core';

export interface VariantStats {
  started: number;
  completed: number;
  failed: number;
}

export interface FlowMetrics {
  flow_id: string;
  total: number;
  completed: number;
  failed: number;
  total_duration_ms: number;
  avg_duration_ms: number;
  by_environment: Record<string, number>;
  by_version: Record<string, number>;
  by_variant: Record<string, VariantStats>;
  by_disposition?: Record<string, number>;
}

export async function getFlowMetrics(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<FlowMetrics> {
  const res = await fetcher(`/v1/flows/${flowId}/metrics`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/flows/${flowId}/metrics failed`);
  }
  return (await res.json()) as FlowMetrics;
}

export interface SLOConfig {
  success_target: number; // fraction in [0,1]
  latency_target_ms: number; // 0 = no latency objective
  window_days?: number; // rolling window; 0/undefined = all-time
}

export interface SLOAttainment {
  window_days: number; // rolling window measured over (0 = all-time)
  decisions: number;
  success_rate: number;
  success_target: number;
  success_met: boolean;
  error_budget: number;
  budget_remaining: number; // 1 = full budget, <0 = over budget
  avg_latency_ms: number;
  latency_target_ms: number;
  latency_met: boolean;
}

export interface SLOResponse {
  slo: SLOConfig | null;
  attainment?: SLOAttainment;
}

export async function getFlowSLO(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<SLOResponse> {
  const res = await fetcher(`/v1/flows/${flowId}/slo`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/flows/${flowId}/slo failed`);
  }
  return (await res.json()) as SLOResponse;
}

export async function putFlowSLO(
  key: string,
  flowId: string,
  slo: SLOConfig,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/slo`, {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify(slo)
  });
  if (!res.ok) {
    return errorOrStatus(res, `PUT /v1/flows/${flowId}/slo`);
  }
}

export interface MonitorStatus {
  actual: number;
  computable: boolean;
  firing: boolean;
  /**
   * A stability index past its threshold that does not fire: too few decisions to tell
   * a shift from what sampling alone produces.
   */
  within_noise?: boolean;
}

export interface Monitor {
  monitor_id: string;
  flow_id: string;
  metric: MonitorMetric;
  op: MonitorOp;
  threshold: number;
  description?: string;
  status: MonitorStatus;
}

export async function listMonitors(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Monitor[]> {
  const res = await fetcher(`/v1/flows/${flowId}/monitors`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/flows/${flowId}/monitors`);
  }
  return ((await res.json()) as { monitors: Monitor[] }).monitors ?? [];
}

export async function defineMonitor(
  key: string,
  flowId: string,
  body: { metric: MonitorMetric; op: MonitorOp; threshold: number; description?: string },
  fetcher: typeof fetch = recordingFetch
): Promise<{ monitor_id: string }> {
  const res = await fetcher(`/v1/flows/${flowId}/monitors`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST monitor');
  }
  return (await res.json()) as { monitor_id: string };
}

export async function deleteMonitor(
  key: string,
  flowId: string,
  monitorId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/monitors/${monitorId}`, {
    method: 'DELETE',
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'DELETE monitor');
  }
}

export interface FiredMonitor {
  monitor_id: string;
  metric: MonitorMetric;
  op: MonitorOp;
  threshold: number;
  actual: number;
  description?: string;
}

export interface DeliveryResult {
  webhook_id: string;
  url: string;
  ok: boolean;
  status?: number;
  error?: string;
}

export interface MonitorCheck {
  flow_id: string;
  checked: number;
  fired: FiredMonitor[];
  deliveries?: DeliveryResult[];
}

// checkMonitors evaluates a flow's monitors and pushes the firing ones to every
// active webhook (the pull-based alerting trigger).
export async function checkMonitors(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<MonitorCheck> {
  const res = await fetcher(`/v1/flows/${flowId}/monitors/check`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST monitor check');
  }
  return (await res.json()) as MonitorCheck;
}

export interface AssertionCase {
  name: string;
  input: Record<string, unknown>;
  expect: Record<string, unknown>;
}

export interface AssertionResult {
  name: string;
  passed: boolean;
  status: RunStatus;
  got?: Record<string, unknown>;
  mismatch?: string[];
  error?: string;
}

export interface AssertionReport {
  total: number;
  passed: number;
  failed: number;
  results: AssertionResult[];
}

export async function getAssertions(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AssertionCase[]> {
  const res = await fetcher(`/v1/flows/${flowId}/assertions`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET assertions');
  }
  return ((await res.json()) as { cases: AssertionCase[] }).cases ?? [];
}

export async function setAssertions(
  key: string,
  flowId: string,
  cases: AssertionCase[],
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/assertions`, {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify({ cases })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'PUT assertions');
  }
}

export async function runAssertions(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AssertionReport> {
  const res = await fetcher(`/v1/flows/${flowId}/assertions/run`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST assertions run');
  }
  return (await res.json()) as AssertionReport;
}

export interface DriftBucket {
  disposition: Disposition;
  baseline: number;
  current: number;
  delta: number;
}

export interface DriftReport {
  has_baseline: boolean;
  has_current: boolean;
  max_drift: number;
  psi: number; // population stability index over the disposition buckets
  kl: number; // Kullback–Leibler divergence over the disposition buckets
  baseline_total?: number;
  current_total: number;
  buckets?: DriftBucket[];
}

// captureBaseline snapshots the flow's current disposition distribution as the
// reference that distribution_drift monitors measure against.
export async function captureBaseline(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/baseline`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST baseline');
  }
}

export async function getDrift(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<DriftReport> {
  const res = await fetcher(`/v1/flows/${flowId}/drift`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET drift');
  }
  return (await res.json()) as DriftReport;
}

// A Webhook is a delivery channel: an endpoint alerts are broadcast to and, when
// it has a name, durable deliveries are addressed to. A paused channel is sent
// nothing until it is resumed; a retired one is not listed.
export interface Webhook {
  webhook_id: string;
  name?: string; // how a durable delivery addresses the channel
  url: string;
  note?: string;
  template?: string; // Go text/template rendered against the alert payload (empty = raw JSON)
  events?: string[]; // routing filter on the delivery reason (empty = all)
  receipt_key?: string; // base64 Ed25519 key that signs the provider's receipts
  max_attempts: number;
  stage: 'active' | 'paused';
  paused_reason?: string;
  active: boolean;
  delivery_count: number;
  last_status?: number;
  last_ok: boolean;
  last_error?: string;
  last_delivery_at?: string;
  created_at: string;
}

export async function listWebhooks(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Webhook[]> {
  const res = await fetcher('/v1/webhooks', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/webhooks');
  }
  return ((await res.json()) as { webhooks: Webhook[] }).webhooks ?? [];
}

export async function subscribeWebhook(
  key: string,
  url: string,
  note: string,
  opts: {
    template?: string;
    events?: string[];
    name?: string;
    receiptKey?: string;
    maxAttempts?: number;
  } = {},
  fetcher: typeof fetch = recordingFetch
): Promise<{ webhook_id: string }> {
  const res = await fetcher('/v1/webhooks', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({
      url,
      name: opts.name || undefined,
      note: note || undefined,
      template: opts.template || undefined,
      events: opts.events && opts.events.length > 0 ? opts.events : undefined,
      receipt_key: opts.receiptKey || undefined,
      max_attempts: opts.maxAttempts || undefined
    })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/webhooks');
  }
  return (await res.json()) as { webhook_id: string };
}

export async function deleteWebhook(
  key: string,
  webhookId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/webhooks/${webhookId}`, {
    method: 'DELETE',
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'DELETE /v1/webhooks');
  }
}

// pauseWebhook holds a channel: alerts skip it and its deliveries wait.
export async function pauseWebhook(
  key: string,
  webhookId: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/webhooks/${encodeURIComponent(webhookId)}/pause`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ reason })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'pause channel');
  }
}

export async function resumeWebhook(
  key: string,
  webhookId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/webhooks/${encodeURIComponent(webhookId)}/resume`, {
    method: 'POST',
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'resume channel');
  }
}

// DeliveryStatus: accepted means the channel's endpoint answered 2xx; delivered
// and failed are said only by a receipt the provider signed.
export type DeliveryStatus = 'pending' | 'accepted' | 'delivered' | 'failed' | 'dead_lettered';

export interface DeliveryAttempt {
  attempt: number;
  started_at: string;
  finished_at?: string;
  outcome?: 'accepted' | 'retryable' | 'permanent';
  status?: number;
  error?: string;
}

export interface DeliveryReceipt {
  status: 'delivered' | 'failed';
  provider_reference: string;
  occurred_at: string;
  recorded_at: string;
  recorded_by: string;
}

// Delivery is one durable delivery of a retained artifact to a channel.
export interface Delivery {
  delivery_id: string;
  webhook_id: string;
  channel: string;
  kind: string;
  ref: string;
  subject?: string;
  content_type: string;
  content_hash: string;
  hash_algo: string;
  max_attempts: number;
  status: DeliveryStatus;
  attempts: DeliveryAttempt[];
  dead_letter_reason?: string;
  receipts?: DeliveryReceipt[];
  redrive_of?: string;
  redriven_by?: string;
  requested_at: string;
  requested_by: string;
  updated_at: string;
}

export async function listDeliveries(
  key: string,
  filter: { kind?: string; ref?: string; status?: DeliveryStatus } = {},
  fetcher: typeof fetch = recordingFetch
): Promise<Delivery[]> {
  const q = new URLSearchParams();
  if (filter.kind) q.set('kind', filter.kind);
  if (filter.ref) q.set('ref', filter.ref);
  if (filter.status) q.set('status', filter.status);
  const query = q.toString();
  const res = await fetcher(`/v1/deliveries${query ? `?${query}` : ''}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/deliveries');
  }
  return ((await res.json()) as { deliveries: Delivery[] }).deliveries ?? [];
}

// redriveDelivery opens a new delivery of the same artifact in place of one
// that was dead-lettered or that its provider reported failed.
export async function redriveDelivery(
  key: string,
  deliveryId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ delivery_id: string }> {
  const res = await fetcher(`/v1/deliveries/${encodeURIComponent(deliveryId)}/redrive`, {
    method: 'POST',
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'redrive delivery');
  }
  return (await res.json()) as { delivery_id: string };
}

export interface NodeStat {
  node_id: string;
  type: string;
  count: number;
  pct: number;
}

export interface FlowNodeStats {
  total: number;
  dispositions: { approve: number; decline: number; refer: number };
  nodes: NodeStat[];
}

// flowNodeStats returns per-node traversal counts over the flow's recorded decisions —
// the data behind the builder's heatmap (which nodes are hot, which are never hit).
export async function flowNodeStats(
  key: string,
  flowId: string,
  environment?: string,
  fetcher: typeof fetch = recordingFetch
): Promise<FlowNodeStats> {
  const q = environment ? `?environment=${encodeURIComponent(environment)}` : '';
  const res = await fetcher(`/v1/flows/${flowId}/node-stats${q}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/flows/${flowId}/node-stats failed`);
  }
  return (await res.json()) as FlowNodeStats;
}

export interface CounterfactualFlip {
  field: string;
  from: number;
  to: number;
  direction: 'increase' | 'decrease';
  disposition: string;
}

export interface Counterfactual {
  disposition: string;
  flips: CounterfactualFlip[];
  searched: number;
}

// decisionCounterfactual searches the minimal single-field input changes that would flip
// a non-favorable decision to a better disposition ("what would change the outcome?").
export async function decisionCounterfactual(
  key: string,
  decisionId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Counterfactual> {
  const res = await fetcher(`/v1/decisions/${decisionId}/counterfactual`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: '{}'
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/decisions/${decisionId}/counterfactual failed`);
  }
  return (await res.json()) as Counterfactual;
}

export interface CoverageBranch {
  from: string;
  to: string;
  branch: string;
}

export interface Coverage {
  runs: number;
  failed_runs: number;
  fields: string[];
  nodes: { node_id: string; type: string; hits: number }[];
  branches: { from: string; to: string; branch: string; hits: number }[];
  dispositions: { approve: number; decline: number; refer: number };
  dead_nodes: string[];
  dead_branches: CoverageBranch[];
}

// flowCoverage fuzzes synthetic inputs through a flow and reports node/branch hit
// coverage — surfacing dead branches and the disposition spread (a policy red-team).
export async function flowCoverage(
  key: string,
  flowId: string,
  opts: { version?: number; runs?: number; mock_data?: Record<string, unknown> } = {},
  fetcher: typeof fetch = recordingFetch
): Promise<Coverage> {
  const res = await fetcher(`/v1/flows/${flowId}/coverage`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(opts)
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/flows/${flowId}/coverage failed`);
  }
  return (await res.json()) as Coverage;
}
