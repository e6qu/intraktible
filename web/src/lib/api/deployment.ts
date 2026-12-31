// SPDX-License-Identifier: AGPL-3.0-or-later

// Delivery: deployments, schedules, grants, promotion, shadowing, and approvals.

import type { Environment } from '../enums.generated';
import { authHeaders, errorOrStatus, jsonHeaders, recordingFetch } from './core';
import type { PromotionStagePolicy } from './flows';

export interface DeployInput {
  environment: Environment;
  version: number;
}

// deployVersion pins a version live in an environment. The backend refuses a
// direct production deploy (use requestDeployment + approveDeployment for that).
export async function deployVersion(
  key: string,
  flowId: string,
  body: DeployInput,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/deployments`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST deployment');
  }
}

// rollbackDeploy reverts an environment to its previous live version (instant
// rollback — allowed for any environment, audited).
export async function rollbackDeploy(
  key: string,
  flowId: string,
  environment: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/deployments/rollback`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ environment })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST rollback');
  }
}

export interface ScheduledDeploy {
  schedule_id: string;
  flow_id: string;
  environment: string;
  version: number;
  at: string;
  until?: string;
  status: 'pending' | 'active' | 'reverted' | 'canceled';
  prior_version?: number;
  created_at: string;
}

// scheduleDeploy queues a deploy for `at` (RFC3339); `until` makes it time-boxed
// (auto-revert after the window).
export async function scheduleDeploy(
  key: string,
  flowId: string,
  body: { environment: string; version: number; at: string; until?: string },
  fetcher: typeof fetch = recordingFetch
): Promise<{ schedule_id: string }> {
  const res = await fetcher(`/v1/flows/${flowId}/deployments/schedule`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST schedule');
  }
  return (await res.json()) as { schedule_id: string };
}

export async function listSchedules(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ScheduledDeploy[]> {
  const res = await fetcher(`/v1/flows/${flowId}/deployments/schedules`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET schedules');
  }
  return ((await res.json()) as { schedules: ScheduledDeploy[] }).schedules ?? [];
}

export async function cancelSchedule(
  key: string,
  flowId: string,
  scheduleId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/deployments/schedules/${scheduleId}`, {
    method: 'DELETE',
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'DELETE schedule');
  }
}

export interface FlowGrant {
  grant_id: string;
  flow_id: string;
  actor: string;
  environment: string;
  created_by: string;
  created_at: string;
}

export async function listGrants(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<FlowGrant[]> {
  const res = await fetcher(`/v1/flows/${flowId}/grants`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET grants');
  }
  return ((await res.json()) as { grants: FlowGrant[] }).grants ?? [];
}

export async function addGrant(
  key: string,
  flowId: string,
  actor: string,
  environment: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ grant_id: string }> {
  const res = await fetcher(`/v1/flows/${flowId}/grants`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ actor, environment })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST grant');
  }
  return (await res.json()) as { grant_id: string };
}

export async function revokeGrant(
  key: string,
  flowId: string,
  grantId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/grants/${grantId}`, {
    method: 'DELETE',
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'DELETE grant');
  }
}

// promoteFlow ships the live version of `from` up to `to`. A non-production
// target deploys directly; production opens a maker-checker request (pending).
export async function promoteFlow(
  key: string,
  flowId: string,
  from: string,
  to: string,
  force = false,
  fetcher: typeof fetch = recordingFetch
): Promise<{ promoted: boolean; pending?: boolean; request_id?: string; version: number }> {
  const res = await fetcher(`/v1/flows/${flowId}/promote`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ from, to, force })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST promote');
  }
  return (await res.json()) as {
    promoted: boolean;
    pending?: boolean;
    request_id?: string;
    version: number;
  };
}

export async function setPromotionPolicy(
  key: string,
  flowId: string,
  policy: Record<string, Partial<PromotionStagePolicy>>,
  fetcher: typeof fetch = recordingFetch
): Promise<Record<string, PromotionStagePolicy>> {
  const res = await fetcher(`/v1/flows/${flowId}/promotion-policy`, {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify({ policy })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'PUT promotion policy');
  }
  return ((await res.json()) as { policy: Record<string, PromotionStagePolicy> }).policy;
}

export interface ShadowComparisonSample {
  decision_id: string;
  experiment_id?: string;
  experiment_cohort?: number;
  experiment_arm?: string;
  live_status: string;
  shadow_status?: string;
  live_disposition?: string;
  shadow_disposition?: string;
  live_code?: string;
  shadow_code?: string;
  live_reason?: string;
  shadow_reason?: string;
  changed_fields?: string[];
  error?: string;
}

export interface EnvShadow {
  environment: string;
  experiment_id?: string;
  experiment_cohort?: number;
  experiment_arm?: string;
  live_version: number;
  shadow_version: number;
  match_basis: 'output' | 'policy';
  policy_id?: string;
  policy_version?: number;
  total: number;
  matched: number;
  diverged: number;
  errored: number;
  sample_diverged?: string[];
  samples?: ShadowComparisonSample[];
}

export interface ShadowState {
  shadows: Record<string, number>;
  report: Record<string, EnvShadow>;
  cohorts: Record<string, EnvShadow>;
}

// getShadow returns the per-environment shadow assignments and the divergence
// report (how often a shadow version's outcome differs from the live decision).
export async function getShadow(
  key: string,
  flowId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ShadowState> {
  const res = await fetcher(`/v1/flows/${flowId}/shadow`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET shadow');
  }
  const body = (await res.json()) as Partial<ShadowState>;
  return { shadows: body.shadows ?? {}, report: body.report ?? {}, cohorts: body.cohorts ?? {} };
}

// setShadow assigns (version 0 clears) the shadow version for an environment.
export async function setShadow(
  key: string,
  flowId: string,
  environment: string,
  version: number,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/shadow`, {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify({ environment, version })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'PUT shadow');
  }
}

// requestDeployment proposes a deployment for review (maker side).
export async function requestDeployment(
  key: string,
  flowId: string,
  body: DeployInput & { at?: string; until?: string },
  fetcher: typeof fetch = recordingFetch
): Promise<{ request_id: string }> {
  const res = await fetcher(`/v1/flows/${flowId}/deployment-requests`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST deployment-request');
  }
  return (await res.json()) as { request_id: string };
}

// approveDeployment is the checker side: approving deploys it (four-eyes — the
// backend rejects a self-approval by the proposer).
export async function approveDeployment(
  key: string,
  flowId: string,
  reqId: string,
  reason = '',
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/deployment-requests/${reqId}/approve`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ reason })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'approve deployment');
  }
}

// rejectDeployment rejects a pending request, with an optional reason.
export async function rejectDeployment(
  key: string,
  flowId: string,
  reqId: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/flows/${flowId}/deployment-requests/${reqId}/reject`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ reason })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'reject deployment');
  }
}
