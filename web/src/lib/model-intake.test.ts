// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, expect, it } from 'vitest';
import { canDefineModel, modelOrigin, sandboxOnly, validationArtifact } from './model-intake';

const lineage = {
  training_job_id: 'job-1',
  artifact_id: 'trained-1',
  artifact_hash: 'a'.repeat(64),
  snapshot_id: 'snap-1',
  snapshot_hash: 'b'.repeat(64),
  dataset_name: 'risk',
  dataset_version: 1,
  runtime: 'intraktible-logistic/v1',
  code_revision: 'git:0123456789ab',
  parameters_hash: 'c'.repeat(64),
  seed: 17
};
const source = {
  artifact_id: 'risk-spec-1',
  artifact_hash: 'd'.repeat(64),
  publisher: 'model-ci',
  storage_ref: 'https://artifacts.example.test/risk/1.json',
  checked_at: '2026-07-31T08:00:00Z'
};

describe('model origin', () => {
  it('tells a trained model, an artifact-sourced one, and a hand-authored one apart', () => {
    expect(modelOrigin({ lineage })).toBe('trained');
    expect(modelOrigin({ source })).toBe('artifact');
    expect(modelOrigin({})).toBe('authored');
  });

  it('keeps only the hand-authored model in the sandbox', () => {
    expect(sandboxOnly({})).toBe(true);
    expect(sandboxOnly({ source })).toBe(false);
    expect(sandboxOnly({ lineage })).toBe(false);
  });

  it('names the artifact a validation must cite', () => {
    expect(validationArtifact({ lineage })).toBe('trained-1');
    expect(validationArtifact({ source })).toBe('risk-spec-1');
    expect(validationArtifact({})).toBe('');
  });
});

describe('defining a model from an artifact', () => {
  const spec = {
    origin: 'external',
    format: 'intraktible-model-spec',
    stage: 'registered'
  } as const;

  it('is offered for a model-spec artifact that has not defined one', () => {
    expect(canDefineModel(spec)).toBe(true);
    expect(canDefineModel({ ...spec, stage: 'production' })).toBe(true);
  });

  it('is not offered once it has, or for bytes the platform never reads', () => {
    expect(
      canDefineModel({
        ...spec,
        defined_model: { name: 'risk', defined_by: 'mona', defined_at: '2026-07-31T08:00:00Z' }
      })
    ).toBe(false);
    expect(canDefineModel({ ...spec, format: 'onnx/v1' })).toBe(false);
    expect(canDefineModel({ ...spec, origin: 'platform_trained' })).toBe(false);
    expect(canDefineModel({ ...spec, stage: 'archived' })).toBe(false);
  });
});
