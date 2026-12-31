// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect, type APIRequestContext, type Page } from '@playwright/test';

const KEY = 'dev-sandbox-key';

interface CreatedOrg {
  key: string;
  display: string;
  admin: string;
  adminSecret: string;
}

// createOrg makes an organization through the operator's API and waits until
// its first administrator's key is admitted, so the test starts from a tenant
// the control plane has finished building.
async function createOrg(request: APIRequestContext, config: object = {}): Promise<CreatedOrg> {
  const suffix = Math.random().toString(36).slice(2, 8);
  const org = {
    key: `e2e-org-${suffix}`,
    display: `E2E Org ${suffix}`,
    admin: `admin-${suffix}`
  };
  const created = await request.post('/v1/platform/orgs', {
    headers: { 'X-Api-Key': KEY },
    data: { key: org.key, display: org.display, config, admin_actor: org.admin }
  });
  expect(created.status(), await created.text()).toBe(201);
  const body = (await created.json()) as { admin_key_secret: string };
  await expect
    .poll(async () =>
      (await request.get('/v1/me', { headers: { 'X-Api-Key': body.admin_key_secret } })).status()
    )
    .toBe(200);
  return { ...org, adminSecret: body.admin_key_secret };
}

async function signIn(page: Page, apiKey: string) {
  const login = await page.context().request.post('/v1/login', { data: { api_key: apiKey } });
  expect(login.ok(), await login.text()).toBeTruthy();
}

// Every lifecycle action asks for its reason in a prompt.
function answerPrompts(page: Page, reason: string) {
  page.on('dialog', (dialog) => void dialog.accept(reason));
}

test('the operator builds a tenant in the page, and a suspended membership stops its key', async ({
  page,
  request
}) => {
  await signIn(page, KEY);
  answerPrompts(page, 'e2e');
  const suffix = Math.random().toString(36).slice(2, 8);
  const orgKey = `e2e-ui-${suffix}`;
  const member = `member-${suffix}`;

  await page.goto('/tenancy');
  await expect(page.getByRole('heading', { name: 'Tenant administration' })).toBeVisible();

  // Create the organization in the page: its administrator key is shown once.
  const orgsPanel = page.getByRole('region', { name: 'Organizations' });
  await orgsPanel.getByLabel('Key').fill(orgKey);
  await orgsPanel.getByLabel('Display name').fill(`UI Org ${suffix}`);
  await orgsPanel.getByLabel('First administrator').fill(`admin-${suffix}`);
  await orgsPanel.getByRole('button', { name: 'Create & mint admin key' }).click();
  const reveal = page.getByTestId('org-admin-secret');
  await expect(reveal).toBeVisible({ timeout: 15_000 });
  const adminSecret = /admin secret:\s+(\S+)/.exec(await reveal.innerText())?.[1] ?? '';
  expect(adminSecret).not.toBe('');
  await expect(orgsPanel.locator('li.card.on')).toContainText(`UI Org ${suffix}`);

  // A second workspace, created in the page.
  const wsPanel = page.getByRole('region', { name: 'Workspaces' });
  await wsPanel.getByLabel('Key').fill('west');
  await wsPanel.getByLabel('Display name').fill('West');
  await wsPanel.getByRole('button', { name: 'Create workspace' }).click();
  await expect(wsPanel.locator('li.card.on')).toContainText('West');

  // A quota set in the page is the limit the meter reports.
  const quotas = page.getByRole('form', { name: 'Organization quotas' });
  await quotas.getByLabel('Max decisions / month').fill('250');
  await quotas.getByRole('button', { name: 'Set quotas' }).click();
  await expect(
    page.getByTestId('org-usage').locator('[data-quota="Decisions this month"]')
  ).toContainText('of 250');

  // Grant a membership of west in the page, and mint that member a key.
  const members = page.getByRole('region', { name: 'Memberships' });
  await members.getByLabel('Actor').fill(member);
  await members.getByLabel('role to grant').selectOption('editor');
  await members.getByRole('button', { name: 'Grant' }).click();
  const row = members.locator(`tr[data-actor="${member}"]`);
  await expect(row).toContainText('active');

  const minted = await request.post('/v1/api-keys', {
    headers: { 'X-Api-Key': adminSecret },
    data: { name: 'member key', actor: member, role: 'editor', workspace: 'west' }
  });
  expect(minted.status(), await minted.text()).toBe(201);
  const memberSecret = ((await minted.json()) as { secret: string }).secret;
  const asMember = () => request.get('/v1/flows', { headers: { 'X-Api-Key': memberSecret } });
  expect((await asMember()).status()).toBe(200);

  // Suspended in the page, the member's key is refused; resumed, it works again.
  await row.getByRole('button', { name: 'Suspend' }).click();
  await expect(row).toContainText('suspended');
  const refused = await asMember();
  expect(refused.status()).toBe(403);
  expect(((await refused.json()) as { code: string }).code).toBe('membership_suspended');

  await row.getByRole('button', { name: 'Resume' }).click();
  await expect(row).toContainText('active');
  expect((await asMember()).status()).toBe(200);

  // Suspending the workspace refuses everyone in it.
  await wsPanel
    .locator('li.card', { hasText: 'West' })
    .getByRole('button', { name: 'Suspend' })
    .click();
  await expect(wsPanel.locator('li.card', { hasText: 'West' })).toContainText('suspended');
  const held = await asMember();
  expect(held.status()).toBe(403);
  expect(((await held.json()) as { code: string }).code).toBe('workspace_suspended');
});

test('an organization at its workspace quota says so and refuses another', async ({
  page,
  request
}) => {
  const org = await createOrg(request, { max_workspaces: 1 });
  await signIn(page, org.adminSecret);

  await page.goto('/tenancy');
  // An organization's administrator sees their own organization, not the deployment's.
  const orgsPanel = page.getByRole('region', { name: 'Organizations' });
  await expect(orgsPanel.getByRole('heading', { name: org.key, exact: true })).toBeVisible({
    timeout: 15_000
  });
  await expect(orgsPanel.getByRole('button', { name: 'Create & mint admin key' })).toHaveCount(0);

  const meter = page.getByTestId('org-usage').locator('[data-quota="Workspaces"]');
  await expect(meter).toContainText('1 of 1');
  await expect(meter).toContainText('at its limit');

  const wsPanel = page.getByRole('region', { name: 'Workspaces' });
  await wsPanel.getByLabel('Key').fill('west');
  await wsPanel.getByLabel('Display name').fill('West');
  await wsPanel.getByRole('button', { name: 'Create workspace' }).click();
  await expect(page.getByRole('alert')).toContainText('workspace');
  await expect(wsPanel.locator('li.card', { hasText: 'West' })).toHaveCount(0);
});

test('a signed-in member of a suspended organization is told why, and admitted again on resume', async ({
  page,
  request
}) => {
  const org = await createOrg(request);
  await signIn(page, org.adminSecret);
  await page.goto('/tenancy');
  await expect(page.getByRole('heading', { name: 'Tenant administration' })).toBeVisible();

  const suspended = await request.post(`/v1/platform/orgs/${org.key}/suspend`, {
    headers: { 'X-Api-Key': KEY },
    data: { reason: 'billing hold' }
  });
  expect(suspended.status(), await suspended.text()).toBe(202);

  // The page's next request is refused, and the app says what refused it
  // instead of showing an empty or "admins only" page. The refusal screen replaces
  // the page, Reload included, so a retry reloads only while the page is still up.
  const refusal = page.getByTestId('access-refused');
  await expect(async () => {
    if (!(await refusal.isVisible())) {
      await page.getByRole('button', { name: 'Reload' }).click({ timeout: 1_000 });
    }
    await expect(refusal).toBeVisible({ timeout: 1_000 });
  }).toPass({ timeout: 15_000 });
  await expect(refusal).toHaveAttribute('data-code', 'organization_suspended');
  await expect(refusal).toContainText('this organization');

  const resumed = await request.post(`/v1/platform/orgs/${org.key}/resume`, {
    headers: { 'X-Api-Key': KEY }
  });
  expect(resumed.status(), await resumed.text()).toBe(200);
  const admitted = page.getByRole('heading', { name: 'Tenant administration' });
  await expect(async () => {
    if (!(await admitted.isVisible())) {
      await page.getByRole('button', { name: 'Try again' }).click({ timeout: 1_000 });
    }
    await expect(admitted).toBeVisible({ timeout: 1_000 });
  }).toPass({ timeout: 15_000 });
});

test('a caller without a credential cannot create organizations', async ({ request }) => {
  const refused = await request.post('/v1/platform/orgs', {
    headers: { 'X-Api-Key': 'not-a-real-key' },
    data: { key: 'nope', display: 'Nope', admin_actor: 'x' }
  });
  expect(refused.status()).toBe(401);
});
