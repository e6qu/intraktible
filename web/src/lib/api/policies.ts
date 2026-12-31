// SPDX-License-Identifier: AGPL-3.0-or-later

// Policies and pre-approvals.

import type { Disposition, PreApprovalStatus } from '../enums.generated';
import { authHeaders, errorOrStatus, jsonHeaders, recordingFetch } from './core';

export interface PolicyRule {
  when: string;
  disposition: Disposition;
  code?: string;
  description?: string;
}

export interface PolicySpec {
  rules: PolicyRule[];
  default?: string;
}

export interface PolicyVersion {
  version: number;
  etag: string;
  spec: PolicySpec;
  published_at?: string;
  published_by?: string;
}

export interface Policy {
  policy_id: string;
  name: string;
  flow_slug: string;
  latest: number;
  versions: PolicyVersion[];
  approved_version: number;
  approved_by?: string;
  approved_at?: string;
  pending?: {
    request_id: string;
    version: number;
    requested_by: string;
    requested_at: string;
  };
  updated_at?: string;
}

export async function listPolicies(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Policy[]> {
  const res = await fetcher('/v1/policies', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/policies');
  }
  return ((await res.json()) as { policies: Policy[] }).policies ?? [];
}

export async function createPolicy(
  key: string,
  body: { name: string; flow_slug: string },
  fetcher: typeof fetch = recordingFetch
): Promise<{ policy_id: string }> {
  const res = await fetcher('/v1/policies', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/policies');
  }
  return (await res.json()) as { policy_id: string };
}

export async function publishPolicy(
  key: string,
  policyId: string,
  spec: PolicySpec,
  fetcher: typeof fetch = recordingFetch
): Promise<{ version: number; etag: string }> {
  const res = await fetcher(`/v1/policies/${policyId}/versions`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ spec })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST policy version');
  }
  return (await res.json()) as { version: number; etag: string };
}

export async function requestPolicyApproval(
  key: string,
  policyId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ request_id: string }> {
  const res = await fetcher(`/v1/policies/${encodeURIComponent(policyId)}/approval-request`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'request policy approval');
  }
  return (await res.json()) as { request_id: string };
}

export async function decidePolicyApproval(
  key: string,
  policyId: string,
  requestId: string,
  approve: boolean,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const action = approve ? 'approve' : 'reject';
  const res = await fetcher(`/v1/policies/${encodeURIComponent(policyId)}/${action}`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ request_id: requestId, reason })
  });
  if (!res.ok) {
    return errorOrStatus(res, `${action} policy`);
  }
}

export interface PolicyDistribution {
  approve: number;
  decline: number;
  refer: number;
  failed: number;
}

export interface PolicyBacktestReport {
  summary: {
    total: number;
    evaluated: PolicyDistribution;
    compare?: PolicyDistribution;
    flipped?: number;
  };
  flips?: { index: number; evaluated: string; compare: string }[];
}

// policyBacktest previews how a policy disposes a dataset (and how it shifts vs a
// compare version) without recording anything. `spec` is the unpublished draft.
export async function policyBacktest(
  key: string,
  policyId: string,
  body: {
    spec?: PolicySpec;
    compare_version?: number;
    flow_version?: number;
    dataset: Record<string, unknown>[];
  },
  fetcher: typeof fetch = recordingFetch
): Promise<PolicyBacktestReport> {
  const res = await fetcher(`/v1/policies/${policyId}/backtest`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST policy backtest');
  }
  return (await res.json()) as PolicyBacktestReport;
}

export interface PreApproval {
  preapproval_id: string;
  entity_type: string;
  entity_id: string;
  disposition: Disposition; // server narrows to approve|decline for a pre-approval
  terms?: Record<string, unknown>;
  policy_id?: string;
  policy_version?: number;
  flow_slug?: string;
  valid_until: string;
  status: PreApprovalStatus;
  revoked_reason?: string;
  honored_count: number;
  note?: string;
  granted_at: string;
  granted_by: string;
  updated_at: string;
}

export interface GrantPreApproval {
  entity_type: string;
  entity_id: string;
  disposition: Disposition;
  terms?: Record<string, unknown>;
  flow_slug?: string;
  valid_days: number;
  note?: string;
}

export async function listPreApprovals(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<PreApproval[]> {
  const res = await fetcher('/v1/preapprovals', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/preapprovals');
  }
  return ((await res.json()) as { preapprovals: PreApproval[] }).preapprovals ?? [];
}

export async function grantPreApproval(
  key: string,
  body: GrantPreApproval,
  fetcher: typeof fetch = recordingFetch
): Promise<{ preapproval_id: string }> {
  const res = await fetcher('/v1/preapprovals', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/preapprovals');
  }
  return (await res.json()) as { preapproval_id: string };
}

export async function revokePreApproval(
  key: string,
  entityType: string,
  entityId: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(
    `/v1/preapprovals/${encodeURIComponent(entityType)}/${encodeURIComponent(entityId)}/revoke`,
    {
      method: 'POST',
      headers: jsonHeaders(key),
      body: JSON.stringify({ reason })
    }
  );
  if (!res.ok) {
    return errorOrStatus(res, 'POST revoke pre-approval');
  }
}
