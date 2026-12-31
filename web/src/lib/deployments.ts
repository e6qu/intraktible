// SPDX-License-Identifier: AGPL-3.0-or-later
import type { DeploymentView } from '#lib/api';

export interface LegacySplit {
  environment: string;
  version: number;
  challenger: number;
  pct: number;
}

// legacySplits lists the environments whose live deployment still sends a share of
// decisions to a second version. A deployment no longer takes a split, so one of
// these was made before that changed and serves until the environment is next
// deployed.
export function legacySplits(
  deployments: Record<string, DeploymentView> | undefined
): LegacySplit[] {
  return Object.entries(deployments ?? {})
    .filter(([, d]) => (d.challenger_version ?? 0) > 0)
    .map(([environment, d]) => ({
      environment,
      version: d.version,
      challenger: d.challenger_version ?? 0,
      pct: d.challenger_pct ?? 0
    }));
}
