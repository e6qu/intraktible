// SPDX-License-Identifier: AGPL-3.0-or-later

// The tenancy control plane: organizations, workspaces, memberships, and SSO bindings.

import { type EventAck, modelingJSON, recordingFetch } from './core';

// A quota of 0 is no limit. Decisions are counted per UTC month; artifacts
// while they exist and are not archived.
export interface TenancyOrganizationConfig {
  max_workspaces?: number;
  max_decisions_per_month?: number;
  max_artifacts?: number;
}

export interface TenancyOrganization {
  key: string;
  display: string;
  status: 'active' | 'suspended' | 'deleted';
  reason?: string;
  config: TenancyOrganizationConfig;
  created_at: string;
  updated_at: string;
  deleted_at?: string;
}

export interface TenancyWorkspaceConfig {
  max_decisions_per_month?: number;
  max_artifacts?: number;
}

export interface TenancyWorkspace {
  org_key: string;
  key: string;
  display: string;
  status: 'active' | 'suspended' | 'deleted';
  reason?: string;
  config: TenancyWorkspaceConfig;
  created_at: string;
  updated_at: string;
  deleted_at?: string;
}

export type TenancyRole = 'viewer' | 'operator' | 'editor' | 'approver' | 'admin';

export interface TenancyMembership {
  org_key: string;
  workspace: string;
  actor: string;
  role: TenancyRole;
  status: 'active' | 'suspended' | 'removed';
  // "manual" for a membership an administrator granted, "sso:<provider>" for
  // one a sign-on granted.
  source: string;
  reason?: string;
  granted_by: string;
  granted_at: string;
  updated_at: string;
  revoked_at?: string;
}

// A sign-on binding sends one provider's users in an email domain to a
// workspace, with a default role.
export interface TenancySSOBinding {
  provider: string;
  domain: string;
  org_key: string;
  workspace: string;
  default_role: TenancyRole;
  created_by?: string;
  created_at?: string;
}

export interface TenancyMeter {
  used: number;
  limit: number; // 0 = no limit
}

export interface TenancyUsage {
  org_key: string;
  workspace?: string;
  decisions_per_month: TenancyMeter;
  artifacts: TenancyMeter;
  workspaces?: TenancyMeter;
  decisions_by_period: Record<string, number>;
  exhausted: Array<{
    quota: 'decisions_per_month' | 'artifacts';
    period: string;
    limit: number;
    used: number;
    at: string;
  }>;
}

export interface TenancyOrganizationUsage {
  period: string; // the UTC month reported, YYYY-MM
  organization: TenancyUsage;
  workspaces: TenancyUsage[];
}

export interface TenancyOrgCreated {
  event_id: string;
  seq: number;
  org_key: string;
  admin_key_id: string;
  admin_key_secret: string;
}

export function createOrganization(
  key: string,
  request: {
    key: string;
    display: string;
    config: TenancyOrganizationConfig;
    admin_actor: string;
    admin_name?: string;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<TenancyOrgCreated> {
  return modelingJSON(key, '/v1/platform/orgs', 'POST', request, fetcher);
}

export function listOrganizations(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<TenancyOrganization[]> {
  return modelingJSON<{ orgs: TenancyOrganization[] }>(
    key,
    '/v1/platform/orgs',
    'GET',
    undefined,
    fetcher
  ).then((result) => result.orgs ?? []);
}

export function getOrganization(
  key: string,
  org: string,
  fetcher: typeof fetch = recordingFetch
): Promise<TenancyOrganization> {
  return modelingJSON(
    key,
    `/v1/platform/orgs/${encodeURIComponent(org)}`,
    'GET',
    undefined,
    fetcher
  );
}

export function organizationAction(
  key: string,
  org: string,
  action: 'suspend' | 'resume' | 'delete',
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/platform/orgs/${encodeURIComponent(org)}/${action}`,
    'POST',
    action === 'resume' ? undefined : { reason },
    fetcher
  );
}

export function configureOrganization(
  key: string,
  org: string,
  config: TenancyOrganizationConfig,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/platform/orgs/${encodeURIComponent(org)}/configure`,
    'POST',
    { config },
    fetcher
  );
}

export function organizationUsage(
  key: string,
  org: string,
  fetcher: typeof fetch = recordingFetch
): Promise<TenancyOrganizationUsage> {
  return modelingJSON(key, `/v1/orgs/${encodeURIComponent(org)}/usage`, 'GET', undefined, fetcher);
}

export function workspaceUsage(
  key: string,
  org: string,
  workspace: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ period: string; workspace: TenancyUsage }> {
  return modelingJSON(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces/${encodeURIComponent(workspace)}/usage`,
    'GET',
    undefined,
    fetcher
  );
}

export function configureWorkspace(
  key: string,
  org: string,
  workspace: string,
  config: TenancyWorkspaceConfig,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces/${encodeURIComponent(workspace)}/configure`,
    'POST',
    { config },
    fetcher
  );
}

export function createWorkspace(
  key: string,
  org: string,
  request: { key: string; display: string; config: TenancyWorkspaceConfig },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces`,
    'POST',
    request,
    fetcher
  );
}

export function listWorkspaces(
  key: string,
  org: string,
  fetcher: typeof fetch = recordingFetch
): Promise<TenancyWorkspace[]> {
  return modelingJSON<{ workspaces: TenancyWorkspace[] }>(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces`,
    'GET',
    undefined,
    fetcher
  ).then((result) => result.workspaces ?? []);
}

export function workspaceAction(
  key: string,
  org: string,
  workspace: string,
  action: 'suspend' | 'resume' | 'delete',
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces/${encodeURIComponent(workspace)}/${action}`,
    'POST',
    action === 'resume' ? undefined : { reason },
    fetcher
  );
}

export function listMemberships(
  key: string,
  org: string,
  workspace: string,
  fetcher: typeof fetch = recordingFetch
): Promise<TenancyMembership[]> {
  return modelingJSON<{ memberships: TenancyMembership[] }>(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces/${encodeURIComponent(workspace)}/memberships`,
    'GET',
    undefined,
    fetcher
  ).then((result) => result.memberships ?? []);
}

export function grantMembership(
  key: string,
  org: string,
  workspace: string,
  actor: string,
  role: TenancyRole,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces/${encodeURIComponent(workspace)}/memberships`,
    'POST',
    { actor, role },
    fetcher
  );
}

export function revokeMembership(
  key: string,
  org: string,
  workspace: string,
  actor: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/orgs/${encodeURIComponent(org)}/workspaces/${encodeURIComponent(workspace)}/memberships/${encodeURIComponent(actor)}/revoke`,
    'POST',
    { reason },
    fetcher
  );
}

function membershipPath(org: string, workspace: string, actor: string, action: string): string {
  return `/v1/orgs/${encodeURIComponent(org)}/workspaces/${encodeURIComponent(workspace)}/memberships/${encodeURIComponent(actor)}/${action}`;
}

export function suspendMembership(
  key: string,
  org: string,
  workspace: string,
  actor: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    membershipPath(org, workspace, actor, 'suspend'),
    'POST',
    { reason },
    fetcher
  );
}

export function resumeMembership(
  key: string,
  org: string,
  workspace: string,
  actor: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    membershipPath(org, workspace, actor, 'resume'),
    'POST',
    undefined,
    fetcher
  );
}

export function changeMembershipRole(
  key: string,
  org: string,
  workspace: string,
  actor: string,
  role: TenancyRole,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    membershipPath(org, workspace, actor, 'role'),
    'POST',
    { role },
    fetcher
  );
}

export function listSSOBindings(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<TenancySSOBinding[]> {
  return modelingJSON<{ sso_bindings: TenancySSOBinding[] }>(
    key,
    '/v1/platform/sso-bindings',
    'GET',
    undefined,
    fetcher
  ).then((result) => result.sso_bindings ?? []);
}

export function createSSOBinding(
  key: string,
  binding: TenancySSOBinding,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(key, '/v1/platform/sso-bindings', 'POST', binding, fetcher);
}

export function removeSSOBinding(
  key: string,
  provider: string,
  domain: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    '/v1/platform/sso-bindings/remove',
    'POST',
    { provider, domain, reason },
    fetcher
  );
}

// ---------------------------------------------------------------------------
// Providers: the governance layer of connectors. A provider version binds one
// connector definition per environment and declares the contract its fetches
// run under; its lifecycle decides whether a fetch is served.
