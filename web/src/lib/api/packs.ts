// SPDX-License-Identifier: AGPL-3.0-or-later

// Solution packs.

import { type EventAck, modelingJSON, recordingFetch } from './core';

export interface PackFlowSummary {
  slug: string;
  name: string;
  node_types: string[];
}

// PackCatalogEntry is one first-party pack the server ships.
export interface PackCatalogEntry {
  name: string;
  version: number;
  title: string;
  description: string;
  flows: PackFlowSummary[];
}

export interface PackPublisher {
  publisher: string;
  fingerprint: string; // SHA-256 of the publisher's public key, hex
}

export interface PackVersion {
  version: number;
  title: string;
  description: string;
  origin: 'builtin' | 'published';
  publisher?: string;
  digest: string;
  flows: PackFlowSummary[];
  dependencies?: { name: string; version: number }[];
  upgrade_from?: number[];
  defined_by: string;
  defined_at: string;
}

// PackChange is what applying a pack version did for one flow: the draft and
// changeset it opened, or nothing when the published flow already matched.
export interface PackChange {
  slug: string;
  flow_id: string;
  action: 'proposed' | 'unchanged';
  created_flow?: boolean;
  draft_id?: string;
  changeset_id?: string;
  base_version: number;
  // Where the changeset stands now (listing only).
  changeset_state?: string;
  published_version?: number;
}

export interface PackTransition {
  kind: 'installed' | 'upgraded' | 'rolled_back' | 'retired';
  from_version?: number;
  to_version?: number;
  reason?: string;
  by: string;
  at: string;
}

export interface PackStatus {
  name: string;
  versions: PackVersion[];
  installed: number; // 0 = not installed
  changes: PackChange[];
  history: PackTransition[];
  updated_at: string;
}

// PackDifference is one semantic difference between two flow graphs.
export interface PackDifference {
  kind: string;
  object: string;
  before?: unknown;
  after?: unknown;
}

export interface PackFlowPlan {
  slug: string;
  name: string;
  flow_id?: string;
  exists: boolean;
  base_version: number;
  action: 'proposed' | 'unchanged';
  proposed: PackDifference[];
  // How the published flow differs from what the installed version shipped.
  drift: PackDifference[];
}

export interface PackPlan {
  name: string;
  version: number;
  installed_version: number;
  flows: PackFlowPlan[];
  dropped: string[];
}

export interface PackApplied {
  event_id: string;
  seq: number;
  changes: PackChange[];
}

export function listPackCatalog(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<PackCatalogEntry[]> {
  return modelingJSON<{ packs: PackCatalogEntry[] }>(
    key,
    '/v1/pack-catalog',
    'GET',
    undefined,
    fetcher
  ).then((result) => result.packs ?? []);
}

export function listPackPublishers(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<PackPublisher[]> {
  return modelingJSON<{ publishers: PackPublisher[] }>(
    key,
    '/v1/pack-publishers',
    'GET',
    undefined,
    fetcher
  ).then((result) => result.publishers ?? []);
}

export function listPacks(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<PackStatus[]> {
  return modelingJSON<{ packs: PackStatus[] }>(key, '/v1/packs', 'GET', undefined, fetcher).then(
    (result) => result.packs ?? []
  );
}

// registerFirstPartyPack makes the first-party pack with the name installable
// in the workspace and returns its version.
export function registerFirstPartyPack(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ name: string; version: number }> {
  return modelingJSON(
    key,
    `/v1/packs/${encodeURIComponent(name)}/register`,
    'POST',
    undefined,
    fetcher
  );
}

// definePack registers a published pack from its signed document. The server
// refuses one that is not signed by a trusted publisher key.
export function definePack(
  key: string,
  signed: unknown,
  fetcher: typeof fetch = recordingFetch
): Promise<{ name: string; version: number }> {
  return modelingJSON(key, '/v1/packs', 'POST', signed, fetcher);
}

export function planPack(
  key: string,
  name: string,
  version: number,
  fetcher: typeof fetch = recordingFetch
): Promise<PackPlan> {
  return modelingJSON(
    key,
    `/v1/packs/${encodeURIComponent(name)}/versions/${version}/plan`,
    'GET',
    undefined,
    fetcher
  );
}

// applyPack installs, upgrades to, or rolls back to a registered version.
export function applyPack(
  key: string,
  name: string,
  action: 'install' | 'upgrade' | 'rollback',
  version: number,
  fetcher: typeof fetch = recordingFetch
): Promise<PackApplied> {
  return modelingJSON(
    key,
    `/v1/packs/${encodeURIComponent(name)}/${action}`,
    'POST',
    { version },
    fetcher
  );
}

export function retirePack(
  key: string,
  name: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  return modelingJSON(
    key,
    `/v1/packs/${encodeURIComponent(name)}/retire`,
    'POST',
    { reason },
    fetcher
  );
}
