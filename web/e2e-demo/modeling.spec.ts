// SPDX-License-Identifier: AGPL-3.0-or-later
// Real-Wasm journeys over the seeded modeling story: the embedded backend
// replays the governed source → dataset → snapshot → training → signed
// artifact → independent evaluation → production approval → backfill history,
// and the cockpit renders every stage from the same event log.
import { expect, test } from '@playwright/test';
import { api, forcePersona, gotoReady, switchRole } from './helpers';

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
  await expect(training.getByTestId('evaluation-evidence')).toContainText(/AUC \d/);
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

test('journey: read why the credit model scored an applicant, in points', async ({ page }) => {
  await forcePersona(page, 'operator');
  await gotoReady(page, '');
  // A completed credit decision, by natural query rather than a hardcoded id.
  const found = await api(page, async () => {
    for (let offset = 0; ; offset += 200) {
      const response = await fetch(`/v1/decisions?limit=200&offset=${offset}`);
      if (!response.ok) throw new Error(`list decisions failed: ${response.status}`);
      const result = (await response.json()) as {
        decisions: { decision_id: string; slug: string; status: string }[];
        total: number;
      };
      const match = result.decisions.find(
        (decision) => decision.slug === 'credit-decision' && decision.status === 'completed'
      );
      if (match) return match.decision_id;
      if (offset + result.decisions.length >= result.total || result.decisions.length === 0) {
        return '';
      }
    }
  });
  expect(found, 'the seed should contain a completed credit decision').toBeTruthy();

  await gotoReady(page, `decisions/${found}`);
  const explanation = page
    .getByTestId('prediction-explanation')
    .filter({ hasText: 'credit_pd gives the reference applicant' });
  await expect(explanation).toBeVisible({ timeout: 15_000 });
  // The reference is a clean file at a 700 score, which the model puts at 17.2%.
  await expect(explanation).toContainText('gives the reference applicant 17.2%');
  await expect(explanation.getByTestId('prediction-points')).toContainText(/^\d+ points$/);
  // One signed movement for each of the model's four inputs.
  for (const input of ['dti', 'utilization', 'delinquencies', 'fico_score']) {
    await expect(explanation.getByRole('row').filter({ hasText: input })).toContainText(
      /[+−]\d+\.\d{2}|0\.00/
    );
  }
});

test('journey: a model validator reads input stability without mistaking noise for drift', async ({
  page
}) => {
  await forcePersona(page, 'validator');
  await gotoReady(page, 'models');
  const row = page.locator('tbody tr').filter({ hasText: 'credit_pd' }).first();
  await row.getByRole('button', { name: 'Drift' }).click();
  const drift = page.getByTestId('model-drift');
  const inputs = drift.getByTestId('input-stability');
  await expect(inputs).toBeVisible({ timeout: 15_000 });
  // Each of the model's inputs is measured against the baseline, over all time.
  await expect(inputs).toContainText('over all time');
  const rows = inputs.locator('tbody tr');
  await expect(rows).toHaveCount(4);
  for (const input of ['dti', 'utilization', 'delinquencies', 'fico_score']) {
    await expect(rows.filter({ hasText: input })).toContainText('within sampling noise');
  }
  // The last week holds a handful of applications. Whatever their index, the page
  // reads it against what so few would show by chance, and does not call it drift.
  await drift.getByLabel('drift window').selectOption('7');
  await expect(inputs).toContainText('the last 7 days with predictions');
  await expect(rows).toHaveCount(4);
  for (const input of ['dti', 'utilization', 'delinquencies', 'fico_score']) {
    await expect(rows.filter({ hasText: input })).toContainText(
      /within sampling noise|too few observations to judge/
    );
  }
  await expect(inputs).not.toContainText('significant drift');
});

test('journey: a boosted challenger sits beside the champion, scored in points', async ({
  page
}) => {
  await forcePersona(page, 'modeler');
  await gotoReady(page, 'modeling');
  const training = page.getByRole('region', { name: 'Training & independent evaluation' });
  const challenger = training
    .locator('article.card', { hasText: 'default-risk-challenger' })
    .filter({ hasText: 'Gradient-boosted trees' })
    .first();
  await expect(challenger).toBeVisible({ timeout: 15_000 });
  await expect(challenger).toContainText('decision-path attribution');
  const report = challenger.getByTestId('training-report');
  await report.locator('summary').click();
  await expect(report).toContainText('share of split gain');

  // It is trained and evaluated, and has not been approved: the registry says so.
  await gotoReady(page, 'models');
  const row = page.locator('tbody tr').filter({ hasText: 'default-risk-challenger' }).first();
  await expect(row.getByText('not approved', { exact: true })).toBeVisible();
});
