// SPDX-License-Identifier: AGPL-3.0-or-later

// What every workspace has: the audit ledger, comments, notifications, privacy
// masking, and API keys.

import type { Role, Scope } from '../enums.generated';
import { authHeaders, errorOrStatus, jsonHeaders, recordingFetch } from './core';

export interface AuditEntry {
  seq: number;
  id: string;
  time: string;
  actor: string;
  stream: string;
  type: string;
  payload?: unknown;
}

export interface AuditFilter {
  stream?: string;
  actor?: string;
  type?: string;
  resource?: string;
  since?: string;
  until?: string;
  exclude_type?: string; // drop one event type (e.g. the node-evaluated noise)
  limit?: number;
  offset?: number;
}

export interface AuditPage {
  entries: AuditEntry[];
  total: number;
  limit: number;
  offset: number;
}

export function auditQuery(filter: AuditFilter): string {
  const q = new URLSearchParams();
  if (filter.stream) q.set('stream', filter.stream);
  if (filter.actor) q.set('actor', filter.actor);
  if (filter.type) q.set('type', filter.type);
  if (filter.resource) q.set('resource', filter.resource);
  if (filter.since) q.set('since', filter.since);
  if (filter.until) q.set('until', filter.until);
  if (filter.exclude_type) q.set('exclude_type', filter.exclude_type);
  if (filter.limit) q.set('limit', String(filter.limit));
  if (filter.offset) q.set('offset', String(filter.offset));
  const qs = q.toString();
  return qs ? '?' + qs : '';
}

export async function listAudit(
  key: string,
  filter: AuditFilter = {},
  fetcher: typeof fetch = recordingFetch
): Promise<AuditEntry[]> {
  return (await listAuditPage(key, filter, fetcher)).entries;
}

// listAuditPage is the filtered/paginated audit read backing the Audit UI.
export async function listAuditPage(
  key: string,
  filter: AuditFilter = {},
  fetcher: typeof fetch = recordingFetch
): Promise<AuditPage> {
  const res = await fetcher(`/v1/audit${auditQuery(filter)}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/audit');
  }
  const d = (await res.json()) as Partial<AuditPage>;
  return {
    entries: d.entries ?? [],
    total: d.total ?? d.entries?.length ?? 0,
    limit: d.limit ?? 0,
    offset: d.offset ?? 0
  };
}

// auditExportUrl is the CSV download URL for the current filter (the browser
// follows it with the session cookie, so no key is embedded).
export function auditExportUrl(filter: AuditFilter = {}): string {
  const q = auditQuery({ ...filter });
  return `/v1/audit${q ? q + '&' : '?'}format=csv`;
}

// The filtered audit log as CSV text — wrapped in a Blob download by the page.
export async function auditCsvText(
  key: string,
  filter: AuditFilter = {},
  fetcher: typeof fetch = recordingFetch
): Promise<string> {
  const res = await fetcher(auditExportUrl(filter), { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, `export audit csv failed`);
  }
  return res.text();
}

export interface Comment {
  comment_id: string;
  subject_type: string;
  subject_id: string;
  body: string;
  parent_id?: string;
  author: string;
  at: string;
  resolved: boolean;
  resolved_by?: string;
  resolved_at?: string;
}

export async function listComments(
  key: string,
  subjectType: string,
  subjectId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Comment[]> {
  const res = await fetcher(`/v1/comments/${subjectType}/${encodeURIComponent(subjectId)}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET comments');
  }
  return ((await res.json()) as { comments: Comment[] }).comments ?? [];
}

export async function postComment(
  key: string,
  subjectType: string,
  subjectId: string,
  body: string,
  parentId = '',
  fetcher: typeof fetch = recordingFetch
): Promise<{ comment_id: string }> {
  const res = await fetcher(`/v1/comments/${subjectType}/${encodeURIComponent(subjectId)}`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ body, parent_id: parentId || undefined })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST comment');
  }
  return (await res.json()) as { comment_id: string };
}

export async function setCommentResolved(
  key: string,
  subjectType: string,
  subjectId: string,
  commentId: string,
  resolved: boolean,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const action = resolved ? 'resolve' : 'reopen';
  const res = await fetcher(
    `/v1/comments/${subjectType}/${encodeURIComponent(subjectId)}/${encodeURIComponent(commentId)}/${action}`,
    {
      method: 'POST',
      headers: jsonHeaders(key),
      body: '{}'
    }
  );
  if (!res.ok) {
    return errorOrStatus(res, `POST comment ${action}`);
  }
}

export interface Notification {
  notification_id: string;
  recipient: string;
  kind: string;
  subject_type: string;
  subject_id: string;
  snippet: string;
  author: string;
  read: boolean;
  created_at: string;
}

export async function listNotifications(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Notification[]> {
  const res = await fetcher('/v1/notifications', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/notifications');
  }
  return ((await res.json()) as { notifications: Notification[] }).notifications ?? [];
}

export async function markNotificationRead(
  key: string,
  notificationId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/notifications/${encodeURIComponent(notificationId)}/read`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST notification read');
  }
}

export interface PrivacyConfig {
  fields: string[];
  updated_at?: string;
  updated_by?: string;
}

export async function getPrivacy(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<PrivacyConfig> {
  const res = await fetcher('/v1/privacy', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/privacy');
  }
  return (await res.json()) as PrivacyConfig;
}

export async function setPrivacy(
  key: string,
  fields: string[],
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/privacy', {
    method: 'PUT',
    headers: jsonHeaders(key),
    body: JSON.stringify({ fields })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'PUT /v1/privacy');
  }
}

export interface ManagedApiKey {
  id: string;
  name: string;
  identity: { org: string; workspace: string; actor: string };
  scope: Scope;
  role: Role;
  created_at: string;
  expires_at?: string;
  revoked_at?: string;
  rotated_at?: string;
  prev_hash_expires_at?: string;
}

export interface CreateApiKeyRequest {
  name: string;
  // The actor must hold a membership of the workspace at or above the role.
  actor: string;
  // A workspace of the caller's organization; omitted means the caller's own.
  workspace?: string;
  role: Role;
  scope?: Scope;
  expires_at?: string;
}

export async function listApiKeys(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ManagedApiKey[]> {
  const res = await fetcher('/v1/api-keys', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/api-keys');
  }
  return ((await res.json()) as { api_keys: ManagedApiKey[] }).api_keys ?? [];
}

// createApiKey returns the new token's metadata plus the generated secret, which
// the server reveals only once — the caller must surface it immediately.
export async function createApiKey(
  key: string,
  req: CreateApiKeyRequest,
  fetcher: typeof fetch = recordingFetch
): Promise<{ api_key: ManagedApiKey; secret: string }> {
  const res = await fetcher('/v1/api-keys', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(req)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/api-keys');
  }
  return (await res.json()) as { api_key: ManagedApiKey; secret: string };
}

// rotateApiKey mints a fresh secret for a token, returning it once. The prior
// secret keeps working for graceSeconds (0 = immediate) so it can be rolled out
// without downtime.
export async function rotateApiKey(
  key: string,
  id: string,
  graceSeconds = 0,
  fetcher: typeof fetch = recordingFetch
): Promise<{ api_key: ManagedApiKey; secret: string }> {
  const res = await fetcher(`/v1/api-keys/${encodeURIComponent(id)}/rotate`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ grace_seconds: graceSeconds })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST rotate api key');
  }
  return (await res.json()) as { api_key: ManagedApiKey; secret: string };
}

export async function revokeApiKey(
  key: string,
  id: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ManagedApiKey> {
  const res = await fetcher(`/v1/api-keys/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'DELETE /v1/api-keys');
  }
  return ((await res.json()) as { api_key: ManagedApiKey }).api_key;
}
