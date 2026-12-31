// SPDX-License-Identifier: AGPL-3.0-or-later
// The Retired paths page. What the list contains is the backend's to decide and
// is tested there (decision-engine/legacy_e2e_test.go): nothing can be put on a
// retired path through the API any more, so a browser test cannot plant an
// entry. Here the page is shown the real, empty answer, and then an answer with
// one entry of each kind, to check what it does with them.
import { test, expect } from '@playwright/test';

const KEY = 'dev-sandbox-key';

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
  await page.addInitScript(() => localStorage.setItem('intraktible-persona', 'builder'));
});

test('a workspace with nothing on a retired path says so', async ({ page }) => {
  const listed = await page.context().request.get('/v1/legacy-dependencies');
  expect(listed.ok(), await listed.text()).toBeTruthy();
  expect(((await listed.json()) as { items: unknown[] }).items).toEqual([]);

  await page.goto('/');
  await page
    .getByRole('navigation', { name: 'Primary' })
    .getByRole('link', { name: 'Retired paths' })
    .click();
  await expect(page).toHaveURL(/\/legacy$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Retired paths' })).toBeVisible();
  await expect(page.getByText('Nothing in this workspace runs on a retired path')).toBeVisible();
});

test('each entry shows its owner, what changes, and where its step starts', async ({ page }) => {
  await page.route('**/v1/legacy-dependencies', (route) =>
    route.fulfill({
      json: {
        items: [
          {
            kind: 'deployment_split',
            owner: 'priya.nair',
            flow_id: 'flow-offers',
            flow_name: 'Offers',
            environment: 'production',
            version: 3,
            serving: 'live',
            challenger_version: 4,
            challenger_pct: 20,
            keeps: 'The split keeps routing.',
            stops: 'The next deployment cannot carry a challenger.',
            step: 'Convert the challenger to an experiment.'
          },
          {
            kind: 'registry_agent',
            owner: 'diego.santos',
            flow_id: 'flow-screening',
            flow_name: 'Screening',
            environment: 'staging',
            version: 2,
            serving: 'shadow',
            node_id: 'explain',
            agent: 'fraud-explainer',
            agent_version: 1,
            keeps: 'The version keeps running its pinned agent.',
            stops: 'The next deployment needs a governed release.',
            step: 'Bind a governed release.'
          },
          {
            kind: 'model_without_lineage',
            owner: 'ava.chen',
            model: 'risk',
            model_version: 5,
            pending: true,
            keeps: 'The sandbox keeps serving it.',
            stops: 'Approval is refused.',
            step: 'Re-register with lineage.'
          }
        ]
      }
    })
  );
  await page.goto('/legacy');

  const split = page.getByTestId('legacy-deployment_split');
  await expect(split.getByRole('link', { name: 'Offers v3' })).toHaveAttribute(
    'href',
    /\/engine\/flow-offers$/
  );
  await expect(split).toContainText('production · 20% to v4');
  await expect(split).toContainText('owner priya.nair');
  await expect(split).toContainText('The split keeps routing.');
  await expect(split).toContainText('The next deployment cannot carry a challenger.');
  await expect(split).toContainText('Convert the challenger to an experiment.');
  await expect(split.getByRole('link', { name: /Open experiments/ })).toHaveAttribute(
    'href',
    /\/experiments$/
  );

  const agent = page.getByTestId('legacy-registry_agent');
  await expect(agent).toContainText('staging · shadow · node explain runs fraud-explainer');
  await expect(agent.getByRole('link', { name: /Release fraud-explainer/ })).toHaveAttribute(
    'href',
    /\/agents\/fraud-explainer$/
  );

  const model = page.getByTestId('legacy-model_without_lineage');
  await expect(model.getByRole('link', { name: 'risk v5' })).toHaveAttribute(
    'href',
    /\/models\?governance=risk$/
  );
  await expect(model).toContainText('approval requested');
  await expect(model.getByRole('link', { name: /Open modeling/ })).toHaveAttribute(
    'href',
    /\/modeling$/
  );
  await expect(page.getByText('Nothing in this workspace runs on a retired path')).toHaveCount(0);
});

test('a list that cannot be read is an error, not an empty list', async ({ page }) => {
  await page.route('**/v1/legacy-dependencies', (route) =>
    route.fulfill({ status: 500, json: { error: 'projection store unavailable' } })
  );
  await page.goto('/legacy');
  await expect(page.getByRole('alert')).toContainText('projection store unavailable');
  await expect(page.getByText('Nothing in this workspace runs on a retired path')).toHaveCount(0);
});
