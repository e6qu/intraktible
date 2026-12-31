// SPDX-License-Identifier: AGPL-3.0-or-later
import { expect, type APIRequestContext } from '@playwright/test';
import { actorKey, type ActorRole } from './actor';

const KEY = 'dev-sandbox-key';

export interface Actor {
  headers: Record<string, string>;
  actor: string;
}

/** A model trained by a governed job, with the evidence its validation must cite. */
export interface GovernedModel {
  modelName: string;
  datasetName: string;
  snapshotId: string;
  artifactId: string;
  evaluation: { report_hash: string; report: { auc: number; brier: number; accuracy: number } };
}

// waitForJob polls the durable modeling job until it reaches a terminal state.
// Snapshot/training/evaluation jobs run over tiny fixtures, so 30s is ample.
export async function waitForJob(
  request: APIRequestContext,
  jobID: string,
  timeoutMs = 30_000
): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const res = await request.get(`/v1/modeling/jobs/${jobID}`, { headers: { 'X-Api-Key': KEY } });
    expect(res.ok()).toBeTruthy();
    const job = (await res.json()) as { state: string; error?: string };
    if (job.state === 'completed') return;
    if (job.state === 'failed' || job.state === 'cancelled') {
      throw new Error(`modeling job ${jobID} ended ${job.state}: ${job.error ?? ''}`);
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error(`modeling job ${jobID} did not complete within ${timeoutMs}ms`);
}

// secondActor mints an independent API key so maker-checker is exercised by two
// real identities, not the sandbox admin approving its own work.
export async function secondActor(
  request: APIRequestContext,
  role: ActorRole,
  suffix: string
): Promise<Actor> {
  const actor = `${role}-${suffix}`;
  const secret = await actorKey(request, actor, role, `modeling-${actor}`);
  return { headers: { 'X-Api-Key': secret }, actor };
}

// trainGovernedModel takes a model the whole governed way: approved source
// contracts, a point-in-time dataset over a small labelled cohort, an immutable
// snapshot, a training job, and an independent evaluation. The model it returns
// has lineage and is neither validated nor approved yet.
export async function trainGovernedModel(
  request: APIRequestContext,
  suffix: string,
  owner: Actor,
  checker: Actor
): Promise<GovernedModel> {
  const entityType = `e2e_cohort_${suffix}`;
  const datasetName = `e2e_dataset_${suffix}`;
  const modelName = `e2e_model_${suffix}`;

  // Governed entity + risk_signal + outcome contracts.
  for (const spec of [
    {
      ref: { kind: 'entity', entity_type: entityType },
      description: 'cohort entity',
      owner_team: 'risk-data-science',
      purposes: ['model_development'],
      compatibility: 'backward',
      additional_properties: false,
      fields: [{ name: 'segment', type: 'string', required: true, classification: 'internal' }],
      quality: { action: 'block', completeness_min: 1 }
    },
    {
      ref: { kind: 'event', entity_type: entityType, event_name: 'risk_signal' },
      description: 'risk signal',
      owner_team: 'risk-data-science',
      purposes: ['model_development'],
      compatibility: 'backward',
      additional_properties: false,
      fields: [{ name: 'amount', type: 'number', classification: 'confidential' }],
      quality: { action: 'block', completeness_min: 1 }
    },
    {
      ref: { kind: 'event', entity_type: entityType, event_name: 'outcome' },
      description: 'realized outcome',
      owner_team: 'credit-operations',
      purposes: ['model_development', 'model_validation'],
      compatibility: 'backward',
      additional_properties: false,
      fields: [
        { name: 'defaulted', type: 'boolean', required: true, classification: 'confidential' }
      ],
      quality: { action: 'block', completeness_min: 1 }
    }
  ]) {
    const defined = await request.post('/v1/modeling/schemas', {
      headers: owner.headers,
      data: spec
    });
    expect(defined.ok()).toBeTruthy();
    const ref = spec.ref as { kind: string; entity_type: string; event_name?: string };
    let path = `/v1/modeling/schemas/${ref.kind}/${ref.entity_type}/versions/1/approval-request`;
    if (ref.event_name) path += `?event_name=${ref.event_name}`;
    const requested = await request.post(path, { headers: owner.headers, data: {} });
    expect(requested.ok()).toBeTruthy();
    const { request_id } = (await requested.json()) as { request_id: string };
    const approved = await request.post(`/v1/modeling/schema-approval/${request_id}/decision`, {
      headers: checker.headers,
      data: { ref, approve: true, reason: 'Contract reviewed.' }
    });
    expect(approved.ok()).toBeTruthy();
  }

  // Define the feature and dataset, then seed a small labelled cohort.
  await request.post('/v1/context/features', {
    headers: owner.headers,
    data: {
      name: 'signal_sum_30d',
      entity_type: entityType,
      event_name: 'risk_signal',
      aggregation: 'sum',
      field: 'amount',
      window_hours: 720
    }
  });
  const dataset = await request.post('/v1/modeling/datasets', {
    headers: owner.headers,
    data: {
      name: datasetName,
      description: 'E2E point-in-time cohort.',
      owner_team: 'risk-data-science',
      entity_type: entityType,
      features: ['signal_sum_30d'],
      label: {
        event_name: 'outcome',
        field: 'defaulted',
        kind: 'binary',
        positive_value: 'true',
        horizon_hours: 48
      },
      segment_fields: ['segment'],
      purpose: 'model_development',
      consent_requirement: { mode: 'not_required' },
      retention_days: 365,
      partitions: { train_bps: 7000, validation_bps: 1500, test_bps: 1500 }
    }
  });
  expect(dataset.ok()).toBeTruthy();

  const signalAt = new Date(Date.now() - 48 * 3600_000).toISOString();
  const outcomeAt = new Date(Date.now() - 12 * 3600_000).toISOString();
  const observationAt = new Date(Date.now() - 24 * 3600_000).toISOString();
  for (let i = 0; i < 10; i++) {
    const id = `E2E-${String(i).padStart(3, '0')}`;
    await request.post('/v1/context/entities', {
      headers: owner.headers,
      data: {
        entity_type: entityType,
        entity_id: id,
        schema_version: 1,
        attributes: { segment: i % 2 === 0 ? 'thin' : 'established' }
      }
    });
    await request.post('/v1/context/events', {
      headers: owner.headers,
      data: {
        entity_type: entityType,
        entity_id: id,
        event_name: 'risk_signal',
        schema_version: 1,
        event_id: `sig-${suffix}-${i}`,
        data: { amount: 20 + i * 7 },
        occurred_at: signalAt
      }
    });
    await request.post('/v1/context/events', {
      headers: owner.headers,
      data: {
        entity_type: entityType,
        entity_id: id,
        event_name: 'outcome',
        schema_version: 1,
        event_id: `out-${suffix}-${i}`,
        data: { defaulted: i % 2 === 0 },
        occurred_at: outcomeAt
      }
    });
  }

  // Build the immutable snapshot and wait for the durable worker to publish it.
  // knowledge_at is captured after the cohort is written so the knowledge-time
  // population includes every entity just created.
  const snapshotRes = await request.post(
    `/v1/modeling/datasets/${datasetName}/versions/1/snapshots`,
    {
      headers: owner.headers,
      data: {
        observation_at: observationAt,
        knowledge_at: new Date().toISOString(),
        idempotency_key: `e2e-snap-${suffix}`
      }
    }
  );
  expect(snapshotRes.ok()).toBeTruthy();
  const snapshot = (await snapshotRes.json()) as { job_id: string; snapshot_id: string };
  await waitForJob(request, snapshot.job_id);

  // Train a deterministic logistic model over the snapshot.
  const trainingRes = await request.post('/v1/modeling/training-jobs', {
    headers: owner.headers,
    data: {
      model_name: modelName,
      snapshot_id: snapshot.snapshot_id,
      runtime: 'intraktible-logistic/v1',
      code_revision: `e2e-notebook@${suffix}`,
      parameters: { iterations: 200, learning_rate: 0.1, folds: 0 },
      seed: 17,
      idempotency_key: `e2e-train-${suffix}`
    }
  });
  expect(trainingRes.ok()).toBeTruthy();
  const training = (await trainingRes.json()) as { job_id: string; artifact_id: string };
  await waitForJob(request, training.job_id);

  // Independent evaluation over the same snapshot.
  const evaluationRes = await request.post('/v1/modeling/evaluation-jobs', {
    headers: owner.headers,
    data: {
      artifact_id: training.artifact_id,
      snapshot_id: snapshot.snapshot_id,
      purpose: 'independent_model_validation',
      options: {},
      idempotency_key: `e2e-eval-${suffix}`
    }
  });
  expect(evaluationRes.ok()).toBeTruthy();
  const evaluation = (await evaluationRes.json()) as { job_id: string; evaluation_id: string };
  await waitForJob(request, evaluation.job_id);

  const evaluationView = await request.get(`/v1/modeling/evaluations/${evaluation.evaluation_id}`, {
    headers: owner.headers
  });
  const evaluationBody = (await evaluationView.json()) as {
    manifest: { report_hash: string; report: { auc: number; brier: number; accuracy: number } };
  };

  return {
    modelName,
    datasetName,
    snapshotId: snapshot.snapshot_id,
    artifactId: training.artifact_id,
    evaluation: evaluationBody.manifest
  };
}
