// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, expect, it } from 'vitest';
import type { AgentDeployment } from '#lib/api';
import {
  agentBinding,
  bindingPatch,
  draftReleaseTerms,
  effectReference,
  templateServing
} from '#lib/agent-node';

function deployment(
  template: string,
  environment: AgentDeployment['environment'],
  release: number,
  status: AgentDeployment['status']
): AgentDeployment {
  return {
    deployment_id: `${template}-${environment}-${release}`,
    template_id: template,
    release,
    environment,
    status,
    reason: 'rollout',
    requested_by: 'rhea',
    requested_at: '2026-07-01T00:00:00Z',
    seq: 1
  };
}

describe('what an AI node runs', () => {
  it('reads a template, a registry agent, or nothing from the config', () => {
    expect(agentBinding({ template: 'fraud-explainer', output: 'x' })).toEqual({
      kind: 'template',
      template: 'fraud-explainer'
    });
    expect(agentBinding({ agent: 'draft', version: 3 })).toEqual({
      kind: 'agent',
      agent: 'draft',
      version: 3
    });
    expect(agentBinding({ agent: 'draft' })).toEqual({ kind: 'agent', agent: 'draft', version: 0 });
    expect(agentBinding({ output: 'x' })).toEqual({ kind: 'none' });
  });

  it('switching what a node names clears the other name', () => {
    expect(bindingPatch('template', 'fraud-explainer')).toEqual({
      template: 'fraud-explainer',
      agent: undefined,
      version: undefined
    });
    expect(bindingPatch('agent', 'draft', 2)).toEqual({
      agent: 'draft',
      version: 2,
      template: undefined
    });
    // A version of nothing is not written.
    expect(bindingPatch('agent', '', 2)).toEqual({
      agent: '',
      version: undefined,
      template: undefined
    });
  });
});

describe('where a template serves decisions', () => {
  const deployments = [
    deployment('fraud-explainer', 'staging', 2, 'active'),
    deployment('fraud-explainer', 'production', 1, 'paused'),
    deployment('fraud-explainer', 'production', 2, 'scheduled'),
    deployment('other', 'sandbox', 9, 'active')
  ];
  const serving = templateServing('fraud-explainer', deployments);

  it('reports the release per environment, preferring the one that serves', () => {
    expect(serving).toEqual([
      { environment: 'sandbox', status: 'none' },
      { environment: 'staging', release: 2, status: 'active' },
      { environment: 'production', release: 2, status: 'scheduled' }
    ]);
  });
});

describe('what a decision records about an AI call', () => {
  it('names the governed release that ran', () => {
    expect(
      effectReference({
        kind: 'ai',
        reference: 'fraud-explainer',
        provider_version: 3,
        governed: true
      })
    ).toBe('governed agent · fraud-explainer · release 3');
  });
  it('names a registry agent and its pinned version', () => {
    expect(effectReference({ kind: 'ai', reference: 'draft', provider_version: 2 })).toBe(
      'registry agent · draft · v2'
    );
    expect(effectReference({ kind: 'ai', reference: 'draft' })).toBe('registry agent · draft');
  });
  it('leaves other effects as they were', () => {
    expect(effectReference({ kind: 'connect', reference: 'bureau' })).toBe('connect · bureau');
  });
});

describe('what an author states when releasing a draft', () => {
  it('asks for an output contract only when the draft has none', () => {
    expect(draftReleaseTerms({}, 0)).toHaveProperty('output_schema');
    expect(draftReleaseTerms({ schema: { type: 'object' } }, 0)).not.toHaveProperty(
      'output_schema'
    );
  });
  it('states suite terms only when there are cases to judge', () => {
    expect(draftReleaseTerms({}, 0)).not.toHaveProperty('suite');
    expect(draftReleaseTerms({}, 2).suite).toMatchObject({ required: true, trials: 3 });
  });
  it('starts every tool the draft names at the strictest approval mode', () => {
    const terms = draftReleaseTerms({ tools: ['bureau', 'ledger'] }, 0);
    expect(terms.tools).toEqual([
      {
        name: 'bureau',
        mode: 'human_before_call',
        purpose: '',
        parameter_schema: { type: 'object' }
      },
      {
        name: 'ledger',
        mode: 'human_before_call',
        purpose: '',
        parameter_schema: { type: 'object' }
      }
    ]);
    expect(draftReleaseTerms({}, 0).tools).toEqual([]);
  });
});
