// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect } from '@playwright/test';

const KEY = 'dev-sandbox-key';

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
});

test('an integration owner installs, tests, approves, and deploys a provider', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `e2e-provider-${suffix}`;
  const connectorName = `e2e-connector-${suffix}`;

  // Define a static connector (returns a fixed response) so the conformance
  // test can actually fetch it.
  await request.post('/v1/context/connectors', {
    headers: { 'X-Api-Key': KEY },
    data: {
      name: connectorName,
      type: 'static',
      config: { data: '{"score":750}' }
    }
  });

  // Install a provider version backed by that connector.
  const install = await request.post('/v1/providers', {
    headers: { 'X-Api-Key': KEY },
    data: {
      name,
      connector: connectorName,
      description: `E2E provider ${suffix}`,
      conformance: {
        schema: '{"type":"object","properties":{"score":{"type":"number"}}}',
        timeout_seconds: 10,
        max_retries: 2,
        cost_per_fetch_usd: 0.05
      }
    }
  });
  expect(install.ok()).toBeTruthy();
  const { version } = (await install.json()) as { version: number };
  expect(version).toBe(1);

  // Configure for production, then conformance-test.
  const configure = await request.post(`/v1/providers/${name}/1/configure`, {
    headers: { 'X-Api-Key': KEY },
    data: { environment: 'production', config: { url: 'https://bureau.example' } }
  });
  expect(configure.ok()).toBeTruthy();
  const tested = await request.post(`/v1/providers/${name}/1/test`, {
    headers: { 'X-Api-Key': KEY },
    data: {}
  });
  expect(tested.ok()).toBeTruthy();

  // The installer cannot self-approve; a second approver can.
  const selfApprove = await request.post(`/v1/providers/${name}/1/approve`, {
    headers: { 'X-Api-Key': KEY },
    data: { request_id: `req-${suffix}`, reason: 'self approval must be refused' }
  });
  expect(selfApprove.ok()).toBeFalsy();
  const checker = await request.post('/v1/api-keys', {
    headers: { 'X-Api-Key': KEY },
    data: { name: `checker-${suffix}`, actor: `checker-${suffix}`, role: 'approver', scope: '*' }
  });
  const { secret } = (await checker.json()) as { secret: string };
  const approved = await request.post(`/v1/providers/${name}/1/approve`, {
    headers: { 'X-Api-Key': secret },
    data: { request_id: `req-${suffix}`, reason: 'independent review passed' }
  });
  expect(approved.ok()).toBeTruthy();

  // Deploy to production.
  const deployed = await request.post(`/v1/providers/${name}/1/deploy`, {
    headers: { 'X-Api-Key': secret },
    data: { environment: 'production' }
  });
  expect(deployed.ok()).toBeTruthy();

  // The providers page shows the version with its lifecycle state.
  await page.goto('/providers');
  await expect(page.getByRole('heading', { name: 'Providers' })).toBeVisible();
  const panel = page.getByRole('region', { name: 'Provider versions' });
  const card = panel.locator('li.card', { hasText: `${name} v1` }).first();
  await expect(card).toBeVisible({ timeout: 15_000 });
  await expect(card.getByText('production: deployed')).toBeVisible();
});

// The page sends what the operator types, not a prepared body: the test is run by
// the backend against the provider's connector, the configuration is the JSON that
// was entered, and an approval carries the approver's own reason.
test('the providers page collects the configuration and the approval reason it sends', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `e2e-typed-${suffix}`;
  const connectorName = `e2e-typed-connector-${suffix}`;
  const reason = `Reviewed the bureau contract ${suffix}`;

  // The provider is installed by another actor, so the signed-in approver is an
  // independent reviewer.
  const installer = await request.post('/v1/api-keys', {
    headers: { 'X-Api-Key': KEY },
    data: { name: `installer-${suffix}`, actor: `installer-${suffix}`, role: 'editor', scope: '*' }
  });
  const { secret } = (await installer.json()) as { secret: string };
  await request.post('/v1/context/connectors', {
    headers: { 'X-Api-Key': KEY },
    data: { name: connectorName, type: 'static', config: { data: '{"score":750}' } }
  });
  const install = await request.post('/v1/providers', {
    headers: { 'X-Api-Key': secret },
    data: {
      name,
      connector: connectorName,
      description: `Typed-input provider ${suffix}`,
      conformance: { schema: '{"type":"object"}', timeout_seconds: 10 }
    }
  });
  expect(install.ok()).toBeTruthy();

  await page.goto('/providers');
  const card = page
    .getByRole('region', { name: 'Provider versions' })
    .locator('li.card', { hasText: `${name} v1` })
    .first();
  await expect(card).toBeVisible({ timeout: 15_000 });

  // Test: no result is sent; the badge appears because the backend's fetch passed.
  const testRequest = page.waitForRequest((r) => r.url().endsWith(`/v1/providers/${name}/1/test`));
  await card.getByRole('button', { name: 'Test' }).click();
  expect((await testRequest).postDataJSON()).toEqual({});
  await expect(card.getByText('tested')).toBeVisible();

  // Approve: nothing is sent until a reason is typed, and the typed reason is recorded.
  await card.getByRole('button', { name: 'Approve' }).click();
  const confirmApprove = card.getByRole('button', { name: 'Confirm approve' });
  await expect(confirmApprove).toBeDisabled();
  await card.getByLabel('Reason').fill(reason);
  const approveRequest = page.waitForRequest((r) =>
    r.url().endsWith(`/v1/providers/${name}/1/approve`)
  );
  await confirmApprove.click();
  expect((await approveRequest).postDataJSON()).toMatchObject({ reason });
  await expect(card.getByText('approved')).toBeVisible();

  // Configure: text that is not a JSON object is refused in the page; an object is sent as typed.
  await card.getByRole('button', { name: 'Configure' }).click();
  await card.getByLabel('Configuration JSON').fill('not json');
  await card.getByRole('button', { name: 'Confirm configure' }).click();
  await expect(page.getByRole('alert')).toContainText('not valid JSON');
  await card.getByLabel('Configuration JSON').fill(`{"url": "https://bureau.example/${suffix}"}`);
  await card.getByRole('button', { name: 'Confirm configure' }).click();
  await expect(card.getByTestId('provider-action-form')).toHaveCount(0);

  const view = (await (
    await request.get(`/v1/providers/${name}/1`, { headers: { 'X-Api-Key': KEY } })
  ).json()) as { configured?: Record<string, unknown> };
  expect(view.configured?.production).toEqual({ url: `https://bureau.example/${suffix}` });
});
