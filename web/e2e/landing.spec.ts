// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: 'dev-sandbox-key' } });
});

test('landing page renders with the persona switcher', async ({ page }) => {
  await page.goto('/');
  // The landing is a persona-aware dashboard; the persona switcher (a "view-as"
  // control available to everyone) is the one element common to every persona.
  await expect(page.getByTestId('persona-switch')).toBeVisible();
});

test('the hello example slice is not part of a default deployment', async ({ page }) => {
  // The backend under test runs the default module set. The example slice is
  // scaffolding, so neither its endpoints nor a page for it are served.
  const stats = await page.context().request.get('/v1/hello/stats');
  expect(stats.status()).toBe(404);
  const said = await page.context().request.post('/v1/hello', {
    data: { name: 'world' },
    headers: { 'X-Requested-With': 'intraktible' }
  });
  expect(said.status()).toBe(404);
  await page.goto('/hello');
  await expect(page.getByRole('button', { name: 'Say hello' })).toHaveCount(0);
});
