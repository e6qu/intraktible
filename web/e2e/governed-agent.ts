// SPDX-License-Identifier: AGPL-3.0-or-later
import { expect, type APIRequestContext } from '@playwright/test';
import { actorKey } from './actor';

const KEY = 'dev-sandbox-key';

type Environment = 'sandbox' | 'staging' | 'production';

/** A governed agent template whose release 1 is reviewed and serving some environments. */
export interface GovernedAgent {
  templateID: string;
}

async function created(
  request: APIRequestContext,
  key: string,
  path: string,
  data?: unknown
): Promise<Record<string, unknown>> {
  const res = await request.post(path, { headers: { 'X-Api-Key': key }, data });
  expect(res.ok(), `${path}: ${await res.text()}`).toBeTruthy();
  return (await res.json()) as Record<string, unknown>;
}

// releaseGovernedAgent takes an agent the whole governed way so a flow's AI
// node can run it outside the sandbox: a template, a release, a suite that
// calls the release as a decision node does, a campaign the platform runs, a
// review by someone other than the author, and an active deployment in each
// named environment.
export async function releaseGovernedAgent(
  request: APIRequestContext,
  suffix: string,
  environments: Environment[]
): Promise<GovernedAgent> {
  const templateID = `node-agent-${suffix}`;
  const reviewer = `node-reviewer-${suffix}`;
  const reviewerKey = await actorKey(request, reviewer, 'approver');

  await created(request, KEY, '/v1/agent-templates', {
    template_id: templateID,
    slug: templateID,
    name: `Node agent ${suffix}`,
    task: 'Assess an application for the flow that calls it.'
  });
  await created(request, KEY, `/v1/agent-templates/${templateID}/releases`, {
    spec: {
      instructions: 'Assess the application in the decision record.',
      provider: 'stub',
      model: 'stub',
      input_schema: { type: 'object' },
      output_schema: { type: 'object' },
      tools: [],
      data_purposes: ['decision_support'],
      dependencies: [],
      budget: {
        max_prompt_tokens: 4000,
        max_completion_tokens: 400,
        max_tool_calls: 0,
        max_cost_usd: 0.05,
        input_cost_per_mtok: 5,
        output_cost_per_mtok: 25,
        pricing_source: 'e2e-contract',
        pricing_version: '1'
      },
      timeout_ms: 10000,
      max_attempts: 1,
      require_citations: false,
      require_human_gate: false,
      allow_remote_agent: false
    }
  });
  const suiteID = `node-contract-${suffix}`;
  await created(request, KEY, '/v1/agent-eval-suites', {
    suite_id: suiteID,
    name: `Node contract ${suffix}`,
    required: true,
    trials: 2,
    min_pass_rate: 1,
    max_variance: 0,
    cases: [
      {
        case_id: 'record',
        name: 'A decision record returns the output contract',
        trust: 'governed',
        purpose: 'decision_support',
        grader: 'json_subset',
        severity: 'required',
        input: { amount: 9000 },
        expect_json: {}
      }
    ]
  });
  const campaign = (await created(
    request,
    KEY,
    `/v1/agent-templates/${templateID}/releases/1/campaigns`,
    { suite_id: suiteID, suite_version: 1 }
  )) as { campaign: { campaign_id: string } };
  const campaignID = campaign.campaign.campaign_id;
  const review = (await created(
    request,
    KEY,
    `/v1/agent-templates/${templateID}/releases/1/review-request`,
    {
      campaign_ids: [campaignID],
      evidence_ids: [`evaluation:${campaignID}`],
      reviewers: [reviewer],
      expires_at: '2099-01-01T00:00:00Z'
    }
  )) as { request_id: string };
  await created(request, reviewerKey, `/v1/agent-templates/${templateID}/releases/1/review`, {
    request_id: review.request_id,
    decision: 'approve',
    reason: 'The decision-node case passed in every trial.'
  });

  for (const environment of environments) {
    const deploymentID = `${templateID}-${environment}`;
    await created(request, reviewerKey, '/v1/agent-deployments', {
      deployment_id: deploymentID,
      template_id: templateID,
      release: 1,
      environment,
      reason: 'Reviewed release for the flows that run this agent.'
    });
    await created(request, reviewerKey, `/v1/agent-deployments/${deploymentID}/activate`);
  }
  return { templateID };
}
