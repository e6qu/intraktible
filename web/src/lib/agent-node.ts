// SPDX-License-Identifier: AGPL-3.0-or-later
//
// What a flow's AI node runs, and where it may run. A node names exactly one
// of two things: a governed agent template, whose reviewed release deployed in
// the decision's environment answers the node, or an agent in the drafting
// registry, which nothing reviews and which therefore serves the sandbox only.
// The backend enforces both when a version goes live and when a decision runs;
// these helpers show the same rules while the flow is being drawn.

import type { AgentDeployment, AgentVersion, Environment } from '#lib/api';

export const NODE_ENVIRONMENTS: Environment[] = ['sandbox', 'staging', 'production'];

export type AgentBinding =
  | { kind: 'template'; template: string }
  | { kind: 'agent'; agent: string; version: number }
  | { kind: 'none' };

// agentBinding reads what an AI node's config names. A config that names both
// is reported as the template, which is what the form then edits; the backend
// refuses to publish such a node.
export function agentBinding(config: Record<string, unknown>): AgentBinding {
  const template = typeof config.template === 'string' ? config.template.trim() : '';
  if (template) return { kind: 'template', template };
  const agent = typeof config.agent === 'string' ? config.agent.trim() : '';
  if (agent) {
    const version = typeof config.version === 'number' ? config.version : 0;
    return { kind: 'agent', agent, version };
  }
  return { kind: 'none' };
}

// bindingPatch is the config change that makes a node name a template or a
// registry agent, clearing whatever named the other. A version belongs to a
// named agent: until one is named, none is written.
export function bindingPatch(
  kind: 'template' | 'agent',
  name: string,
  version = 0
): Record<string, unknown> {
  if (kind === 'template') return { template: name, agent: undefined, version: undefined };
  return { agent: name, version: name ? version : undefined, template: undefined };
}

export interface TemplateServing {
  environment: Environment;
  release?: number;
  status: 'active' | 'scheduled' | 'paused' | 'none';
}

// templateServing says, per environment, which release of the template a
// decision there would run. Only an active deployment serves decisions.
export function templateServing(
  template: string,
  deployments: AgentDeployment[]
): TemplateServing[] {
  return NODE_ENVIRONMENTS.map((environment) => {
    const here = deployments.filter(
      (d) => d.template_id === template && d.environment === environment
    );
    const pick = (status: 'active' | 'scheduled' | 'paused') =>
      here.find((d) => d.status === status);
    const found = pick('active') ?? pick('scheduled') ?? pick('paused');
    if (!found) return { environment, status: 'none' as const };
    return {
      environment,
      release: found.release,
      status: found.status as 'active' | 'scheduled' | 'paused'
    };
  });
}

// effectReference names what an AI effect ran, for a decision's record.
export function effectReference(effect: {
  kind: string;
  reference: string;
  provider_version?: number;
  governed?: boolean;
}): string {
  if (effect.kind !== 'ai') return `${effect.kind} · ${effect.reference}`;
  if (effect.governed) {
    return `governed agent · ${effect.reference} · release ${effect.provider_version ?? '?'}`;
  }
  const version = effect.provider_version ? ` · v${effect.provider_version}` : '';
  return `registry agent · ${effect.reference}${version}`;
}

// draftReleaseTerms is the starting point for what an author states when
// releasing a draft version: everything the draft does not carry. Each of the
// draft's tools starts at the strictest approval mode, the output contract is
// asked for only when the draft has none, and suite terms appear only when
// there are cases to judge. The purposes are left for the author to name.
export function draftReleaseTerms(
  version: Pick<AgentVersion, 'schema' | 'tools'>,
  caseCount: number
): Record<string, unknown> {
  const terms: Record<string, unknown> = {
    input_schema: { type: 'object' },
    data_purposes: [''],
    tools: (version.tools ?? []).map((name) => ({
      name,
      mode: 'human_before_call',
      purpose: '',
      parameter_schema: { type: 'object' }
    })),
    budget: {
      max_prompt_tokens: 4000,
      max_completion_tokens: 800,
      max_tool_calls: (version.tools ?? []).length > 0 ? 4 : 0,
      max_cost_usd: 0.05,
      input_cost_per_mtok: 0,
      output_cost_per_mtok: 0,
      pricing_source: '',
      pricing_version: ''
    },
    timeout_ms: 30000,
    max_attempts: 2
  };
  if (!version.schema) terms.output_schema = { type: 'object' };
  if (caseCount > 0) {
    terms.suite = { purpose: '', required: true, trials: 3, min_pass_rate: 1, max_variance: 0 };
  }
  return terms;
}
