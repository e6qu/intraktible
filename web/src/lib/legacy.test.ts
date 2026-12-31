// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, expect, it } from 'vitest';
import type { LegacyDependency } from '#lib/api';
import { legacyGroups, legacyNext, legacySubject, legacyWhere } from '#lib/legacy';

const text = { keeps: 'k', stops: 's', step: 't' };
const split: LegacyDependency = {
  kind: 'deployment_split',
  flow_id: 'f1',
  flow_name: 'Offers',
  environment: 'staging',
  version: 1,
  challenger_version: 2,
  challenger_pct: 25,
  ...text
};
const agent: LegacyDependency = {
  kind: 'registry_agent',
  flow_id: 'f 2',
  flow_name: 'Screening',
  environment: 'production',
  version: 3,
  serving: 'experiment_arm',
  node_id: 'explain',
  agent: 'fraud explainer',
  ...text
};
const approved: LegacyDependency = {
  kind: 'model_without_lineage',
  model: 'risk',
  model_version: 4,
  ...text
};
const pending: LegacyDependency = { ...approved, model: 'churn', pending: true };

describe('what still runs on a retired path', () => {
  it('is grouped by path in a fixed order, leaving out a path nothing depends on', () => {
    const groups = legacyGroups([approved, agent, pending]);
    expect(groups.map((g) => g.kind)).toEqual(['registry_agent', 'model_without_lineage']);
    expect(groups[1].items.map((i) => i.model)).toEqual(['risk', 'churn']);
    expect(legacyGroups([])).toEqual([]);
  });

  it('names each subject and the page it lives on', () => {
    expect(legacySubject(split)).toEqual({ label: 'Offers v1', href: '/engine/f1' });
    expect(legacySubject(agent)).toEqual({ label: 'Screening v3', href: '/engine/f%202' });
    expect(legacySubject(approved)).toEqual({ label: 'risk v4', href: '/models?governance=risk' });
  });

  it('says where each entry is serving', () => {
    expect(legacyWhere(split)).toBe('staging · 25% to v2');
    expect(legacyWhere(agent)).toBe(
      'production · experiment arm · node explain runs fraud explainer'
    );
    expect(legacyWhere({ ...agent, serving: 'shadow' })).toContain('· shadow ·');
    expect(legacyWhere(approved)).toBe('approved');
    expect(legacyWhere(pending)).toBe('approval requested');
  });

  it('leads to the page where the step starts', () => {
    expect(legacyNext(split).href).toBe('/experiments');
    expect(legacyNext(agent)).toEqual({
      label: 'Release fraud explainer',
      href: '/agents/fraud%20explainer'
    });
    expect(legacyNext(approved).href).toBe('/modeling');
  });
});
