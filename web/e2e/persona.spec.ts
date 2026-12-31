// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect } from '@playwright/test';

const KEY = 'dev-sandbox-key';

test('a persona composes its own navigation and landing', async ({ page, context }) => {
  await context.request.post('/v1/login', { data: { api_key: KEY } });

  // Developer / Integrator: Decisions is relabelled "Traces", Cases is not in this
  // persona's nav, and the config-driven persona home renders.
  await page.goto('/');
  await page.evaluate(() => localStorage.setItem('intraktible-persona', 'developer'));
  await page.reload();
  const primary = page.getByRole('navigation', { name: 'Primary' });
  await primary.getByRole('button', { name: 'Operate', exact: true }).click();
  await expect(primary.getByRole('link', { name: 'Traces', exact: true })).toBeVisible();
  await expect(primary.getByText('Cases')).toHaveCount(0);
  await page.keyboard.press('Escape');
  const home = page.getByTestId('persona-home');
  await expect(home).toBeVisible();
  await expect(home).toContainText('Developer / Integrator');

  // Workflow Designer composes a different navigation (Engine present, Decisions not
  // relabelled) and lands on its bespoke deck, not the generic persona home.
  await page.evaluate(() => localStorage.setItem('intraktible-persona', 'builder'));
  await page.reload();
  const designerNav = page.getByRole('navigation', { name: 'Primary' });
  await designerNav.getByRole('button', { name: 'Build', exact: true }).click();
  await expect(designerNav.getByRole('link', { name: 'Flows', exact: true })).toBeVisible();
  await expect(designerNav.getByText('Traces')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('persona-home')).toHaveCount(0);
});

test('the Evaluator persona lands on a guided tour', async ({ page, context }) => {
  await context.request.post('/v1/login', { data: { api_key: KEY } });
  await page.goto('/');
  await page.evaluate(() => localStorage.setItem('intraktible-persona', 'evaluator'));
  await page.reload();
  const tour = page.getByTestId('evaluator-tour');
  await expect(tour).toBeVisible();
  await expect(tour).toContainText('four steps');
  await expect(tour.getByRole('link', { name: /Open the builder/ })).toBeVisible();
});
