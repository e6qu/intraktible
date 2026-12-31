// SPDX-License-Identifier: AGPL-3.0-or-later

// What a workspace still runs on a retired path.

import { authHeaders, errorOrStatus, recordingFetch } from './core';

// One thing that still runs on a retired path. The backend writes what keeps
// working, what will be refused, and the step that replaces it.
export interface LegacyDependency {
  kind: 'deployment_split' | 'registry_agent' | 'model_without_lineage';
  owner?: string;
  flow_id?: string;
  flow_name?: string;
  environment?: string;
  version?: number;
  serving?: 'live' | 'challenger' | 'shadow' | 'experiment_arm';
  challenger_version?: number;
  challenger_pct?: number;
  node_id?: string;
  agent?: string;
  agent_version?: number;
  experiment_id?: string;
  model?: string;
  model_version?: number;
  pending?: boolean;
  keeps: string;
  stops: string;
  step: string;
}

export async function listLegacyDependencies(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<LegacyDependency[]> {
  const res = await fetcher('/v1/legacy-dependencies', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/legacy-dependencies');
  }
  return ((await res.json()) as { items: LegacyDependency[] }).items ?? [];
}
