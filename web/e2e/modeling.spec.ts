// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect } from '@playwright/test';
import { secondActor, trainGovernedModel } from './governed-model';

const KEY = 'dev-sandbox-key';

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
});

const ENTITY_TYPE = 'modeling_applicant';

test('a data owner versions a schema through independent approval and governs ingestion', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const entityType = `e2e_entity_${suffix}`;
  const spec = {
    ref: { kind: 'entity', entity_type: entityType },
    description: 'E2E governed entity contract.',
    owner_team: 'risk-data-science',
    purposes: ['model_development'],
    compatibility: 'backward',
    additional_properties: false,
    fields: [
      {
        name: 'cohort_key',
        type: 'string',
        required: true,
        identifier: true,
        classification: 'confidential',
        pattern: '^E2E-[0-9]{3}$',
        min_length: 7,
        max_length: 7
      },
      { name: 'amount', type: 'number', classification: 'confidential' }
    ],
    quality: { action: 'block', completeness_min: 1, unique_fields: ['cohort_key'] }
  };

  // Define v1 as the data owner (editor).
  const owner = await secondActor(request, 'editor', suffix);
  const defined = await request.post('/v1/modeling/schemas', {
    headers: owner.headers,
    data: spec
  });
  expect(defined.ok()).toBeTruthy();

  // v1 is not active until an independent checker approves it.
  const requested = await request.post(
    `/v1/modeling/schemas/entity/${entityType}/versions/1/approval-request`,
    { headers: owner.headers, data: {} }
  );
  expect(requested.ok()).toBeTruthy();
  const { request_id } = (await requested.json()) as { request_id: string };

  // The owner cannot approve their own request (four-eyes).
  const selfApprove = await request.post(`/v1/modeling/schema-approval/${request_id}/decision`, {
    headers: owner.headers,
    data: { ref: spec.ref, approve: true, reason: 'self approval must be refused' }
  });
  expect(selfApprove.ok()).toBeFalsy();

  const checker = await secondActor(request, 'approver', suffix);
  const approved = await request.post(`/v1/modeling/schema-approval/${request_id}/decision`, {
    headers: checker.headers,
    data: { ref: spec.ref, approve: true, reason: 'Contract and quality policy reviewed.' }
  });
  expect(approved.ok()).toBeTruthy();

  // The cockpit reflects the active contract and rejects structurally invalid data.
  await page.goto('/modeling');
  await expect(page.getByRole('heading', { name: 'Modeling cockpit' })).toBeVisible();
  const schemas = page.getByRole('region', { name: 'Sources & quality' });
  const card = schemas.locator('article.card', { hasText: entityType }).first();
  await expect(card).toBeVisible({ timeout: 15_000 });
  await expect(card.getByText('active v1')).toBeVisible();

  // A record violating the block policy (missing required identifier) is refused.
  const invalid = await request.post('/v1/context/entities', {
    headers: owner.headers,
    data: { entity_type: entityType, entity_id: 'E2E-001', schema_version: 1, attributes: {} }
  });
  expect(invalid.ok()).toBeFalsy();

  // A valid record is admitted.
  const valid = await request.post('/v1/context/entities', {
    headers: owner.headers,
    data: {
      entity_type: entityType,
      entity_id: 'E2E-001',
      schema_version: 1,
      attributes: { cohort_key: 'E2E-001', amount: 5 }
    }
  });
  expect(valid.ok()).toBeTruthy();

  // A duplicate identifier violates uniqueness and is refused under the block policy.
  const duplicate = await request.post('/v1/context/entities', {
    headers: owner.headers,
    data: {
      entity_type: entityType,
      entity_id: 'E2E-002',
      schema_version: 1,
      attributes: { cohort_key: 'E2E-001', amount: 9 }
    }
  });
  expect(duplicate.ok()).toBeFalsy();
});

test('a refer-policy violation opens an operator quality incident with acknowledgement', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const eventName = `e2e_refer_${suffix}`;
  const owner = await secondActor(request, 'editor', suffix);
  // A refer policy: the record is admitted but opens an actionable incident.
  const spec = {
    ref: { kind: 'event', entity_type: ENTITY_TYPE, event_name: eventName },
    description: 'E2E refer-policy event contract.',
    owner_team: 'risk-data-science',
    purposes: ['model_development'],
    compatibility: 'backward',
    additional_properties: false,
    fields: [{ name: 'amount', type: 'number', classification: 'confidential' }],
    quality: { action: 'refer', completeness_min: 1 }
  };
  const defined = await request.post('/v1/modeling/schemas', {
    headers: owner.headers,
    data: spec
  });
  expect(defined.ok()).toBeTruthy();
  const requested = await request.post(
    `/v1/modeling/schemas/event/${ENTITY_TYPE}/versions/1/approval-request?event_name=${eventName}`,
    { headers: owner.headers, data: {} }
  );
  expect(requested.ok()).toBeTruthy();
  const { request_id } = (await requested.json()) as { request_id: string };
  const checker = await secondActor(request, 'approver', suffix);
  const approved = await request.post(`/v1/modeling/schema-approval/${request_id}/decision`, {
    headers: checker.headers,
    data: { ref: spec.ref, approve: true, reason: 'Refer policy reviewed.' }
  });
  expect(approved.ok()).toBeTruthy();

  // First create the entity so the event has a subject, then record an incomplete
  // event: admitted under refer policy, but it opens an incident.
  const entity = await request.post('/v1/context/entities', {
    headers: owner.headers,
    data: {
      entity_type: ENTITY_TYPE,
      entity_id: `E2E-${suffix}`,
      attributes: { cohort_key: `E2E-${suffix}`.padEnd(7, '0').slice(0, 7) }
    }
  });
  expect(entity.ok()).toBeTruthy();
  const event = await request.post('/v1/context/events', {
    headers: owner.headers,
    data: {
      entity_type: ENTITY_TYPE,
      entity_id: `E2E-${suffix}`,
      event_name: eventName,
      schema_version: 1,
      event_id: `refer-${suffix}`,
      data: {}
    }
  });
  expect(event.ok()).toBeTruthy();

  await page.goto('/modeling');
  const incidents = page.getByRole('region', { name: 'Sources & quality' });
  // The event schema and its incident share the event name; the incident card is
  // distinguished by its owner/lineage line, which the schema card does not carry.
  const incidentCard = incidents
    .locator('article.card', { hasText: `schema:event/${ENTITY_TYPE}/${eventName}` })
    .first();
  await expect(incidentCard).toBeVisible({ timeout: 15_000 });

  // Manual resolution is impossible before an operator acknowledges ownership: the
  // acknowledge control is the only action available while the incident is open.
  await expect(incidentCard.getByRole('button', { name: 'Acknowledge ownership' })).toBeVisible();
  await incidentCard.getByRole('button', { name: 'Acknowledge ownership' }).click();
  await expect(incidentCard.getByRole('button', { name: 'Resolve with evidence' })).toBeVisible();
  await incidentCard.getByRole('button', { name: 'Resolve with evidence' }).click();
  await expect(incidentCard).toHaveCount(0);
});

test('a modeler builds a point-in-time snapshot and a validator approves the trained model', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const owner = await secondActor(request, 'editor', suffix);
  const checker = await secondActor(request, 'approver', suffix);
  const governed = await trainGovernedModel(request, suffix, owner, checker);
  const { modelName, datasetName } = governed;
  const snapshot = { snapshot_id: governed.snapshotId };
  const training = { artifact_id: governed.artifactId };
  const evaluationBody = { manifest: governed.evaluation };

  // The validator clears the artifact supply-chain gate, records validation, and
  // promotes the artifact to production before approving the model.
  for (const stage of ['validated', 'production']) {
    const stageRes = await request.post(`/v1/modeling/artifacts/${training.artifact_id}/stage`, {
      headers: checker.headers,
      data: { stage, reason: `Independent ${stage} gate passed.` }
    });
    expect(stageRes.ok()).toBeTruthy();
  }
  const validationRes = await request.post(`/v1/models/${modelName}/validation`, {
    headers: checker.headers,
    data: {
      dataset: datasetName,
      metrics: {
        auc: evaluationBody.manifest.report.auc,
        brier: evaluationBody.manifest.report.brier,
        accuracy: evaluationBody.manifest.report.accuracy
      },
      notes: 'Independent validator reproduced the signed holdout report.',
      passed: true,
      artifact_id: training.artifact_id,
      snapshot_id: snapshot.snapshot_id,
      evaluation_hash: evaluationBody.manifest.report_hash,
      leakage_passed: true,
      calibration_reviewed: true,
      fairness_reviewed: true,
      threshold_reviewed: true
    }
  });
  expect(validationRes.ok()).toBeTruthy();

  const approvalRequested = await request.post(`/v1/models/${modelName}/approval-request`, {
    headers: owner.headers
  });
  expect(approvalRequested.ok()).toBeTruthy();
  const { request_id } = (await approvalRequested.json()) as { request_id: string };
  const approved = await request.post(`/v1/models/${modelName}/approve`, {
    headers: checker.headers,
    data: {
      request_id,
      reason: 'Signed artifact, independent evaluation, and attestations verified.'
    }
  });
  expect(approved.ok()).toBeTruthy();

  // The cockpit surfaces the signed artifact, evaluation evidence, and full lineage.
  await page.goto('/modeling');
  const trainingPanel = page.getByRole('region', { name: 'Training & independent evaluation' });
  const artifactCard = trainingPanel.locator('article.card', { hasText: modelName }).first();
  await expect(artifactCard).toBeVisible({ timeout: 15_000 });
  await expect(artifactCard.getByText('production')).toBeVisible();
  // Promotion rested on the platform's own check of the stored bytes.
  await expect(artifactCard.getByTestId('artifact-content')).toContainText(
    'Bytes fetched and hash checked by the platform'
  );
  // This model's own evaluation evidence, not another's.
  await expect(
    trainingPanel
      .getByTestId('evaluation-evidence')
      .locator('article.card', { hasText: modelName })
      .filter({ hasText: /AUC \d/ })
  ).toHaveCount(1);

  const lineage = page.getByRole('region', { name: 'Lineage & challenger evidence' });
  await lineage.getByLabel('Model name').fill(modelName);
  await lineage.getByRole('button', { name: 'Load complete lineage' }).click();
  const lineagePre = lineage.locator('pre');
  await expect(lineagePre).toContainText(snapshot.snapshot_id);
  await expect(lineagePre).toContainText(training.artifact_id);
});

test('a modeler trains gradient-boosted trees from the page and reads what the fit reported', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const owner = await secondActor(request, 'editor', suffix);
  const checker = await secondActor(request, 'approver', suffix);
  // The governed cohort and its snapshot; the logistic model it trains is the
  // champion the boosted one is trained beside.
  const governed = await trainGovernedModel(request, suffix, owner, checker);
  const boostedName = `${governed.modelName}-boosted`;

  await page.goto('/modeling');
  const panel = page.getByRole('region', { name: 'Training & independent evaluation' });
  const form = panel.locator('form', { hasText: 'Reproducible training' });
  await form.getByLabel('Model name').fill(boostedName);
  await form.getByLabel('Snapshot').selectOption(governed.snapshotId);

  // Each method offers its own controls and no other's.
  await expect(form.getByLabel('Iterations', { exact: true })).toBeVisible();
  await expect(form.getByLabel('Trees', { exact: true })).toHaveCount(0);
  await form.getByLabel('Method').selectOption({ label: 'Gradient-boosted trees' });
  await expect(form.getByLabel('Iterations', { exact: true })).toHaveCount(0);
  await expect(form.getByText(/needs a test partition/)).toBeVisible();
  await form.getByLabel('Trees', { exact: true }).fill('20');
  await form.getByLabel('Depth', { exact: true }).fill('2');
  // The cohort is ten applicants; the default leaf of twenty rows could never split it.
  await form.getByLabel('Smallest leaf (rows)').fill('1');
  await form.getByLabel('Code revision').fill(`e2e-boosted@${suffix}`);
  await form.getByRole('button', { name: 'Queue deterministic fit' }).click();

  // The job is durable work for a worker: wait for the artifact it publishes.
  await expect
    .poll(
      async () => {
        const listed = await request.get('/v1/modeling/artifacts', { headers: owner.headers });
        const body = (await listed.json()) as {
          artifacts: { model_name: string; runtime: string }[];
        };
        return body.artifacts.find((artifact) => artifact.model_name === boostedName)?.runtime;
      },
      { timeout: 30_000 }
    )
    .toBe('intraktible-gbm/v1');

  await page.getByRole('button', { name: 'Reload evidence' }).click();
  const card = panel.locator('article.card', { hasText: boostedName }).first();
  await expect(card).toContainText('Gradient-boosted trees');
  await expect(card).toContainText('decision-path attribution');
  const report = card.getByTestId('training-report');
  await report.locator('summary').click();
  await expect(report).toContainText('Trees');
  await expect(report).toContainText('share of split gain');
  await expect(report.getByRole('rowheader', { name: 'signal_sum_30d' })).toBeVisible();
  // A boosted model has no coefficient, and the table does not pretend it has.
  await expect(report.getByRole('columnheader', { name: 'Coefficient' })).toHaveCount(0);

  // The logistic champion beside it reports its own way.
  const champion = panel.locator('article.card', { hasText: governed.modelName }).filter({
    hasNotText: boostedName
  });
  const championReport = champion.first().getByTestId('training-report');
  await championReport.locator('summary').click();
  await expect(championReport).toContainText('Iterations');
  await expect(championReport.getByRole('columnheader', { name: 'Coefficient' })).toBeVisible();

  // What the job registered is a boosted model with lineage, served like any other.
  const model = await request.get(`/v1/models/${boostedName}`, { headers: owner.headers });
  expect(model.ok(), await model.text()).toBeTruthy();
  const view = (await model.json()) as {
    spec: { kind: string; trees: unknown[] };
    lineage?: { runtime: string };
  };
  expect(view.spec.kind).toBe('gbm');
  expect(view.spec.trees.length).toBeGreaterThan(0);
  expect(view.lineage?.runtime).toBe('intraktible-gbm/v1');
});

test('a modeler asks for a score in points and a reviewer reads why an applicant got theirs', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const owner = await secondActor(request, 'editor', suffix);
  const checker = await secondActor(request, 'approver', suffix);
  const governed = await trainGovernedModel(request, suffix, owner, checker);
  const scoredName = `${governed.modelName}-scored`;

  await page.goto('/modeling');
  const panel = page.getByRole('region', { name: 'Training & independent evaluation' });
  const form = panel.locator('form', { hasText: 'Reproducible training' });
  await form.getByLabel('Model name').fill(scoredName);
  await form.getByLabel('Snapshot').selectOption(governed.snapshotId);

  // The scale's inputs appear with the choice, and say what they mean in words.
  await expect(form.getByLabel('Base points')).toHaveCount(0);
  await form.getByLabel('Report a score in points').check();
  await form.getByLabel('Base points').fill('650');
  await form.getByLabel('Base odds (to 1)').fill('1');
  await form.getByLabel('Points to double the odds').fill('40');
  await expect(form).toContainText('650 points at odds of 1 to 1');
  // A calibration is fitted to the validation partition, which the evaluation then gives up.
  const evaluatedOn = form.getByTestId('training-evaluated-on');
  await expect(evaluatedOn).toContainText('validation and test');
  await form.getByLabel('Calibrate on the validation partition').check();
  await expect(evaluatedOn).toContainText('test partition only');
  await form.getByLabel('Calibrate on the validation partition').uncheck();
  await form.getByLabel('Code revision').fill(`e2e-scored@${suffix}`);
  await form.getByRole('button', { name: 'Queue deterministic fit' }).click();

  await expect
    .poll(
      async () => {
        const model = await request.get(`/v1/models/${scoredName}`, { headers: owner.headers });
        if (!model.ok()) return null;
        const view = (await model.json()) as { spec: { scaling?: { pdo: number } } };
        return view.spec.scaling?.pdo ?? null;
      },
      { timeout: 30_000 }
    )
    .toBe(40);

  // The evaluation says how far the model's probabilities are from what happened.
  await page.getByRole('button', { name: 'Reload evidence' }).click();
  await expect(panel.getByTestId('evaluation-calibration').first()).toContainText(
    /Calibration error \d\.\d{3}/
  );

  // Decide with it, and open the decision.
  const flowRes = await request.post('/v1/flows', {
    headers: owner.headers,
    data: { slug: `scored-${suffix}`, name: 'Scored' }
  });
  expect(flowRes.ok(), await flowRes.text()).toBeTruthy();
  const { flow_id } = (await flowRes.json()) as { flow_id: string };
  const published = await request.post(`/v1/flows/${flow_id}/versions`, {
    headers: owner.headers,
    data: {
      graph: {
        nodes: [
          { id: 'in', type: 'input' },
          { id: 'score', type: 'predict', config: { model: scoredName, output: 'risk' } },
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
  const decided = await request.post(`/v1/flows/scored-${suffix}/sandbox/decide`, {
    headers: owner.headers,
    data: { data: { signal_sum_30d: 83 } }
  });
  expect(decided.ok(), await decided.text()).toBeTruthy();
  const { decision_id } = (await decided.json()) as { decision_id: string };

  await page.goto(`/decisions/${decision_id}`);
  const explanation = page.getByTestId('prediction-explanation');
  await expect(explanation).toContainText(`${scoredName} gives the reference applicant`);
  await expect(explanation.getByTestId('prediction-points')).toContainText(/^\d+ points$/);
  // One row for the model's one input, with a signed movement beside its bar.
  const row = explanation.getByRole('row', { name: /signal_sum_30d/ });
  await expect(row).toContainText(/[+−]\d+\.\d{2}/);

  // What the page shows is what the decision recorded, and it adds up.
  const trace = await request.get(`/v1/decisions/${decision_id}`, { headers: owner.headers });
  const body = (await trace.json()) as {
    nodes: {
      node_id: string;
      output: {
        risk: {
          probability: number;
          points: number;
          baseline: number;
          contributions: Record<string, number>;
        };
      };
    }[];
  };
  const scored = body.nodes.find((node) => node.node_id === 'score');
  if (!scored) throw new Error('the decision recorded no score node');
  const recorded = scored.output.risk;
  const logOdds = Math.log(recorded.probability / (1 - recorded.probability));
  expect(recorded.baseline + recorded.contributions.signal_sum_30d).toBeCloseTo(logOdds, 9);
  // Even odds score 650 and every doubling adds 40.
  expect(recorded.points).toBeCloseTo(650 - (40 / Math.LN2) * logOdds, 6);
  await expect(explanation.getByTestId('prediction-points')).toHaveText(
    `${Math.round(recorded.points)} points`
  );
});
