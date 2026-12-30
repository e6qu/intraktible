// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect, type APIRequestContext } from '@playwright/test';

const KEY = 'dev-sandbox-key';

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
});

// defineStatic defines a connector that answers with fixed data, so a provider's
// conformance test and its fetches run for real without leaving the machine.
async function defineStatic(request: APIRequestContext, name: string, data: unknown) {
  const res = await request.post('/v1/context/connectors', {
    headers: { 'X-Api-Key': KEY },
    data: { name, type: 'static', config: { data } }
  });
  expect(res.ok()).toBeTruthy();
}

// apiKey mints a key for another actor, so the four-eyes rule has two people.
async function apiKey(request: APIRequestContext, actor: string, role: string): Promise<string> {
  const res = await request.post('/v1/api-keys', {
    headers: { 'X-Api-Key': KEY },
    data: { name: actor, actor, role, scope: '*' }
  });
  expect(res.ok()).toBeTruthy();
  return ((await res.json()) as { secret: string }).secret;
}

async function install(request: APIRequestContext, key: string, name: string) {
  const res = await request.post('/v1/providers', {
    headers: { 'X-Api-Key': key },
    data: {
      name,
      connector_type: 'static',
      description: `Provider ${name}`,
      fixture: {},
      conformance: {
        schema: { type: 'object', required: ['score'], properties: { score: { type: 'number' } } },
        timeout_seconds: 5,
        cost_per_fetch_usd: 0.05
      }
    }
  });
  expect(res.ok()).toBeTruthy();
  expect(((await res.json()) as { version: number }).version).toBe(1);
}

async function fetchThrough(request: APIRequestContext, name: string, environment: string) {
  return request.post(`/v1/context/connectors/${name}/fetch`, {
    headers: { 'X-Api-Key': KEY },
    data: { environment, params: {} }
  });
}

test('a provider serves an environment only after bind, a passing test, an independent approval and a deploy', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `e2e-provider-${suffix}`;
  const sandboxDef = `e2e-sandbox-${suffix}`;
  const prodDef = `e2e-prod-${suffix}`;
  await defineStatic(request, sandboxDef, { score: 1 });
  await defineStatic(request, prodDef, { score: 2 });
  await install(request, KEY, name);
  const headers = { 'X-Api-Key': KEY };
  const base = `/v1/providers/${name}/1`;

  // Nothing serves before the lifecycle has run: the provider's name is governed
  // from the moment it is installed, in the sandbox too.
  expect((await fetchThrough(request, name, 'sandbox')).status()).toBe(409);

  for (const [environment, connector] of [
    ['sandbox', sandboxDef],
    ['production', prodDef]
  ]) {
    const bound = await request.post(`${base}/bind`, { headers, data: { environment, connector } });
    expect(bound.ok()).toBeTruthy();
  }
  // Deploy is refused before the conformance test and the approval.
  expect(
    (
      await request.post(`${base}/deploy`, { headers, data: { environment: 'production' } })
    ).status()
  ).toBe(400);

  // The test names an environment and states no result; a stated result is refused.
  const stated = await request.post(`${base}/test`, {
    headers,
    data: { environment: 'production', passed: true }
  });
  expect(stated.status()).toBe(400);
  for (const environment of ['sandbox', 'production']) {
    const tested = await request.post(`${base}/test`, { headers, data: { environment } });
    expect(tested.ok()).toBeTruthy();
    const { evidence } = (await tested.json()) as { evidence: { passed: boolean } };
    expect(evidence.passed).toBe(true);
  }

  // The installer cannot approve their own version; an independent approver can.
  const self = await request.post(`${base}/approve`, {
    headers,
    data: { request_id: `req-${suffix}`, reason: 'self approval must be refused' }
  });
  expect(self.ok()).toBeFalsy();
  const checker = await apiKey(request, `checker-${suffix}`, 'approver');
  const approved = await request.post(`${base}/approve`, {
    headers: { 'X-Api-Key': checker },
    data: { request_id: `req-${suffix}`, reason: 'independent review passed' }
  });
  expect(approved.ok()).toBeTruthy();
  for (const environment of ['sandbox', 'production']) {
    const deployed = await request.post(`${base}/deploy`, {
      headers: { 'X-Api-Key': checker },
      data: { environment }
    });
    expect(deployed.ok()).toBeTruthy();
  }

  // Each environment is served from its own definition, and staging, which was
  // never bound, is not served at all.
  const sandbox = await fetchThrough(request, name, 'sandbox');
  expect(((await sandbox.json()) as { response: unknown }).response).toEqual({ score: 1 });
  const production = await fetchThrough(request, name, 'production');
  expect(((await production.json()) as { response: unknown }).response).toEqual({ score: 2 });
  expect((await fetchThrough(request, name, 'staging')).status()).toBe(409);
  // The production definition cannot be reached from the sandbox by its own name.
  expect((await fetchThrough(request, prodDef, 'sandbox')).status()).toBe(409);

  await page.goto('/providers');
  await expect(page.getByRole('heading', { name: 'Providers' })).toBeVisible();
  const card = page
    .getByRole('region', { name: 'Provider versions' })
    .getByTestId('provider-card')
    .filter({ hasText: `${name} v1` });
  await expect(card).toBeVisible({ timeout: 15_000 });
  const productionRow = card.getByTestId('provider-env-production');
  await expect(productionRow).toContainText(prodDef);
  await expect(productionRow).toContainText('passed');
  await expect(productionRow.getByTestId('provider-stage')).toHaveText('deployed');
  await expect(card.getByTestId('provider-env-staging').getByTestId('provider-stage')).toHaveText(
    'not deployed'
  );

  // Health is counted from the fetches above: served and refused, with the cost
  // of the served ones.
  const health = page.getByRole('region', { name: 'Provider health' });
  const prodHealth = health
    .getByTestId('provider-health-row')
    .filter({ hasText: name })
    .filter({ hasText: 'production' });
  await expect(prodHealth).toContainText('$0.05');
  const stagingHealth = health
    .getByTestId('provider-health-row')
    .filter({ hasText: name })
    .filter({ hasText: 'staging' });
  await expect(stagingHealth).toContainText('not deployed 1');
});

// The page sends what the operator chooses and types, not a prepared body, and
// what it does takes effect: pausing from the page stops the provider serving.
test('the providers page drives the lifecycle, and a pause from it refuses the next fetch', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `e2e-typed-${suffix}`;
  const goodDef = `e2e-typed-good-${suffix}`;
  const wrongDef = `e2e-typed-wrong-${suffix}`;
  const reason = `Reviewed the bureau contract ${suffix}`;
  const pauseReason = `Upstream incident ${suffix}`;
  await defineStatic(request, goodDef, { score: 750 });
  // A definition whose response does not satisfy the provider's schema.
  await defineStatic(request, wrongDef, { score: 'high' });

  // The provider is installed by another actor, so the signed-in user is an
  // independent approver.
  const installer = await apiKey(request, `installer-${suffix}`, 'editor');
  await install(request, installer, name);

  await page.goto('/providers');
  const card = page
    .getByRole('region', { name: 'Provider versions' })
    .getByTestId('provider-card')
    .filter({ hasText: `${name} v1` });
  await expect(card).toBeVisible({ timeout: 15_000 });
  const staging = card.getByTestId('provider-env-staging');
  const production = card.getByTestId('provider-env-production');

  // Bind staging to the definition with the wrong shape: the test the backend
  // runs fails, and the page shows why.
  await staging.getByRole('button', { name: 'Bind' }).click();
  await card.getByLabel('Connector definition').selectOption(wrongDef);
  await card.getByRole('button', { name: 'Confirm bind' }).click();
  await expect(staging).toContainText(wrongDef);
  await staging.getByRole('button', { name: 'Test' }).click();
  await expect(staging).toContainText('failed');
  await expect(staging).toContainText('declared schema');
  // A failed test does not make the version approvable.
  await expect(card.getByRole('button', { name: 'Approve this version' })).toHaveCount(0);

  // Bind production to the good definition. The test request names the
  // environment and nothing else; the pass comes from the backend's own fetch.
  await production.getByRole('button', { name: 'Bind' }).click();
  await card.getByLabel('Connector definition').selectOption(goodDef);
  const bindRequest = page.waitForRequest((r) => r.url().endsWith(`/v1/providers/${name}/1/bind`));
  await card.getByRole('button', { name: 'Confirm bind' }).click();
  expect((await bindRequest).postDataJSON()).toEqual({
    environment: 'production',
    connector: goodDef
  });
  const testRequest = page.waitForRequest((r) => r.url().endsWith(`/v1/providers/${name}/1/test`));
  await production.getByRole('button', { name: 'Test' }).click();
  expect((await testRequest).postDataJSON()).toEqual({ environment: 'production' });
  await expect(production).toContainText('passed');

  // Approve: nothing is sent until a reason is typed, and the typed reason is recorded.
  await card.getByRole('button', { name: 'Approve this version' }).click();
  const confirmApprove = card.getByRole('button', { name: 'Confirm approve' });
  await expect(confirmApprove).toBeDisabled();
  await card.getByLabel('Reason').fill(reason);
  const approveRequest = page.waitForRequest((r) =>
    r.url().endsWith(`/v1/providers/${name}/1/approve`)
  );
  await confirmApprove.click();
  expect((await approveRequest).postDataJSON()).toMatchObject({ reason });
  await expect(card).toContainText('approved by');

  // Staging failed its test, so it offers no deploy; production does.
  await expect(staging.getByRole('button', { name: 'Deploy' })).toHaveCount(0);
  await production.getByRole('button', { name: 'Deploy' }).click();
  await expect(production.getByTestId('provider-stage')).toHaveText('deployed');
  expect((await fetchThrough(request, name, 'production')).ok()).toBeTruthy();

  // Pause from the page, with a typed reason, and the provider stops serving.
  await production.getByRole('button', { name: 'Pause' }).click();
  await card.getByLabel('Reason').fill(pauseReason);
  const pauseRequest = page.waitForRequest((r) =>
    r.url().endsWith(`/v1/providers/${name}/1/pause`)
  );
  await card.getByRole('button', { name: 'Confirm pause' }).click();
  expect((await pauseRequest).postDataJSON()).toEqual({
    environment: 'production',
    reason: pauseReason
  });
  await expect(production.getByTestId('provider-stage')).toHaveText('paused');
  const refused = await fetchThrough(request, name, 'production');
  expect(refused.status()).toBe(409);
  expect(((await refused.json()) as { error: string }).error).toContain('is paused in production');

  // Resume, and it serves again.
  await production.getByRole('button', { name: 'Resume' }).click();
  await expect(production.getByTestId('provider-stage')).toHaveText('deployed');
  expect((await fetchThrough(request, name, 'production')).ok()).toBeTruthy();

  await page.getByRole('button', { name: 'Reload' }).click();
  const health = page
    .getByRole('region', { name: 'Provider health' })
    .getByTestId('provider-health-row')
    .filter({ hasText: name });
  await expect(health).toContainText('paused 1');
});

test('an unbound connector is fetched in the sandbox and refused in production', async ({
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `e2e-unbound-${suffix}`;
  await defineStatic(request, name, { anything: true });
  expect((await fetchThrough(request, name, 'sandbox')).ok()).toBeTruthy();
  const refused = await fetchThrough(request, name, 'production');
  expect(refused.status()).toBe(409);
  expect(((await refused.json()) as { error: string }).error).toContain('serves the sandbox only');
  expect((await fetchThrough(request, `ghost-${suffix}`, 'sandbox')).status()).toBe(404);
});

// The flow editor says what a Connect node's reference is served from, by the
// same rules the backend applies when the node runs.
test('a Connect node shows what its reference is served from in each environment', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `e2e-ref-${suffix}`;
  const definition = `e2e-ref-def-${suffix}`;
  const bare = `e2e-ref-bare-${suffix}`;
  const headers = { 'X-Api-Key': KEY };
  await defineStatic(request, definition, { score: 5 });
  await defineStatic(request, bare, { score: 6 });
  await install(request, KEY, name);
  const base = `/v1/providers/${name}/1`;
  for (const [path, data] of [
    ['bind', { environment: 'production', connector: definition }],
    ['test', { environment: 'production' }]
  ] as const) {
    expect((await request.post(`${base}/${path}`, { headers, data })).ok()).toBeTruthy();
  }
  const checker = await apiKey(request, `ref-checker-${suffix}`, 'approver');
  for (const [path, data] of [
    ['approve', { request_id: `req-${suffix}`, reason: 'reviewed' }],
    ['deploy', { environment: 'production' }]
  ] as const) {
    const res = await request.post(`${base}/${path}`, { headers: { 'X-Api-Key': checker }, data });
    expect(res.ok()).toBeTruthy();
  }

  const created = await request.post('/v1/flows', {
    headers,
    data: { slug: `ref-${suffix}`, name: 'Reference' }
  });
  const { flow_id } = (await created.json()) as { flow_id: string };
  await request.post(`/v1/flows/${flow_id}/versions`, {
    headers,
    data: {
      graph: {
        nodes: [
          { id: 'in', type: 'input' },
          { id: 'bureau', type: 'connect', config: { connector: name, output: 'bureau' } },
          { id: 'out', type: 'output' }
        ],
        edges: [
          { from: 'in', to: 'bureau' },
          { from: 'bureau', to: 'out' }
        ]
      }
    }
  });

  await page.goto(`/engine/${flow_id}`);
  await expect(page.locator('.svelte-flow__node')).toHaveCount(3);
  await page.locator('.svelte-flow__node', { hasText: 'bureau' }).click();
  const inspector = page.getByTestId('node-inspector');
  const status = inspector.getByTestId('connect-reference-status');
  await expect(status).toContainText('production: v1 deployed');
  await expect(status).toContainText('sandbox: not deployed');

  await inspector.getByLabel('connector').fill(definition);
  await expect(status).toContainText(`bound by the provider ${name}`);
  await inspector.getByLabel('connector').fill(bare);
  await expect(status).toContainText('served in the sandbox only');
  await inspector.getByLabel('connector').fill(`ghost-${suffix}`);
  await expect(status).toContainText('No provider or connector has this name');
  await expect
    .poll(() => inspector.getByLabel('node config').inputValue())
    .toContain(`ghost-${suffix}`);
});
