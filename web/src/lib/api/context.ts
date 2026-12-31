// SPDX-License-Identifier: AGPL-3.0-or-later

// The context layer: connectors, entities, events, and features.

import type { Aggregation } from '../enums.generated';
import { authHeaders, errorOrStatus, type EventAck, jsonHeaders, recordingFetch } from './core';

export interface Connector {
  name: string;
  type: string;
  config?: unknown;
  updated_at: string;
}

export interface ConnectorTemplate {
  id: string;
  name: string;
  category: string;
  type: string;
  description: string;
  config: unknown;
}

export async function listConnectorCatalog(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ConnectorTemplate[]> {
  const res = await fetcher('/v1/context/connectors/catalog', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET connector catalog');
  }
  return ((await res.json()) as { templates: ConnectorTemplate[] }).templates ?? [];
}

export interface Feature {
  name: string;
  entity_type: string;
  event_name: string;
  aggregation: Aggregation;
  field?: string;
  window_hours: number;
  version: number;
  updated_at: string;
}

export interface Entity {
  entity_type: string;
  entity_id: string;
  attributes: Record<string, unknown>;
  schema_version?: number;
  schema_hash?: string;
  event_count: number;
  first_seen: string;
  updated_at: string;
}

export async function recordEntity(
  key: string,
  body: {
    entity_type: string;
    entity_id: string;
    schema_version?: number;
    attributes?: Record<string, unknown>;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  const res = await fetcher('/v1/context/entities', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/context/entities');
  }
  return (await res.json()) as EventAck;
}

export interface EntityEvent {
  entity_type: string;
  entity_id: string;
  event_name: string;
  event_id: string;
  supersedes_event_id?: string;
  status: 'active' | 'superseded' | 'retracted';
  data?: Record<string, unknown>;
  seq: number;
  occurred_at: string;
  received_at: string;
  recorded_at: string;
  superseded_at?: string;
  retracted_at?: string;
  schema_version?: number;
  schema_hash?: string;
}

export async function recordEntityEvent(
  key: string,
  body: {
    entity_type: string;
    entity_id: string;
    event_name: string;
    event_id?: string;
    supersedes_event_id?: string;
    schema_version?: number;
    data?: Record<string, unknown>;
    occurred_at?: string;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck & { source_event_id: string }> {
  const res = await fetcher('/v1/context/events', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/context/events');
  }
  return (await res.json()) as EventAck & { source_event_id: string };
}

export interface FeatureValue {
  name: string;
  value: number;
  version: number;
  event_count: number; // events that fed the value (lineage)
  cached?: boolean; // served from the materialized cache
}

export async function listConnectors(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Connector[]> {
  const res = await fetcher('/v1/context/connectors', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/context/connectors');
  }
  return ((await res.json()) as { connectors: Connector[] }).connectors ?? [];
}

export async function defineConnector(
  key: string,
  body: { name: string; type: string; config?: unknown },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/context/connectors', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/context/connectors');
  }
}

export interface ConnectorFetch {
  fetch_id: string;
  connector: string;
  params?: unknown;
  response: unknown;
  seq: number;
  at: string;
}

// fetchConnector fetches through the governed path and records the response,
// exactly as a Connect node does before deterministic flow execution. The name
// is a provider, served from its binding in the environment, or a bare
// connector, which serves the sandbox only.
export async function fetchConnector(
  key: string,
  name: string,
  params: unknown,
  environment: 'sandbox' | 'staging' | 'production' = 'sandbox',
  fetcher: typeof fetch = recordingFetch
): Promise<{ fetch_id: string; response: unknown; event_id: string; seq: number }> {
  const res = await fetcher(`/v1/context/connectors/${encodeURIComponent(name)}/fetch`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ environment, params })
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST connector ${name} fetch`);
  }
  return (await res.json()) as {
    fetch_id: string;
    response: unknown;
    event_id: string;
    seq: number;
  };
}

export async function listConnectorFetches(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ConnectorFetch[]> {
  const res = await fetcher(`/v1/context/connectors/${encodeURIComponent(name)}/fetches`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, `GET connector ${name} fetches`);
  }
  return ((await res.json()) as { fetches: ConnectorFetch[] }).fetches ?? [];
}

export async function listFeatures(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Feature[]> {
  const res = await fetcher('/v1/context/features', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/context/features');
  }
  return ((await res.json()) as { features: Feature[] }).features ?? [];
}

export async function defineFeature(
  key: string,
  body: {
    name: string;
    entity_type: string;
    event_name: string;
    aggregation: string;
    field?: string;
    window_hours: number;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/context/features', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/context/features');
  }
}

export async function listEntities(
  key: string,
  type = '',
  fetcher: typeof fetch = recordingFetch
): Promise<Entity[]> {
  const qs = type ? `?type=${encodeURIComponent(type)}` : '';
  const res = await fetcher(`/v1/context/entities${qs}`, { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/context/entities');
  }
  return ((await res.json()) as { entities: Entity[] }).entities ?? [];
}

export async function getEntity(
  key: string,
  type: string,
  id: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Entity> {
  const res = await fetcher(
    `/v1/context/entities/${encodeURIComponent(type)}/${encodeURIComponent(id)}`,
    { headers: authHeaders(key) }
  );
  if (!res.ok) {
    return errorOrStatus(res, 'GET entity');
  }
  return (await res.json()) as Entity;
}

export async function listEntityEvents(
  key: string,
  type: string,
  id: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EntityEvent[]> {
  const res = await fetcher(
    `/v1/context/entities/${encodeURIComponent(type)}/${encodeURIComponent(id)}/events`,
    { headers: authHeaders(key) }
  );
  if (!res.ok) {
    return errorOrStatus(res, 'GET entity events');
  }
  return ((await res.json()) as { events: EntityEvent[] }).events ?? [];
}

export async function getEntityFeatures(
  key: string,
  type: string,
  id: string,
  fetcher: typeof fetch = recordingFetch,
  asOf = '',
  knowledgeAt = ''
): Promise<FeatureValue[]> {
  const query = new URLSearchParams();
  if (asOf) query.set('as_of', asOf);
  if (knowledgeAt) query.set('knowledge_at', knowledgeAt);
  const suffix = query.size > 0 ? `?${query.toString()}` : '';
  const res = await fetcher(
    `/v1/context/entities/${encodeURIComponent(type)}/${encodeURIComponent(id)}/features${suffix}`,
    { headers: authHeaders(key) }
  );
  if (!res.ok) {
    return errorOrStatus(res, 'GET entity features');
  }
  return ((await res.json()) as { features: FeatureValue[] }).features ?? [];
}

export async function getContextEvent(
  key: string,
  eventId: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EntityEvent> {
  const res = await fetcher(`/v1/context/events/${encodeURIComponent(eventId)}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) return errorOrStatus(res, 'GET context event');
  return (await res.json()) as EntityEvent;
}

export async function retractContextEvent(
  key: string,
  eventId: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  const res = await fetcher(`/v1/context/events/${encodeURIComponent(eventId)}/retract`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ reason })
  });
  if (!res.ok) return errorOrStatus(res, 'POST retract context event');
  return (await res.json()) as EventAck;
}
