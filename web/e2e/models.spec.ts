// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect } from '@playwright/test';
import { secondActor, trainGovernedModel } from './governed-model';

const KEY = 'dev-sandbox-key';

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
});

test('defines a predictive model and reconciles decision-linked ground truth', async ({
  page,
  request
}) => {
  await page.goto('/models');
  await expect(page.getByRole('heading', { name: 'Models' })).toBeVisible();

  const name = 'risk-' + Math.random().toString(36).slice(2, 8);
  await page.getByLabel('model name').fill(name);
  // The logistic starter is preloaded; define it.
  await page.getByRole('button', { name: 'Define model' }).click();

  const row = page.locator('tbody tr').filter({ hasText: name });
  await expect(row).toBeVisible();
  await expect(row.getByText('logistic')).toBeVisible();

  // The drift readout opens; with no predictions yet it explains how to get data.
  await row.getByRole('button', { name: 'Drift' }).click();
  const driftRow = page.getByTestId('model-drift');
  await expect(driftRow).toBeVisible();
  await expect(driftRow).toContainText('No predictions recorded yet');

  // Produce one real prediction through the flow engine. Ground truth must link to
  // this immutable trace; the UI never asks the operator to retype a probability.
  const suffix = Math.random().toString(36).slice(2, 8);
  const flowRes = await request.post('/v1/flows', {
    headers: { 'X-Api-Key': KEY },
    data: { slug: `actual-${suffix}`, name: 'Actual lineage' }
  });
  expect(flowRes.ok()).toBeTruthy();
  const { flow_id } = await flowRes.json();
  const published = await request.post(`/v1/flows/${flow_id}/versions`, {
    headers: { 'X-Api-Key': KEY },
    data: {
      graph: {
        nodes: [
          { id: 'in', type: 'input' },
          { id: 'predict-risk', type: 'predict', config: { model: name, output: 'risk' } },
          { id: 'out', type: 'output' }
        ],
        edges: [
          { from: 'in', to: 'predict-risk' },
          { from: 'predict-risk', to: 'out' }
        ]
      }
    }
  });
  expect(published.ok()).toBeTruthy();
  const decided = await request.post(`/v1/flows/actual-${suffix}/sandbox/decide`, {
    headers: { 'X-Api-Key': KEY },
    data: { data: { fico: 780 } }
  });
  expect(decided.ok()).toBeTruthy();
  const { decision_id } = await decided.json();

  await page.getByLabel('actual outcome').selectOption('1');
  await page.getByLabel('actual decision id').fill(decision_id);
  const outcomeRequest = page.waitForRequest(
    (req) => req.url().endsWith(`/v1/models/${name}/outcomes`) && req.method() === 'POST'
  );
  await page.getByRole('button', { name: 'Record actual' }).click();
  expect((await outcomeRequest).postDataJSON()).toEqual({ decision_id, label: 1 });
  await expect(page.getByTestId('model-performance')).toContainText('model v1');
  await expect(page.getByTestId('model-performance')).toContainText('from 1 recorded actual');

  // A model defined by hand has no lineage. The page says so where it is defined,
  // shows it as sandbox-only, and offers no approval; the API refuses one too.
  await expect(page.getByTestId('define-sandbox-note')).toContainText('serves the sandbox only');
  await expect(row.getByText('sandbox only')).toBeVisible();
  await row.getByRole('button', { name: 'Governance' }).click();
  const governance = page.getByTestId('model-governance');
  const origin = governance.getByTestId('model-origin');
  await expect(origin).toHaveAttribute('data-origin', 'authored');
  await expect(origin).toContainText('cannot be approved');
  await expect(governance.getByRole('button', { name: 'Request approval' })).toHaveCount(0);
  const refused = await request.post(`/v1/models/${name}/approval-request`, {
    headers: { 'X-Api-Key': KEY }
  });
  expect(refused.status()).toBe(400);
  expect(((await refused.json()) as { error: string }).error).toContain('defined by hand');
  // Outside the sandbox the flow that uses it does not serve.
  const deployed = await request.post(`/v1/flows/${flow_id}/deployments`, {
    headers: { 'X-Api-Key': KEY },
    data: { environment: 'staging', version: 1 }
  });
  expect(deployed.ok(), await deployed.text()).toBeTruthy();
  const staged = await request.post(`/v1/flows/actual-${suffix}/staging/decide`, {
    headers: { 'X-Api-Key': KEY },
    data: { data: { fico: 780 } }
  });
  expect(staged.ok() && ((await staged.json()) as { status: string }).status === 'completed').toBe(
    false
  );
});

test('a failed model drift summary is visibly unavailable', async ({ page, request }) => {
  const name = 'drift-read-' + Math.random().toString(36).slice(2, 8);
  const defined = await request.post('/v1/models', {
    headers: { 'X-Api-Key': KEY },
    data: {
      name,
      spec: { kind: 'logistic', intercept: -3, coefficients: { fico: 0.005 } }
    }
  });
  expect(defined.ok()).toBeTruthy();
  await page.route(`**/v1/models/${name}/drift`, (route) =>
    route.fulfill({
      status: 500,
      contentType: 'application/json',
      body: '{"error":"drift projection offline"}'
    })
  );

  await page.goto('/models');
  const row = page.locator('tbody tr').filter({ hasText: name }).first();
  const unavailable = row.getByText('unavailable');
  await expect(unavailable).toBeVisible();
  await expect(unavailable).toHaveAttribute('title', 'drift projection offline');
});

test('a different actor approves a governed model with recorded reasoning', async ({
  page,
  request
}) => {
  test.setTimeout(120_000);
  const suffix = Math.random().toString(36).slice(2, 8);
  const maker = await secondActor(request, 'editor', suffix);
  const steward = await secondActor(request, 'approver', suffix);
  // Trained by a governed job, so it has the lineage an approval needs.
  const governed = await trainGovernedModel(request, suffix, maker, steward);
  const name = governed.modelName;
  // The signed-in checker clears the artifact gates; the model's maker asks for review.
  const devHeaders = { 'X-Api-Key': KEY };
  const stage = async (to: 'validated' | 'production') => {
    const res = await request.post(`/v1/modeling/artifacts/${governed.artifactId}/stage`, {
      headers: devHeaders,
      data: { stage: to, reason: `Independent ${to} gate passed.` }
    });
    expect(res.ok(), await res.text()).toBeTruthy();
  };
  await stage('validated');
  const requested = await request.post(`/v1/models/${name}/approval-request`, {
    headers: maker.headers
  });
  expect(requested.ok(), await requested.text()).toBeTruthy();

  // The manager cockpit includes model (not only flow) approvals and exposes both
  // governance surfaces in its navigation.
  await page.goto('/');
  await page.evaluate(() => localStorage.setItem('intraktible-persona', 'manager'));
  await page.reload();
  const primary = page.getByRole('navigation', { name: 'Primary' });
  await expect(primary.getByRole('link', { name: 'Flows', exact: true })).toBeVisible();
  await expect(primary.getByRole('link', { name: 'Models', exact: true })).toBeVisible();
  const pending = page.getByRole('region', { name: 'Pending approvals' });
  await expect(pending).toContainText(name);
  await expect(pending).toContainText('model');

  // The shared approver notification lands directly in this model's Governance
  // panel, so the checker does not have to rediscover the pending request.
  const bell = page.getByTestId('notifications-bell');
  await bell.locator('summary').click();
  const notification = bell.locator('button.item').filter({
    hasText: `Approval requested: model ${name} v1`
  });
  await expect(notification).toBeVisible();
  await notification.click();
  await expect(page).toHaveURL(
    (url) =>
      url.pathname === '/models' &&
      url.searchParams.get('governance') === name &&
      url.hash === '#model-governance'
  );
  const governance = page.getByTestId('model-governance');
  await expect(governance).toBeVisible();
  await expect(governance.getByTestId('model-origin')).toHaveAttribute('data-origin', 'trained');
  await expect(governance.getByTestId('model-origin')).toContainText(governed.artifactId);
  const approve = governance.getByRole('button', { name: 'Approve' });
  await expect(approve).toBeDisabled();
  await expect(approve).toHaveAttribute('title', /independent validation/i);

  // The validation cites the exact artifact and snapshot, which the panel has
  // already filled in from the model's lineage.
  await expect(governance.getByPlaceholder(/^artifact id/)).toHaveValue(governed.artifactId);
  await expect(governance.getByPlaceholder(/^snapshot id/)).toHaveValue(governed.snapshotId);
  await governance.getByPlaceholder('dataset (e.g. backtest_Q1)').fill(governed.datasetName);
  await governance.getByPlaceholder('metrics (auc=0.81, ks=0.42)').fill('auc=0.84, ks=0.45');
  await governance
    .getByPlaceholder('independent review notes')
    .fill('Independent holdout review met the documented acceptance thresholds.');
  await governance
    .getByPlaceholder('signed evaluation hash (64 hex characters)')
    .fill(governed.evaluation.report_hash);
  for (const attestation of [
    'leakage checks passed',
    'calibration reviewed',
    'fairness reviewed',
    'threshold reviewed'
  ]) {
    await governance.getByLabel(attestation).check();
  }
  const validationRequest = page.waitForRequest(
    (req) => req.url().endsWith(`/v1/models/${name}/validation`) && req.method() === 'POST'
  );
  await governance.getByRole('button', { name: 'Record validation' }).click();
  expect((await validationRequest).postDataJSON()).toEqual({
    dataset: governed.datasetName,
    metrics: { auc: 0.84, ks: 0.45 },
    notes: 'Independent holdout review met the documented acceptance thresholds.',
    passed: true,
    artifact_id: governed.artifactId,
    snapshot_id: governed.snapshotId,
    evaluation_hash: governed.evaluation.report_hash,
    leakage_passed: true,
    calibration_reviewed: true,
    fairness_reviewed: true,
    threshold_reviewed: true
  });
  await expect(governance.getByText('Current independent validation:')).toBeVisible();
  await expect(approve).toBeEnabled();

  // A passing validation is still not an approval while the artifact is short of
  // production: the platform refuses, and says which gate is open.
  await approve.click();
  await page.getByLabel('model decision reason').fill('Independent validation passed.');
  await governance.getByRole('button', { name: 'Confirm approval' }).click();
  await expect(page.getByText(/must be production/)).toBeVisible();
  await stage('production');

  await page.getByLabel('model decision reason').fill('Independent validation passed.');
  const approvalRequest = page.waitForRequest(
    (req) => req.url().endsWith(`/v1/models/${name}/approve`) && req.method() === 'POST'
  );
  await governance.getByRole('button', { name: 'Confirm approval' }).click();
  expect((await approvalRequest).postDataJSON()).toMatchObject({
    reason: 'Independent validation passed.'
  });
  await expect(governance.getByText('approved v1')).toBeVisible();

  // Another approver must not keep seeing already-decided work as actionable.
  await bell.locator('summary').click();
  await expect(
    bell.locator('button.item').filter({ hasText: `Approval requested: model ${name} v1` })
  ).toHaveCount(0);
});

test('trains a logistic model from a dataset and shows the report', async ({ page }) => {
  await page.goto('/models');
  await expect(page.getByRole('heading', { name: 'Models' })).toBeVisible();

  await page.getByText('Train a logistic model from a dataset').click();
  const name = 'trained-' + Math.random().toString(36).slice(2, 8);
  await page.getByLabel('model to train').fill(name);

  // A small separable dataset: label follows `signal`; `noise` is irrelevant.
  const rows: { features: Record<string, number>; label: number }[] = [];
  for (let i = 0; i < 40; i++) {
    const signal = (i % 20) / 2; // 0..9.5
    rows.push({ features: { signal, noise: (i * 3) % 7 }, label: signal >= 5 ? 1 : 0 });
  }
  await page.getByLabel('training dataset').fill(JSON.stringify(rows));
  await page.getByRole('button', { name: 'Train model' }).click();

  // The training report renders with metrics and per-feature importance.
  const report = page.getByTestId('train-report');
  await expect(report).toBeVisible();
  await expect(report).toContainText('CV AUC');
  await expect(report).toContainText('signal');

  // The trained model now appears in the registry table.
  await expect(page.locator('tbody tr').filter({ hasText: name })).toBeVisible();
});

test('a predict node panel edits model + output without raw JSON', async ({ page, request }) => {
  const slug = 'pf-' + Math.random().toString(36).slice(2, 8);
  const created = await request.post('/v1/flows', {
    headers: { 'X-Api-Key': KEY },
    data: { slug, name: 'Predict flow' }
  });
  const { flow_id } = await created.json();

  await page.goto(`/engine/${flow_id}`);
  await page.getByTestId('toggle-panel').click(); // the tools panel starts closed
  await expect(page.getByLabel('new node type')).toBeVisible();
  await page.getByLabel('new node type').selectOption('predict');
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await page.getByLabel('predict model').fill('risk');
  await page.getByLabel('predict output').fill('risk');

  await expect(page.getByLabel('node config')).toHaveValue('{"model":"risk","output":"risk"}');
});

test('an operator sees which input of a model has shifted since the baseline', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `shift-${suffix}`;
  const headers = { 'X-Api-Key': KEY };
  const defined = await request.post('/v1/models', {
    headers,
    data: {
      name,
      spec: {
        kind: 'logistic',
        intercept: -2,
        coefficients: { utilization: 3, tenure_years: -0.1 }
      }
    }
  });
  expect(defined.ok(), await defined.text()).toBeTruthy();
  const flowRes = await request.post('/v1/flows', {
    headers,
    data: { slug: `shift-${suffix}`, name: 'Input shift' }
  });
  expect(flowRes.ok()).toBeTruthy();
  const { flow_id } = (await flowRes.json()) as { flow_id: string };
  const published = await request.post(`/v1/flows/${flow_id}/versions`, {
    headers,
    data: {
      graph: {
        nodes: [
          { id: 'in', type: 'input' },
          { id: 'score', type: 'predict', config: { model: name, output: 'risk' } },
          { id: 'out', type: 'output' }
        ],
        edges: [
          { from: 'in', to: 'score' },
          { from: 'score', to: 'out' }
        ]
      }
    }
  });
  expect(published.ok(), await published.text()).toBeTruthy();
  const decide = async (utilization: number, tenure: number) => {
    const decided = await request.post(`/v1/flows/shift-${suffix}/sandbox/decide`, {
      headers,
      data: { data: { utilization, tenure_years: tenure } }
    });
    expect(decided.ok(), await decided.text()).toBeTruthy();
  };
  // Twenty applicants set the baseline: utilization spread low, tenure from 1 to 20 years.
  for (let i = 0; i < 20; i++) await decide(0.05 + i * 0.02, 1 + i);

  await page.goto('/models');
  const row = page.locator('tbody tr').filter({ hasText: name });
  await row.getByRole('button', { name: 'Drift' }).click();
  const drift = page.getByTestId('model-drift');
  await expect(drift).toContainText('20 predictions');
  // Nothing to measure against yet, so nothing is claimed about the inputs.
  await expect(drift.getByTestId('input-stability')).toHaveCount(0);
  await drift.getByRole('button', { name: 'Capture baseline' }).click();
  const inputs = drift.getByTestId('input-stability');
  await expect(inputs.getByRole('row', { name: /utilization/ })).toContainText('0.000');

  // Twenty more: the same tenures, and utilization far higher than any before.
  for (let i = 0; i < 20; i++) await decide(0.7 + i * 0.01, 1 + i);
  await row.getByRole('button', { name: 'Drift' }).click();
  await row.getByRole('button', { name: 'Drift' }).click();
  await expect(drift).toContainText('40 predictions');

  const utilization = inputs.getByRole('row', { name: /utilization/ });
  const tenure = inputs.getByRole('row', { name: /tenure_years/ });
  await expect(utilization).toContainText('significant drift');
  // Tenure has not moved at all, and the page says an index that small is what
  // sampling alone produces instead of ranking it.
  await expect(tenure).toContainText('within sampling noise');
  // The input that moved furthest is listed first.
  await expect(inputs.locator('tbody tr').first()).toContainText('utilization');
  // Twenty applicants make four groups of five. Every later applicant is in the top
  // one, which now holds those twenty and its own five of the forty.
  await expect(utilization.locator('.group')).toHaveCount(4);
  await expect(utilization.locator('.group').last()).toHaveAttribute(
    'title',
    /^above 0\.\d+: baseline 25\.0%, now 62\.5%$/
  );

  // The page shows what the API reports.
  const report = await request.get(`/v1/models/${name}/drift`, { headers });
  const body = (await report.json()) as {
    has_input_baseline: boolean;
    features: {
      feature: string;
      psi: number;
      psi_noise: number;
      drifting: boolean;
      count: number;
    }[];
  };
  expect(body.has_input_baseline).toBe(true);
  expect(body.features.map((feature) => feature.feature)).toEqual(['utilization', 'tenure_years']);
  expect(body.features[0].psi).toBeGreaterThan(0.25);
  expect(body.features[0].psi).toBeGreaterThan(body.features[0].psi_noise);
  expect(body.features[0].drifting).toBe(true);
  expect(body.features[1].psi).toBe(0);
  expect(body.features[1].drifting).toBe(false);
  await expect(utilization).toContainText(body.features[0].psi.toFixed(3));
});
