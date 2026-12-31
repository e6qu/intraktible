// SPDX-License-Identifier: AGPL-3.0-or-later

// Agents: registry drafts, and the governed templates, releases, evaluations,
// deployments, and assists.

import type {
  AgentDeploymentStatus,
  AgentGraderKind,
  AgentReleaseStatus,
  AgentRunStatus,
  AgentToolApprovalMode,
  AgentToolApprovalStatus,
  Environment
} from '../enums.generated';
import { authHeaders, errorOrStatus, jsonHeaders, recordingFetch } from './core';

export interface Agent {
  name: string;
  provider?: string;
  model?: string;
  system?: string;
  schema?: unknown;
  tools?: string[];
  latest?: number; // current version number (registry)
  runs: number;
  updated_at: string;
}

export interface AgentRun {
  run_id: string;
  agent: string;
  model?: string;
  prompt: string;
  status: AgentRunStatus;
  text?: string;
  structured?: unknown;
  error?: string;
  version?: number;
  attempt?: number;
  max_attempts?: number;
  timeout_ms?: number;
  worker_owner?: string;
  lease_until?: string;
  cancel_requested?: boolean;
  business_reference?: string;
  correlation_id?: string;
  prompt_tokens?: number;
  completion_tokens?: number;
  case_id?: string;
  seq: number;
  at: string;
}

export interface RunResult {
  run_id: string;
  status: AgentRunStatus;
  text?: string;
  structured?: unknown;
  error?: string;
  seq: number;
}

export interface ModelUsage {
  runs: number;
  prompt_tokens: number;
  completion_tokens: number;
}

export interface RunSummary {
  total: number;
  completed: number;
  failed: number;
  running: number;
  retrying: number;
  cancelled: number;
  timed_out: number;
  dead_letter: number;
  by_agent: Record<string, number>;
  prompt_tokens: number;
  completion_tokens: number;
  by_model: Record<string, ModelUsage>;
  // Cost is present only when a price table is configured (INTRAKTIBLE_AI_PRICES).
  priced: boolean;
  total_cost_usd: number;
  cost_by_model?: Record<string, number>;
}

export async function listAgents(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Agent[]> {
  const res = await fetcher('/v1/agents', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/agents');
  }
  return ((await res.json()) as { agents: Agent[] }).agents ?? [];
}

export async function getAgent(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Agent> {
  const res = await fetcher(`/v1/agents/${name}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/agents/${name}`);
  }
  return (await res.json()) as Agent;
}

export async function defineAgent(
  key: string,
  body: {
    name: string;
    provider?: string;
    model?: string;
    system?: string;
    schema?: unknown;
    tools?: string[];
  },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/agents', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/agents');
  }
}

// Governed agent operations -----------------------------------------------------

export interface AgentTemplate {
  org?: string;
  workspace?: string;
  template_id: string;
  slug: string;
  name: string;
  description?: string;
  task: string;
  tags?: string[];
  high_impact: boolean;
  latest_release?: number;
  registered_by?: string;
  registered_at?: string;
  seq?: number;
}

export interface AgentBudget {
  max_prompt_tokens: number;
  max_completion_tokens: number;
  max_tool_calls: number;
  max_cost_usd: number;
  input_cost_per_mtok: number;
  output_cost_per_mtok: number;
  pricing_source: string;
  pricing_version: string;
  period?: 'day' | 'month';
  period_cost_usd?: number;
}

export interface AgentToolPolicy {
  name: string;
  mode: AgentToolApprovalMode;
  purpose: string;
  parameter_schema?: unknown;
}

export interface AgentReleaseSpec {
  instructions: string;
  provider: string;
  model: string;
  input_schema: unknown;
  output_schema: unknown;
  tools: AgentToolPolicy[];
  data_purposes: string[];
  dependencies: Array<{ kind: string; name: string; version: string; hash?: string }>;
  budget: AgentBudget;
  timeout_ms: number;
  max_attempts: number;
  circuit_breaker?: {
    window_minutes: number;
    min_samples: number;
    failure_rate: number;
  };
  require_citations: boolean;
  require_human_gate: boolean;
  allow_remote_agent: boolean;
  remote_protocol_url?: string;
  remote_protocol_version?: string;
  remote_credential_env?: string;
}

export interface AgentReview {
  request_id: string;
  campaign_ids: string[];
  evidence_ids: string[];
  reviewers?: string[];
  requested_by: string;
  requested_at: string;
  expires_at: string;
  decision?: 'approve' | 'reject';
  reason?: string;
  reviewed_by?: string;
  reviewed_at?: string;
  expired_at?: string;
}

export interface AgentRelease {
  template_id: string;
  release: number;
  status: AgentReleaseStatus;
  spec: AgentReleaseSpec;
  spec_hash: string;
  campaign_ids: string[];
  review?: AgentReview;
  created_by: string;
  created_at: string;
  retired_at?: string;
  seq: number;
}

export interface AgentEvalSuite {
  suite_id: string;
  version: number;
  name: string;
  description?: string;
  adversarial: boolean;
  required: boolean;
  trials: number;
  min_pass_rate: number;
  max_variance: number;
  cases: Array<Record<string, unknown>>;
  semantic_grader?: {
    provider: string;
    model: string;
    instructions: string;
    version: string;
    budget: AgentBudget;
    timeout_ms: number;
    max_attempts: number;
  };
  dataset_hash: string;
  published_by?: string;
  published_at?: string;
  seq?: number;
}

export interface AgentCampaign {
  campaign_id: string;
  template_id: string;
  release: number;
  suite_id: string;
  suite_version: number;
  total: number;
  passed: number;
  pass_rate: number;
  variance: number;
  confidence_low: number;
  confidence_high: number;
  blocking: boolean;
  trials: AgentTrialResult[];
  assessment?: AgentCampaignAssessment;
  adjudications?: AgentTrialAdjudication[];
  recorded_by?: string;
  recorded_at?: string;
  seq?: number;
}

export interface AgentTrialResult {
  case_id: string;
  trial: number;
  passed: boolean;
  status: string;
  detail?: string;
  output_hash?: string;
  citations?: string[];
  tool_calls?: string[];
  invocation_id?: string;
  provider?: string;
  model?: string;
  attempts?: number;
  latency_ms: number;
  prompt_tokens?: number;
  output_tokens?: number;
  cost_usd?: number;
  grade?: AgentGradeEvidence;
}

export interface AgentGradeEvidence {
  kind: AgentGraderKind;
  score?: number;
  passed: boolean;
  detail?: string;
  grader_hash: string;
  rubric_hash?: string;
  invocation_id?: string;
  provider?: string;
  model?: string;
  attempts?: number;
  latency_ms?: number;
  prompt_tokens?: number;
  output_tokens?: number;
  cost_usd?: number;
  output_hash?: string;
}

export interface AgentTrialAdjudication {
  campaign_id: string;
  case_id: string;
  trial: number;
  passed: boolean;
  reason: string;
  adjudicated_by: string;
  adjudicated_at: string;
}

export interface AgentCampaignAssessment {
  total: number;
  passed: number;
  pass_rate: number;
  variance: number;
  confidence_low: number;
  confidence_high: number;
  blocking: boolean;
}

export interface AgentCampaignComparison {
  suite_id: string;
  suite_version: number;
  baseline_campaign_id: string;
  baseline_template_id: string;
  baseline_release: number;
  challenger_campaign_id: string;
  challenger_template_id: string;
  challenger_release: number;
  baseline: AgentCampaignAssessment;
  challenger: AgentCampaignAssessment;
  delta_pass_rate: number;
  delta_confidence_low: number;
  delta_confidence_high: number;
  baseline_cost_usd: number;
  challenger_cost_usd: number;
  baseline_latency_ms: number;
  challenger_latency_ms: number;
  regressions: number;
  improvements: number;
  rows: Array<{
    case_id: string;
    segment?: string;
    trials: number;
    baseline_pass_rate: number;
    challenger_pass_rate: number;
    delta_pass_rate: number;
    regression: boolean;
  }>;
}

export interface AgentDeployment {
  deployment_id: string;
  template_id: string;
  release: number;
  environment: Environment;
  status: AgentDeploymentStatus;
  reason: string;
  requested_by: string;
  requested_at: string;
  activate_at?: string;
  expires_at?: string;
  activated_by?: string;
  activated_at?: string;
  paused_by?: string;
  paused_at?: string;
  resumed_by?: string;
  resumed_at?: string;
  previous_release?: number;
  seq: number;
}

export interface AgentSafetyIncident {
  incident_id: string;
  template_id: string;
  release: number;
  deployment_id?: string;
  run_id?: string;
  kind: string;
  severity: 'info' | 'warning' | 'required' | 'critical';
  summary: string;
  evidence?: Record<string, unknown>;
  status: 'open' | 'resolved';
  resolution?: string;
  opened_at: string;
  resolved_at?: string;
  seq: number;
}

export interface AgentCitation {
  evidence_id: string;
  claim: string;
  quote_hash?: string;
}

export interface AgentToolExecution {
  call_id: string;
  name: string;
  mode: 'automatic' | 'human_before_call' | 'forbidden';
  purpose: string;
  arguments_hash: string;
  result_hash: string;
  approved_by?: string;
}

export interface AgentToolApproval {
  approval_id: string;
  assist_id: string;
  invocation_id: string;
  call_id: string;
  name: string;
  purpose: string;
  arguments_hash: string;
  status: AgentToolApprovalStatus;
  requested_by: string;
  requested_at: string;
  expires_at: string;
  decided_by?: string;
  decided_at?: string;
  reason?: string;
  seq: number;
}

export interface AgentQualityMetrics {
  assists: number;
  completed: number;
  failed: number;
  awaiting_tool_approval: number;
  awaiting_result: number;
  actioned: number;
  accepted: number;
  edited: number;
  rejected: number;
  escalated: number;
  adopted: number;
  adoption_rate: number;
  adoption_ci_low: number;
  adoption_ci_high: number;
  qa_assessed: number;
  qa_agreed: number;
  qa_agreement_rate: number;
  qa_agreement_ci_low: number;
  qa_agreement_ci_high: number;
  validated_outcomes: number;
  missing_outcomes: number;
  prompt_tokens: number;
  output_tokens: number;
  cost_usd: number;
  average_latency_ms: number;
  p95_latency_ms: number;
  tool_executions: number;
  human_tool_executions: number;
  time_saved_ms: number;
  average_time_saved_ms: number;
}

export interface AgentAnalyticsReport {
  totals: AgentQualityMetrics;
  groups: Array<{
    template_id: string;
    template_name: string;
    task: string;
    release: number;
    provider: string;
    model: string;
    environment: Environment;
    deployment_id?: string;
    deployment_status?: AgentDeploymentStatus;
    campaigns: number;
    blocking_campaigns: number;
    open_incidents: number;
    metrics: AgentQualityMetrics;
  }>;
  segments: Array<{
    case_type: string;
    jurisdiction?: string;
    metrics: AgentQualityMetrics;
  }>;
}

export interface AgentAssist {
  assist_id: string;
  case_id: string;
  kind: string;
  template_id: string;
  release: number;
  environment: Environment;
  evidence_ids: string[];
  evidence_seq: number;
  current_evidence_seq: number;
  evidence_stale?: boolean;
  invocation_id: string;
  policy_source?: {
    kind: 'case_type' | 'queue';
    key: string;
    configuration_seq: number;
    policy_key: string;
    evidence_fingerprint: string;
  };
  status:
    | 'requested'
    | 'running'
    | 'awaiting_tool_approval'
    | 'completed'
    | 'failed'
    | 'dead_letter'
    | 'cancelled';
  content_erased?: boolean;
  result?: {
    suggestion?: Record<string, unknown>;
    citations?: AgentCitation[];
    unsupported?: string[];
    confidence: number;
    limitations?: string[];
    invocation_id: string;
    provider: string;
    model: string;
    attempts: number;
    latency_ms: number;
    prompt_tokens: number;
    output_tokens: number;
    cost_usd: number;
    tool_calls?: AgentToolExecution[];
  };
  failure?: string;
  action?: {
    assist_id: string;
    action: 'accepted' | 'edited' | 'rejected' | 'escalated';
    final?: Record<string, unknown>;
    reason?: string;
    time_saved_ms?: number;
    evidence_head_seq: number;
    evidence_stale?: boolean;
  };
  suggestion_hash?: string;
  final_hash?: string;
  differences?: Array<{ path: string; kind: 'added' | 'removed' | 'changed' }>;
  action_final_erased?: boolean;
  requested_by: string;
  requested_at: string;
  completed_at?: string;
  attempt?: number;
  lease_until?: string;
  seq: number;
}

async function governedJSON<T>(
  path: string,
  key: string,
  init: RequestInit = {},
  fetcher: typeof fetch = recordingFetch
): Promise<T> {
  const headers = new Headers(init.body ? jsonHeaders(key) : authHeaders(key));
  new Headers(init.headers).forEach((value, name) => headers.set(name, value));
  const res = await fetcher(path, {
    ...init,
    headers
  });
  if (!res.ok) return errorOrStatus(res, `${init.method ?? 'GET'} ${path}`);
  return (await res.json()) as T;
}

export async function listAgentTemplates(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentTemplate[]> {
  const body = await governedJSON<{ templates: AgentTemplate[] }>(
    '/v1/agent-templates',
    key,
    {},
    fetcher
  );
  return body.templates ?? [];
}

export async function createAgentTemplate(
  key: string,
  template: Omit<AgentTemplate, 'org' | 'workspace' | 'latest_release' | 'seq'>,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentTemplate> {
  const body = await governedJSON<{ template: AgentTemplate }>(
    '/v1/agent-templates',
    key,
    { method: 'POST', body: JSON.stringify(template) },
    fetcher
  );
  return body.template;
}

export function getAgentTemplate(
  key: string,
  templateID: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentTemplate> {
  return governedJSON(`/v1/agent-templates/${encodeURIComponent(templateID)}`, key, {}, fetcher);
}

export async function listAgentReleases(
  key: string,
  templateID: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentRelease[]> {
  const body = await governedJSON<{ releases: AgentRelease[] }>(
    `/v1/agent-templates/${encodeURIComponent(templateID)}/releases`,
    key,
    {},
    fetcher
  );
  return body.releases ?? [];
}

export async function createAgentRelease(
  key: string,
  templateID: string,
  spec: AgentReleaseSpec,
  fetcher: typeof fetch = recordingFetch
): Promise<{ release: number; spec_hash: string; seq: number }> {
  return governedJSON(
    `/v1/agent-templates/${encodeURIComponent(templateID)}/releases`,
    key,
    { method: 'POST', body: JSON.stringify({ spec }) },
    fetcher
  );
}

export async function listAgentEvalSuites(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentEvalSuite[]> {
  const body = await governedJSON<{ suites: AgentEvalSuite[] }>(
    '/v1/agent-eval-suites',
    key,
    {},
    fetcher
  );
  return body.suites ?? [];
}

export async function publishAgentEvalSuite(
  key: string,
  suite: Omit<AgentEvalSuite, 'version' | 'dataset_hash'> & {
    version?: number;
    dataset_hash?: string;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<AgentEvalSuite> {
  const body = await governedJSON<{ suite: AgentEvalSuite }>(
    '/v1/agent-eval-suites',
    key,
    { method: 'POST', body: JSON.stringify(suite) },
    fetcher
  );
  return body.suite;
}

export async function runAgentCampaign(
  key: string,
  templateID: string,
  release: number,
  suiteID: string,
  suiteVersion: number,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentCampaign> {
  const body = await governedJSON<{ campaign: AgentCampaign }>(
    `/v1/agent-templates/${encodeURIComponent(templateID)}/releases/${release}/campaigns`,
    key,
    {
      method: 'POST',
      body: JSON.stringify({ suite_id: suiteID, suite_version: suiteVersion })
    },
    fetcher
  );
  return body.campaign;
}

export async function listAgentCampaigns(
  key: string,
  templateID: string,
  release: number,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentCampaign[]> {
  const body = await governedJSON<{ campaigns: AgentCampaign[] }>(
    `/v1/agent-templates/${encodeURIComponent(templateID)}/releases/${release}/campaigns`,
    key,
    {},
    fetcher
  );
  return body.campaigns ?? [];
}

export async function adjudicateAgentCampaignTrial(
  key: string,
  campaignID: string,
  caseID: string,
  trial: number,
  passed: boolean,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ event_id: string; seq: number }> {
  return governedJSON(
    `/v1/agent-eval-campaigns/${encodeURIComponent(campaignID)}/trials/${encodeURIComponent(caseID)}/${trial}/adjudication`,
    key,
    { method: 'POST', body: JSON.stringify({ passed, reason }) },
    fetcher
  );
}

export async function compareAgentCampaigns(
  key: string,
  baselineCampaignID: string,
  challengerCampaignID: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentCampaignComparison> {
  const query = new URLSearchParams({
    baseline_campaign_id: baselineCampaignID,
    challenger_campaign_id: challengerCampaignID
  });
  return governedJSON(`/v1/agent-eval-comparisons?${query}`, key, {}, fetcher);
}

export async function downloadAgentCampaign(
  key: string,
  campaignID: string,
  format: 'json' | 'csv',
  fetcher: typeof fetch = recordingFetch
): Promise<Blob> {
  const path = `/v1/agent-eval-campaigns/${encodeURIComponent(campaignID)}/export?format=${format}`;
  const response = await fetcher(path, { headers: authHeaders(key) });
  if (!response.ok) return errorOrStatus(response, `GET ${path}`);
  return response.blob();
}

export async function requestAgentReleaseReview(
  key: string,
  templateID: string,
  release: number,
  campaignIDs: string[],
  evidenceIDs: string[],
  reviewers: string[],
  expiresAt: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ request_id: string; seq: number }> {
  return governedJSON(
    `/v1/agent-templates/${encodeURIComponent(templateID)}/releases/${release}/review-request`,
    key,
    {
      method: 'POST',
      body: JSON.stringify({
        campaign_ids: campaignIDs,
        evidence_ids: evidenceIDs,
        reviewers,
        expires_at: expiresAt
      })
    },
    fetcher
  );
}

export function reviewAgentRelease(
  key: string,
  templateID: string,
  release: number,
  requestID: string,
  decision: 'approve' | 'reject',
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-templates/${encodeURIComponent(templateID)}/releases/${release}/review`,
    key,
    { method: 'POST', body: JSON.stringify({ request_id: requestID, decision, reason }) },
    fetcher
  );
}

export async function listAgentDeployments(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentDeployment[]> {
  const body = await governedJSON<{ deployments: AgentDeployment[] }>(
    '/v1/agent-deployments',
    key,
    {},
    fetcher
  );
  return body.deployments ?? [];
}

// One call a decision's AI node made to a deployed release. The prompt and the
// output stay in the decision's own record.
export interface AgentNodeRun {
  run_id: string;
  template_id: string;
  release: number;
  deployment_id: string;
  environment: Environment;
  node_id: string;
  effect_key?: string;
  attempt?: number;
  status: 'running' | 'completed' | 'failed';
  provider: string;
  model: string;
  attempts: number;
  latency_ms: number;
  prompt_tokens: number;
  output_tokens: number;
  cost_usd: number;
  reason?: string;
  requested_by: string;
  requested_at: string;
  closed_at?: string;
  seq: number;
}

export interface AgentNodeRunTotals {
  runs: number;
  completed: number;
  failed: number;
  running: number;
  prompt_tokens: number;
  output_tokens: number;
  cost_usd: number;
}

// The decision calls one deployment served: totals over all of them, and the
// most recent.
export function listAgentNodeRuns(
  key: string,
  deploymentID: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ totals: AgentNodeRunTotals; node_runs: AgentNodeRun[] }> {
  return governedJSON(
    `/v1/agent-deployments/${encodeURIComponent(deploymentID)}/node-runs`,
    key,
    {},
    fetcher
  );
}

export function deployAgentRelease(
  key: string,
  request: {
    template_id: string;
    release: number;
    environment: Environment;
    at?: string;
    expires_at?: string;
    reason: string;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<{ deployment_id: string; seq: number }> {
  return governedJSON(
    '/v1/agent-deployments',
    key,
    { method: 'POST', body: JSON.stringify(request) },
    fetcher
  );
}

export function pauseAgentDeployment(
  key: string,
  deploymentID: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-deployments/${encodeURIComponent(deploymentID)}/pause`,
    key,
    { method: 'POST', body: JSON.stringify({ reason }) },
    fetcher
  );
}

export function resumeAgentDeployment(
  key: string,
  deploymentID: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-deployments/${encodeURIComponent(deploymentID)}/resume`,
    key,
    { method: 'POST', body: JSON.stringify({ reason }) },
    fetcher
  );
}

export function activateAgentDeployment(
  key: string,
  deploymentID: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-deployments/${encodeURIComponent(deploymentID)}/activate`,
    key,
    { method: 'POST', body: '{}' },
    fetcher
  );
}

export function rollbackAgentDeployment(
  key: string,
  deploymentID: string,
  toRelease: number,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-deployments/${encodeURIComponent(deploymentID)}/rollback`,
    key,
    { method: 'POST', body: JSON.stringify({ to_release: toRelease, reason }) },
    fetcher
  );
}

export function retireAgentRelease(
  key: string,
  templateID: string,
  release: number,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-templates/${encodeURIComponent(templateID)}/releases/${release}/retire`,
    key,
    { method: 'POST', body: JSON.stringify({ reason }) },
    fetcher
  );
}

export async function listAgentSafetyIncidents(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentSafetyIncident[]> {
  const body = await governedJSON<{ incidents: AgentSafetyIncident[] }>(
    '/v1/agent-safety-incidents',
    key,
    {},
    fetcher
  );
  return body.incidents ?? [];
}

export function openAgentSafetyIncident(
  key: string,
  incident: Omit<AgentSafetyIncident, 'incident_id' | 'status' | 'opened_at' | 'seq'> & {
    incident_id?: string;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<{ incident_id: string; seq: number }> {
  return governedJSON(
    '/v1/agent-safety-incidents',
    key,
    { method: 'POST', body: JSON.stringify(incident) },
    fetcher
  );
}

export function resolveAgentSafetyIncident(
  key: string,
  incidentID: string,
  resolution: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-safety-incidents/${encodeURIComponent(incidentID)}/resolve`,
    key,
    { method: 'POST', body: JSON.stringify({ resolution }) },
    fetcher
  );
}

export async function listAgentToolApprovals(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentToolApproval[]> {
  const body = await governedJSON<{ approvals: AgentToolApproval[] }>(
    '/v1/agent-tool-approvals',
    key,
    {},
    fetcher
  );
  return body.approvals ?? [];
}

export function decideAgentToolApproval(
  key: string,
  approvalID: string,
  decision: 'approved' | 'rejected',
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{
  approval_id: string;
  assist_id?: string;
  status: 'requested' | 'rejected';
  seq: number;
}> {
  return governedJSON(
    `/v1/agent-tool-approvals/${encodeURIComponent(approvalID)}/decision`,
    key,
    { method: 'POST', body: JSON.stringify({ decision, reason }) },
    fetcher
  );
}

export function getAgentGovernanceAnalytics(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentAnalyticsReport> {
  return governedJSON('/v1/agent-governance/analytics', key, {}, fetcher);
}

export async function listCaseAgentAssists(
  key: string,
  caseID: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentAssist[]> {
  const body = await governedJSON<{ assists: AgentAssist[] }>(
    `/v1/cases/${encodeURIComponent(caseID)}/agent-assists`,
    key,
    {},
    fetcher
  );
  return body.assists ?? [];
}

export function requestCaseAgentAssist(
  key: string,
  caseID: string,
  request: {
    kind: string;
    template_id: string;
    release: number;
    environment: Environment;
    evidence_ids: string[];
  },
  idempotencyKey: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{
  assist_id: string;
  status: AgentAssist['status'];
  approval_id?: string;
  result?: AgentAssist['result'];
  seq?: number;
}> {
  return governedJSON(
    `/v1/cases/${encodeURIComponent(caseID)}/agent-assists`,
    key,
    {
      method: 'POST',
      headers: { ...jsonHeaders(key), 'Idempotency-Key': idempotencyKey },
      body: JSON.stringify(request)
    },
    fetcher
  );
}

export function recordAgentAssistAction(
  key: string,
  assistID: string,
  action: {
    action: 'accepted' | 'edited' | 'rejected' | 'escalated';
    final?: Record<string, unknown>;
    reason?: string;
    time_saved_ms?: number;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<{ seq: number }> {
  return governedJSON(
    `/v1/agent-assists/${encodeURIComponent(assistID)}/reviewer-action`,
    key,
    { method: 'POST', body: JSON.stringify({ assist_id: assistID, ...action }) },
    fetcher
  );
}

export function retryAgentAssist(
  key: string,
  assistID: string,
  reason: string,
  acknowledgeAtLeastOnce: boolean,
  fetcher: typeof fetch = recordingFetch
): Promise<{ event_id: string; seq: number }> {
  return governedJSON(
    `/v1/agent-assists/${encodeURIComponent(assistID)}/retry`,
    key,
    {
      method: 'POST',
      body: JSON.stringify({
        reason,
        acknowledge_at_least_once: acknowledgeAtLeastOnce
      })
    },
    fetcher
  );
}

export function cancelAgentAssist(
  key: string,
  assistID: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ event_id: string; seq: number }> {
  return governedJSON(
    `/v1/agent-assists/${encodeURIComponent(assistID)}/cancel`,
    key,
    { method: 'POST', body: JSON.stringify({ reason }) },
    fetcher
  );
}

export async function runAgent(
  key: string,
  name: string,
  prompt: string,
  version = 0, // 0 = latest; pin a published version
  fetcher: typeof fetch = recordingFetch
): Promise<RunResult> {
  const res = await fetcher(`/v1/agents/${name}/run`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ prompt, version: version || undefined })
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/agents/${name}/run`);
  }
  return (await res.json()) as RunResult;
}

export interface AsyncAgentRunOptions {
  version?: number;
  timeoutMs?: number;
  maxAttempts?: number;
  idempotencyKey?: string;
  businessReference?: string;
  correlationId?: string;
}

export async function startAgentRun(
  key: string,
  name: string,
  prompt: string,
  options: AsyncAgentRunOptions = {},
  fetcher: typeof fetch = recordingFetch
): Promise<RunResult> {
  const headers = jsonHeaders(key);
  if (options.idempotencyKey) headers['Idempotency-Key'] = options.idempotencyKey;
  if (options.correlationId) headers['X-Correlation-ID'] = options.correlationId;
  const res = await fetcher(`/v1/agents/${name}/run`, {
    method: 'POST',
    headers,
    body: JSON.stringify({
      prompt,
      async: true,
      version: options.version || undefined,
      timeout_ms: options.timeoutMs || undefined,
      max_attempts: options.maxAttempts || undefined,
      business_reference: options.businessReference || undefined,
      correlation_id: options.correlationId || undefined
    })
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/agents/${name}/run`);
  }
  return (await res.json()) as RunResult;
}

export async function cancelAgentRun(
  key: string,
  runID: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ status: 'cancelling'; seq: number }> {
  const res = await fetcher(`/v1/agent-runs/${runID}/cancel`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: '{}'
  });
  if (!res.ok) return errorOrStatus(res, `POST /v1/agent-runs/${runID}/cancel`);
  return (await res.json()) as { status: 'cancelling'; seq: number };
}

export async function retryAgentRun(
  key: string,
  runID: string,
  reason: string,
  acknowledgeAtLeastOnce = false,
  fetcher: typeof fetch = recordingFetch
): Promise<{ status: 'retrying'; seq: number }> {
  const res = await fetcher(`/v1/agent-runs/${runID}/retry`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({
      reason,
      acknowledge_at_least_once: acknowledgeAtLeastOnce || undefined
    })
  });
  if (!res.ok) return errorOrStatus(res, `POST /v1/agent-runs/${runID}/retry`);
  return (await res.json()) as { status: 'retrying'; seq: number };
}

export interface AgentVersion {
  version: number;
  etag: string;
  provider?: string;
  model?: string;
  system?: string;
  schema?: unknown;
  tools?: string[];
  published_at: string;
  published_by: string;
}

// listAgentVersions returns an agent's immutable config history (newest first).
export async function listAgentVersions(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentVersion[]> {
  const res = await fetcher(`/v1/agents/${name}/versions`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/agents/${name}/versions`);
  }
  return ((await res.json()) as { versions: AgentVersion[] }).versions ?? [];
}

// What releasing a draft version into agent governance recorded.
export interface DraftReleased {
  template_id: string;
  template_registered: boolean;
  release: number;
  spec_hash: string;
  suite_id?: string;
  suite_version?: number;
  cases: number;
}

// Releases one version of a registry draft: the backend carries the version's
// own configuration and the cases kept beside it; terms state the rest.
export async function releaseAgentDraft(
  key: string,
  name: string,
  terms: Record<string, unknown> & { version: number },
  fetcher: typeof fetch = recordingFetch
): Promise<DraftReleased> {
  const path = `/v1/agents/${encodeURIComponent(name)}/release`;
  const res = await fetcher(path, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(terms)
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST ${path}`);
  }
  return (await res.json()) as DraftReleased;
}

export type EvalMode = 'contains' | 'equals' | 'json_subset';

export interface EvalCase {
  name: string;
  prompt: string;
  mode?: EvalMode;
  expect?: string;
  expect_json?: unknown;
}

export interface EvalResult {
  name: string;
  passed: boolean;
  status: string;
  output?: string;
  detail?: string;
}

export interface EvalReport {
  total: number;
  passed: number;
  failed: number;
  version: number;
  results: EvalResult[];
}

export async function getAgentEvals(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EvalCase[]> {
  const res = await fetcher(`/v1/agents/${name}/evals`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/agents/${name}/evals`);
  }
  return ((await res.json()) as { cases: EvalCase[] }).cases ?? [];
}

export async function setAgentEvals(
  key: string,
  name: string,
  cases: EvalCase[],
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/agents/${name}/evals`, {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify({ cases })
  });
  if (!res.ok) {
    return errorOrStatus(res, `PUT /v1/agents/${name}/evals`);
  }
}

export async function runAgentEval(
  key: string,
  name: string,
  version = 0,
  fetcher: typeof fetch = recordingFetch
): Promise<EvalReport> {
  const res = await fetcher(`/v1/agents/${name}/evals/run`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ version: version || undefined })
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/agents/${name}/evals/run`);
  }
  return (await res.json()) as EvalReport;
}

// --- Model risk management (SR 11-7) report ---

export async function listAgentRuns(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<AgentRun[]> {
  const res = await fetcher(`/v1/agents/${name}/runs`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/agents/${name}/runs`);
  }
  return ((await res.json()) as { runs: AgentRun[] }).runs ?? [];
}

export async function getRunSummary(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<RunSummary> {
  const res = await fetcher('/v1/agent-runs/summary', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/agent-runs/summary');
  }
  return (await res.json()) as RunSummary;
}

export async function escalateRun(
  key: string,
  name: string,
  runID: string,
  body: { company_name: string; case_type: string; sla_days: number },
  fetcher: typeof fetch = recordingFetch
): Promise<{ case_id: string; event_id: string; seq: number }> {
  const res = await fetcher(`/v1/agents/${name}/runs/${runID}/escalate`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/agents/${name}/runs/${runID}/escalate`);
  }
  return (await res.json()) as { case_id: string; event_id: string; seq: number };
}
