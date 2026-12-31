// SPDX-License-Identifier: AGPL-3.0-or-later

// Flows: the catalog, versions, import and export, backtests, and the authoring copilot.

import type { DeploymentRequestStatus, Environment, NodeType, RunStatus } from '../enums.generated';
import { authHeaders, errorOrStatus, jsonHeaders, recordingFetch } from './core';

export interface GraphNode {
  id: string;
  type: NodeType;
  name?: string;
  config?: unknown;
  position?: { x: number; y: number }; // builder canvas coordinate (presentation only)
  lane?: string; // swimlane the node belongs to (presentation/organizational)
}

export interface GraphEdge {
  from: string;
  to: string;
  branch?: string;
}

export interface FlowGraph {
  nodes: GraphNode[];
  edges: GraphEdge[];
}

export interface FlowVersion {
  version: number;
  etag: string;
  graph: FlowGraph;
  source_graph?: FlowGraph;
  dependencies?: FlowDependency[];
  changeset_id?: string;
  draft_id?: string;
  draft_revision?: number;
  input_schema?: unknown;
  published_at?: string;
  published_by?: string;
}

export interface FlowDependency {
  component_id: string;
  version: number;
  etag: string;
}

export interface DeploymentView {
  version: number;
  // Set only on a deployment made while a deployment could still split traffic. It
  // keeps serving that split until the environment is next deployed.
  challenger_version?: number;
  challenger_pct?: number;
  previous_version?: number; // the version live before this one (for rollback)
}

export interface DeploymentRequest {
  request_id: string;
  environment: Environment;
  version: number;
  // Set only on a request raised for a traffic split; it can no longer be approved.
  challenger_version?: number;
  challenger_pct?: number;
  schedule_id?: string;
  at?: string;
  until?: string;
  status: DeploymentRequestStatus;
  reason?: string;
  requested_by: string;
  requested_at: string;
  decided_by?: string;
  decided_at?: string;
}

export interface PromotionStagePolicy {
  require_assertions: boolean;
  require_no_firing_monitors: boolean;
  allow_force: boolean;
  require_review: boolean;
}

export interface Flow {
  flow_id: string;
  slug: string;
  name: string;
  description?: string;
  latest: number;
  versions: FlowVersion[];
  deployments?: Record<string, DeploymentView>;
  deployment_requests?: DeploymentRequest[];
  promotion_policy?: Record<string, PromotionStagePolicy>;
}

// normalizeFlow makes the wire shape honest against the Flow type: the Go API
// omits empty collections (omitempty), so an unpublished flow arrives WITHOUT
// `versions` — normalize once here so no consumer needs a null guard to iterate.
function normalizeFlow(f: Flow): Flow {
  return { ...f, versions: f.versions ?? [] };
}

export async function listFlows(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Flow[]> {
  const res = await fetcher('/v1/flows', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/flows failed`);
  }
  const body = (await res.json()) as { flows: Flow[] };
  return (body.flows ?? []).map(normalizeFlow);
}

export async function createFlow(
  key: string,
  slug: string,
  name: string,
  description = '',
  fetcher: typeof fetch = recordingFetch
): Promise<{ flow_id: string }> {
  // description is optional on the wire — omit it entirely when blank rather
  // than sending an empty string.
  const body = description.trim()
    ? { slug, name, description: description.trim() }
    : { slug, name };
  const res = await fetcher('/v1/flows', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/flows failed`);
  }
  return (await res.json()) as { flow_id: string };
}

// updateFlow patches a flow's mutable metadata (today: the description).
export async function updateFlow(
  key: string,
  flowId: string,
  patch: { description: string },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}`, {
    method: 'PATCH',
    headers: jsonHeaders(key),
    body: JSON.stringify(patch)
  });
  if (!res.ok) {
    return errorOrStatus(res, `PATCH /v1/flows/${flowId} failed`);
  }
}

export async function getFlow(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Flow> {
  const res = await fetcher(`/v1/flows/${flowId}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/flows/${flowId} failed`);
  }
  return normalizeFlow((await res.json()) as Flow);
}

// ExportFormat is a flow export the builder offers (diagrams + portable data).
export type ExportFormat = 'mermaid' | 'mermaid-state' | 'bpmn' | 'dot' | 'json';

// exportFlow fetches a flow version rendered as a diagram (text), failing loudly.
export async function exportFlow(
  key: string,
  flowId: string,
  format: ExportFormat,
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/flows/${flowId}/export?format=${format}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, `export (${format}) failed`);
  }
  return res.text();
}

// exportAuthoringDraft returns the current canvas as byte-stable canonical v1
// source, without target-workspace version/deployment metadata or layout noise.
export async function exportAuthoringDraft(
  key: string,
  draftId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(`/v1/authoring/drafts/${encodeURIComponent(draftId)}/export`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'export canonical authoring draft');
  }
  return res.text();
}

export interface FlowImportResult {
  flow_id: string;
  draft_id: string;
  revision: number;
  created: boolean;
  migration_report: CanonicalMigrationReport;
  event_id: string;
  seq: number;
}

export interface CanonicalMigrationReport {
  rewrites: Array<{
    path: string;
    from: string;
    to: string;
    reason: string;
  }>;
}

function canonicalFlowDocument(doc: unknown): Record<string, unknown> {
  if (doc === null || typeof doc !== 'object' || Array.isArray(doc)) {
    throw new Error('canonical flow import must be a JSON object');
  }
  const source = doc as Record<string, unknown>;
  // The older flow JSON export carries target-workspace publication metadata
  // (`version`, `etag`) that is deliberately not part of repository source.
  // Recognize that unversioned shape explicitly and project only its documented
  // source fields. Once a caller supplies a canonical marker, preserve every
  // field so the strict server decoder still catches typos and future semantics.
  if (source.format_version === undefined && source.kind === undefined) {
    return {
      format_version: 'intraktible.authoring/v1',
      kind: 'flow',
      slug: source.slug,
      name: source.name,
      description: source.description,
      graph: source.graph,
      input_schema: source.input_schema
    };
  }
  return {
    ...source,
    format_version: source.format_version ?? 'intraktible.authoring/v1',
    kind: source.kind ?? 'flow'
  };
}

// importFlow creates a durable draft from a versioned canonical source. Recognized
// legacy JSON flow exports are projected to source fields and wrapped in the v1
// envelope; canonical documents remain strict. Neither form publishes or deploys
// without the normal changeset review.
export async function importFlow(
  key: string,
  doc: unknown,
  fetcher: typeof fetch = recordingFetch,
  idempotencyKey: string = crypto.randomUUID()
): Promise<FlowImportResult> {
  const res = await fetcher('/v1/authoring/import', {
    method: 'POST',
    headers: { ...jsonHeaders(key), 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(canonicalFlowDocument(doc))
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/authoring/import');
  }
  return (await res.json()) as FlowImportResult;
}

export interface FlowBundleResult {
  flow_id: string;
  draft_id: string;
  revision: number;
  created: boolean;
  migration_report: CanonicalMigrationReport;
}

export interface FlowBundleImport {
  imports: FlowBundleResult[];
  seq: number;
}

// importFlowBundle validates the complete versioned document before creating
// one independently reviewable durable draft per flow.
export async function importFlowBundle(
  key: string,
  bundle: unknown,
  fetcher: typeof fetch = recordingFetch,
  idempotencyKey: string = crypto.randomUUID()
): Promise<FlowBundleImport> {
  if (bundle === null || typeof bundle !== 'object' || Array.isArray(bundle)) {
    throw new Error('canonical bundle import must be a JSON object');
  }
  const flows = (bundle as { flows?: unknown }).flows;
  if (!Array.isArray(flows)) {
    throw new Error('canonical bundle import requires a flows array');
  }
  const document = {
    format_version:
      (bundle as Record<string, unknown>).format_version ?? 'intraktible.authoring/v1',
    kind: (bundle as Record<string, unknown>).kind ?? 'bundle',
    flows: flows.map(canonicalFlowDocument)
  };
  const res = await fetcher('/v1/authoring/import-bundle', {
    method: 'POST',
    headers: { ...jsonHeaders(key), 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(document)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/authoring/import-bundle');
  }
  return (await res.json()) as FlowBundleImport;
}

export interface BacktestOutcome {
  status: RunStatus;
  output?: Record<string, unknown>;
  error?: string;
}

export interface BacktestRecord {
  index: number;
  baseline: BacktestOutcome;
  candidate?: BacktestOutcome;
  changed?: boolean;
}

export interface BacktestReport {
  summary: {
    total: number;
    compare: boolean;
    baseline_completed: number;
    baseline_failed: number;
    candidate_completed?: number;
    candidate_failed?: number;
    changed: number;
  };
  records: BacktestRecord[];
}

export async function backtestFlow(
  key: string,
  flowId: string,
  body: { version?: number; compare_version?: number; dataset: Record<string, unknown>[] },
  fetcher: typeof fetch = recordingFetch
): Promise<BacktestReport> {
  const res = await fetcher(`/v1/flows/${flowId}/backtest`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) return errorOrStatus(res, 'backtest failed');
  return (await res.json()) as BacktestReport;
}

export interface SweepPoint {
  value: unknown;
  status: RunStatus;
  output?: Record<string, unknown>;
  error?: string;
  changed: boolean;
}

export interface SweepReport {
  field: string;
  points: SweepPoint[];
  transitions: number;
}

// whatif runs a sensitivity analysis: sweep one input field across values and
// see how the flow's outcome shifts (record-nothing, pure engine).
export async function whatif(
  key: string,
  flowId: string,
  body: { base: Record<string, unknown>; field: string; values: unknown[]; version?: number },
  fetcher: typeof fetch = recordingFetch
): Promise<SweepReport> {
  const res = await fetcher(`/v1/flows/${flowId}/whatif`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST whatif');
  }
  return (await res.json()) as SweepReport;
}

export async function publishVersion(
  key: string,
  flowId: string,
  graph: FlowGraph,
  inputSchema?: unknown,
  fetcher: typeof fetch = recordingFetch
): Promise<{ version: number; etag: string; published?: boolean }> {
  const body = inputSchema === undefined ? { graph } : { graph, input_schema: inputSchema };
  const res = await fetcher(`/v1/flows/${flowId}/versions`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  // Surface the backend's validation message (fail loudly, visibly).
  if (!res.ok) return errorOrStatus(res, 'publish version failed');
  return (await res.json()) as { version: number; etag: string; published?: boolean };
}

// copilotExplain returns a plain-language explanation of a flow graph.
export async function copilotExplain(
  key: string,
  graph: unknown,
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher('/v1/copilot/explain', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ graph })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/copilot/explain');
  }
  return ((await res.json()) as { text: string }).text ?? '';
}

// copilotSuggest turns a natural-language requirement into suggested decision logic.
export async function copilotSuggest(
  key: string,
  prompt: string,
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher('/v1/copilot/suggest', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ prompt })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/copilot/suggest');
  }
  return ((await res.json()) as { text: string }).text ?? '';
}

// copilotGenerate returns a server-validated flow graph for a requirement (throws
// with the server message on 422 when the model can't produce a valid flow).
export async function copilotGenerate(
  key: string,
  prompt: string,
  fetcher: typeof fetch = recordingFetch
): Promise<unknown> {
  const res = await fetcher('/v1/copilot/generate', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ prompt })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/copilot/generate');
  }
  return ((await res.json()) as { graph: unknown }).graph;
}

// --- Decision intelligence: node-stats (heatmap), counterfactual, coverage ------------
