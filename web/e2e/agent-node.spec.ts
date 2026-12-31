// SPDX-License-Identifier: AGPL-3.0-or-later
import { expect, test } from '@playwright/test';
import { releaseGovernedAgent } from './governed-agent';

const KEY = 'dev-sandbox-key';
const headers = { 'X-Api-Key': KEY };
const unique = () => Math.random().toString(36).slice(2, 9);

const nodeGraph = (config: Record<string, unknown>) => ({
  nodes: [
    { id: 'in', type: 'input' },
    { id: 'assess', type: 'ai', config },
    { id: 'out', type: 'output' }
  ],
  edges: [
    { from: 'in', to: 'assess' },
    { from: 'assess', to: 'out' }
  ]
});

test.beforeEach(async ({ page }) => {
  const login = await page.context().request.post('/v1/login', { data: { api_key: KEY } });
  expect(login.ok()).toBeTruthy();
});

test('an AI node names a governed release or a sandbox-only draft', async ({ page, request }) => {
  const suffix = unique();
  const agent = await releaseGovernedAgent(request, suffix, ['staging']);
  const draft = `draft-${suffix}`;
  expect(
    (await request.post('/v1/agents', { headers, data: { name: draft, system: 'assess' } })).ok()
  ).toBeTruthy();
  const flow = await request.post('/v1/flows', {
    headers,
    data: { slug: `ai-node-${suffix}`, name: 'AI node' }
  });
  const { flow_id } = (await flow.json()) as { flow_id: string };

  await page.goto(`/engine/${flow_id}`);
  const nodeType = page.getByLabel('new node type');
  if (!(await nodeType.isVisible())) await page.getByTestId('toggle-panel').click();
  await nodeType.selectOption('ai');
  await page.getByRole('button', { name: 'Add', exact: true }).click();

  // A new AI node opens on the choice that can go live.
  await expect(page.getByLabel('a governed release')).toBeChecked();
  await page.getByLabel('agent template').fill(agent.templateID);
  await page.getByLabel('ai output').fill('assessment');
  const config = async () =>
    JSON.parse(await page.getByLabel('node config').inputValue()) as Record<string, unknown>;
  expect(await config()).toEqual({ template: agent.templateID, output: 'assessment' });
  // It says where a release serves decisions, and where none does.
  const status = page.getByTestId('agent-reference-status');
  await expect(status).toContainText('staging: release 1');
  await expect(status).toContainText('sandbox: not deployed');
  await expect(status).toContainText('production: not deployed');

  await page.getByLabel('agent template').fill('no-such-template');
  await expect(status).toContainText('No governed agent template has this id');

  // A registry draft replaces the template in the config and is sandbox-only.
  await page.getByLabel('a registry draft').check();
  await page.getByLabel('agent', { exact: true }).fill(draft);
  await page.getByLabel('agent version').fill('1');
  expect(await config()).toEqual({ agent: draft, version: 1, output: 'assessment' });
  await expect(status).toContainText('serves the sandbox only');

  // Back to a governed release: the draft's name and version leave the config.
  await page.getByLabel('a governed release').check();
  await page.getByLabel('agent template').fill(agent.templateID);
  expect(await config()).toEqual({ template: agent.templateID, output: 'assessment' });
});

test('a live decision names the release that answered, and the release counts the call', async ({
  page,
  request
}) => {
  const suffix = unique();
  const agent = await releaseGovernedAgent(request, suffix, ['staging']);
  const draft = `draft-${suffix}`;
  expect(
    (
      await request.post('/v1/agents', {
        headers,
        data: { name: draft, system: 'assess', schema: { type: 'object' } }
      })
    ).ok()
  ).toBeTruthy();
  const slug = `governed-node-${suffix}`;
  const flow = await request.post('/v1/flows', { headers, data: { slug, name: 'Governed node' } });
  const { flow_id } = (await flow.json()) as { flow_id: string };
  const publish = async (config: Record<string, unknown>) => {
    const res = await request.post(`/v1/flows/${flow_id}/versions`, {
      headers,
      data: { graph: nodeGraph(config) }
    });
    expect(res.ok(), await res.text()).toBeTruthy();
  };
  const deploy = (environment: string, version: number) =>
    request.post(`/v1/flows/${flow_id}/deployments`, { headers, data: { environment, version } });

  // The draft goes no further than the sandbox.
  await publish({ agent: draft, version: 1, output: 'assessment' });
  expect((await deploy('sandbox', 1)).ok()).toBeTruthy();
  const refused = await deploy('staging', 1);
  expect(refused.status()).toBe(400);
  expect(await refused.text()).toContain('drafting registry');

  // The governed release does, where it is deployed.
  await publish({ template: agent.templateID, output: 'assessment', prompt: 'Assess this.' });
  const live = await deploy('staging', 2);
  expect(live.ok(), await live.text()).toBeTruthy();
  const decided = await request.post(`/v1/flows/${slug}/staging/decide`, {
    headers,
    data: { data: { amount: 9000 } }
  });
  expect(decided.ok(), await decided.text()).toBeTruthy();
  const decision = (await decided.json()) as { decision_id: string; status: string };
  expect(decision.status).toBe('completed');

  await page.goto(`/decisions/${decision.decision_id}`);
  await expect(page.getByTestId('effect-evidence')).toContainText(
    `governed agent · ${agent.templateID} · release 1`
  );

  await page.goto(`/agents/governance/${agent.templateID}`);
  const staging = page.getByTestId('release-bindings').locator('li[data-environment="staging"]');
  await expect(staging).toContainText('active');
  const calls = staging.getByTestId('node-runs');
  await expect(calls).toContainText('1 decision call');
  await expect(calls).toContainText('0 failed');
  await calls.locator('summary').click();
  await expect(calls.locator('tbody tr')).toContainText('assess');
  await expect(calls.locator('tbody tr')).toContainText('completed');
  // The release can still be bound in the environments it does not serve yet.
  const environments = page.locator('article.release .deploy').getByLabel('Environment');
  await expect(environments.locator('option')).toHaveText(['sandbox', 'production']);
});

test('a draft and its cases are released into governance from the agent page', async ({
  page,
  request
}) => {
  const name = `release-${unique()}`;
  const draft = await request.post('/v1/agents', {
    headers,
    data: {
      name,
      provider: 'stub',
      model: 'stub',
      system: 'Assess the application.',
      schema: { type: 'object' }
    }
  });
  expect(draft.ok(), await draft.text()).toBeTruthy();
  const cases = await request.put(`/v1/agents/${name}/evals`, {
    headers,
    data: {
      cases: [{ name: 'Returns an object', prompt: 'assess', mode: 'json_subset', expect_json: {} }]
    }
  });
  expect(cases.ok(), await cases.text()).toBeTruthy();

  await page.goto(`/agents/${name}`);
  const form = page.getByTestId('release-draft');
  await expect(form).toContainText('its 1 case into the suite');
  // The form states only what the draft lacks: it has a schema, so no output
  // contract is asked for, and it has a case, so suite terms are.
  const terms = form.getByLabel('release terms');
  const stated = JSON.parse(await terms.inputValue()) as Record<string, unknown>;
  expect(stated).not.toHaveProperty('output_schema');
  expect(stated).toHaveProperty('suite');

  // Released as it stands, the blanks the author must fill are refused.
  await form.getByLabel('template task').fill('Assess an application for the flow that calls it.');
  await form.getByRole('button', { name: 'Release draft version' }).click();
  await expect(form.getByRole('alert')).toBeVisible();

  await terms.fill(
    JSON.stringify({
      ...stated,
      data_purposes: ['decision_support'],
      budget: {
        ...(stated.budget as Record<string, unknown>),
        input_cost_per_mtok: 5,
        output_cost_per_mtok: 25,
        pricing_source: 'e2e-contract',
        pricing_version: '1'
      },
      suite: {
        purpose: 'decision_support',
        required: true,
        trials: 2,
        min_pass_rate: 1,
        max_variance: 0
      }
    })
  );
  await form.getByRole('button', { name: 'Release draft version' }).click();
  const released = page.getByTestId('draft-released');
  await expect(released).toContainText('Release 1 of');
  await expect(released).toContainText(`${name}-draft-cases@1`);

  // The release is evaluated on the draft's own cases.
  await released.getByRole('link', { name }).click();
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
  const release = page.locator('article.release').filter({ hasText: 'Release 1' });
  await expect(release).toContainText('draft');
  await page.getByLabel('Evaluation suite').selectOption(`${name}-draft-cases@1`);
  await release.getByRole('button', { name: 'Run evaluation' }).click();
  await expect(release).toContainText('2/2 effective trials');
  await expect(release).toContainText('passing');
});
