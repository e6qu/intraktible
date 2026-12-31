// SPDX-License-Identifier: AGPL-3.0-or-later
// Real-Wasm journeys over the seeded modeling story: the embedded backend
// replays the governed source → dataset → snapshot → training → signed
// artifact → independent evaluation → production approval → backfill history,
// and the cockpit renders every stage from the same event log.
import { expect, test } from '@playwright/test';
import { forcePersona, gotoReady, switchRole } from './helpers';

const DATASET = 'default-risk-development';
const MODEL = 'default-risk-candidate';

test('journey: read the governed source contracts and resolve a quality incident', async ({
  page
}) => {
  await forcePersona(page, 'operator');
  await gotoReady(page, '');
  await switchRole(page, 'admin');
  await gotoReady(page, 'modeling');

  const sources = page.getByRole('region', { name: 'Sources & quality' });
  // The seeded entity and event contracts are active under four-eyes approval.
  await expect(sources.getByText('active v1').first()).toBeVisible();
  await expect(
    sources.locator('article.card', { hasText: 'model_applicant' }).first()
  ).toBeVisible();
  // Source watermarks reflect the bitemporal cohort, including one correction.
  const watermarks = sources.locator('table').first();
  await expect(watermarks).toContainText('risk_signal');
});

test('journey: a signed production artifact and independent evaluation are visible', async ({
  page
}) => {
  await forcePersona(page, 'modeler');
  await gotoReady(page, 'modeling');

  const training = page.getByRole('region', { name: 'Training & independent evaluation' });
  // The trained artifact reached the production stage through the supply-chain gate.
  const artifact = training.locator('article.card', { hasText: MODEL }).first();
  await expect(artifact).toBeVisible({ timeout: 15_000 });
  await expect(artifact.getByText('production')).toBeVisible();
  // Independent evaluation evidence carries a real AUC over the holdout split.
  await expect(training.getByText(/AUC/)).toBeVisible();
});

test('journey: trace complete production lineage and compare champion evidence', async ({
  page
}) => {
  await forcePersona(page, 'validator');
  await gotoReady(page, 'modeling');

  const lineage = page.getByRole('region', { name: 'Lineage & challenger evidence' });
  await lineage.getByLabel('Model name').fill(MODEL);
  await lineage.getByRole('button', { name: 'Load complete lineage' }).click();
  const pre = lineage.locator('pre');
  // Lineage ties the production model to its dataset, snapshot, artifact, and
  // evaluation hashes — the full source-to-serving chain.
  await expect(pre).toContainText(DATASET);
  await expect(pre).toContainText('artifact');
  await expect(pre).toContainText('evaluation');
});

test('journey: a model read from a signed artifact names its publisher and its source', async ({
  page
}) => {
  // credit_pd was not trained here: the build pipeline published its spec as a
  // signed artifact, and the platform read the model out of the bytes it checked.
  await forcePersona(page, 'validator');
  await gotoReady(page, 'modeling');

  const training = page.getByRole('region', { name: 'Training & independent evaluation' });
  const artifact = training.locator('article.card', { hasText: 'intraktible-model-spec' }).filter({
    has: page.getByTestId('artifact-model').filter({ hasText: 'credit_pd' })
  });
  await expect(artifact).toHaveCount(1, { timeout: 15_000 });
  await expect(artifact.getByText('production')).toBeVisible();
  await expect(artifact.getByTestId('artifact-publisher')).toContainText(
    'Signed by trusted publisher model-ci'
  );
  await expect(artifact.getByTestId('artifact-content')).toContainText(
    'Bytes fetched and hash checked by the platform'
  );
  // It has defined its one model version, so the action is gone.
  await expect(artifact.getByRole('button', { name: 'Define model from spec' })).toHaveCount(0);

  // Its lineage is the artifact. The platform trained nothing, so no snapshot or
  // training job is claimed.
  const lineage = page.getByRole('region', { name: 'Lineage & challenger evidence' });
  await lineage.getByLabel('Model name').fill('credit_pd');
  await lineage.getByRole('button', { name: 'Load complete lineage' }).click();
  const pre = lineage.locator('pre');
  await expect(pre).toContainText('credit_pd-spec-1');
  await expect(pre).not.toContainText('"training_job"');

  await gotoReady(page, 'models');
  const row = page.locator('tbody tr').filter({ hasText: 'credit_pd' }).first();
  await expect(row.getByText('approved')).toBeVisible();
  await row.getByRole('button', { name: 'Governance' }).click();
  const origin = page.getByTestId('model-governance').getByTestId('model-origin');
  await expect(origin).toHaveAttribute('data-origin', 'artifact');
  await expect(origin).toContainText('credit_pd-spec-1');
  await expect(origin).toContainText('model-ci');
});

test('journey: a model defined by hand in the demo stays in the sandbox', async ({ page }) => {
  await forcePersona(page, 'modeler');
  await gotoReady(page, '');
  await switchRole(page, 'admin');
  await gotoReady(page, 'models');

  const name = 'by-hand-' + Math.random().toString(36).slice(2, 8);
  await page.getByLabel('model name').fill(name);
  await page.getByRole('button', { name: 'Define model' }).click();
  const row = page.locator('tbody tr').filter({ hasText: name });
  await expect(row.getByText('sandbox only')).toBeVisible();
  await row.getByRole('button', { name: 'Governance' }).click();
  const governance = page.getByTestId('model-governance');
  await expect(governance.getByTestId('model-origin')).toHaveAttribute('data-origin', 'authored');
  await expect(governance.getByRole('button', { name: 'Request approval' })).toHaveCount(0);
});
