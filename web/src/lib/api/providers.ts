// SPDX-License-Identifier: AGPL-3.0-or-later

// Governed providers.

import { type EventAck, modelingJSON, recordingFetch } from './core';

export type ProviderEnvironment = 'sandbox' | 'staging' | 'production';

export const PROVIDER_ENVIRONMENTS: ProviderEnvironment[] = ['sandbox', 'staging', 'production'];

export type ProviderStage = 'deployed' | 'paused' | 'retired';

export interface ProviderConformance {
  // JSON Schema every response must satisfy.
  schema: unknown;
  idempotency_header?: string;
  max_retries?: number;
  timeout_seconds: number;
  circuit_breaker_failure_threshold?: number;
  cost_per_fetch_usd?: number;
}

export interface ProviderBinding {
  environment: ProviderEnvironment;
  connector: string;
  bound_by: string;
  bound_at: string;
}

// ProviderTestEvidence is one conformance test, produced by the platform.
export interface ProviderTestEvidence {
  environment: ProviderEnvironment;
  passed: boolean;
  connector: string;
  connector_revision: number;
  attempts: number;
  latency_ms: number;
  details: string;
  tested_by: string;
  tested_at: string;
}

export interface ProviderView {
  org: string;
  workspace: string;
  name: string;
  version: number;
  manifest: {
    name: string;
    version: number;
    connector_type: string;
    description: string;
    fixture: unknown;
    conformance: ProviderConformance;
    defined_by: string;
    defined_at: string;
  };
  bindings: Partial<Record<ProviderEnvironment, ProviderBinding>>;
  evidence: Partial<Record<ProviderEnvironment, ProviderTestEvidence>>;
  approved: boolean;
  approval?: { request_id: string; approved_by: string; reason: string; approved_at: string };
  deployments: Partial<Record<ProviderEnvironment, ProviderStage>>;
  updated_at: string;
}

// ProviderHealth is the fetch health of one reference in one environment,
// counted from every fetch asked of the platform. An ungoverned reference is a
// bare connector, which serves the sandbox only.
export interface ProviderHealth {
  org: string;
  workspace: string;
  name: string;
  governed: boolean;
  environment: ProviderEnvironment;
  fetches: number;
  served: number;
  failed: number;
  refused: number;
  failures?: Record<string, number>;
  latency_ms_total: number;
  latency_ms_max: number;
  cost_usd: number;
  last_success?: string;
  last_failure?: string;
  last_detail?: string;
}

export interface ProviderInstall {
  name: string;
  connector_type: string;
  description: string;
  fixture: unknown;
  conformance: ProviderConformance;
}

export function installProvider(
  key: string,
  request: ProviderInstall,
  fetcher: typeof fetch = recordingFetch
): Promise<{ event_id: string; seq: number; version: number }> {
  return modelingJSON(key, '/v1/providers', 'POST', request, fetcher);
}

export function listProviders(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ProviderView[]> {
  return modelingJSON<{ providers: ProviderView[] }>(
    key,
    '/v1/providers',
    'GET',
    undefined,
    fetcher
  ).then((result) => result.providers ?? []);
}

export function getProvider(
  key: string,
  name: string,
  version: number,
  fetcher: typeof fetch = recordingFetch
): Promise<ProviderView> {
  return modelingJSON(
    key,
    `/v1/providers/${encodeURIComponent(name)}/${version}`,
    'GET',
    undefined,
    fetcher
  );
}

// bindProvider names the connector definition a provider version serves an
// environment from.
export function bindProvider(
  key: string,
  name: string,
  version: number,
  environment: ProviderEnvironment,
  connector: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/providers/${encodeURIComponent(name)}/${version}/bind`,
    'POST',
    { environment, connector },
    fetcher
  );
}

// testProvider runs the conformance test in one environment. The platform
// fetches and judges; the request states no result, and the evidence that
// comes back says whether the test passed.
export function testProvider(
  key: string,
  name: string,
  version: number,
  environment: ProviderEnvironment,
  fetcher: typeof fetch = recordingFetch
): Promise<{ event_id: string; seq: number; evidence: ProviderTestEvidence }> {
  return modelingJSON(
    key,
    `/v1/providers/${encodeURIComponent(name)}/${version}/test`,
    'POST',
    { environment },
    fetcher
  );
}

export function providerAction(
  key: string,
  name: string,
  version: number,
  action: 'approve' | 'deploy' | 'pause' | 'resume' | 'retire',
  body: unknown,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/providers/${encodeURIComponent(name)}/${version}/${action}`,
    'POST',
    body,
    fetcher
  );
}

// upgradeProvider moves an environment to another version of the provider: a
// newer one, or an older one to roll back.
export function upgradeProvider(
  key: string,
  name: string,
  toVersion: number,
  environment: ProviderEnvironment,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/providers/${encodeURIComponent(name)}/upgrade`,
    'POST',
    { to_version: toVersion, environment },
    fetcher
  );
}

export function listProviderHealth(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<ProviderHealth[]> {
  return modelingJSON<{ health: ProviderHealth[] }>(
    key,
    '/v1/providers/health',
    'GET',
    undefined,
    fetcher
  ).then((result) => result.health ?? []);
}

// ---------------------------------------------------------------------------
// Solution packs. A pack is a versioned bundle of canonical flow sources. It
// is either first party (it ships in the server binary) or published (signed
// by a publisher whose key the operator trusts). Installing one publishes
// nothing: each flow becomes a draft with a changeset in review.
