// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, expect, it } from 'vitest';
import type { TrainReport } from '#lib/api';
import {
  DEFAULT_CONTROLS,
  importanceMeasure,
  reportFacts,
  runtimeLabel,
  trainingIdempotencyKey,
  trainingParameters
} from './training';

const logistic: TrainReport = {
  rows: 400,
  positives: 120,
  features: ['utilization'],
  iterations: 200,
  train_log_loss: 0.41234,
  folds: 5,
  cv_auc: 0.8123,
  cv_log_loss: 0.43,
  cv_accuracy: 0.79,
  importance: [{ feature: 'utilization', coefficient: 1.2, importance: 1 }]
};

const boosted: TrainReport = {
  ...logistic,
  iterations: 52,
  trees: 42,
  stopped_early: true,
  validation_rows: 100,
  validation_log_loss: 0.2,
  importance: [{ feature: 'utilization', importance: 1 }]
};

describe('training controls', () => {
  it('sends a runtime only the controls it reads', () => {
    expect(trainingParameters(DEFAULT_CONTROLS)).toEqual({ iterations: 200, learning_rate: 0.1 });
    expect(trainingParameters({ ...DEFAULT_CONTROLS, runtime: 'intraktible-gbm/v1' })).toEqual({
      trees: 100,
      depth: 3,
      min_leaf: 20,
      learning_rate: 0.1
    });
  });

  it('keys a request by everything that makes it a different fit', () => {
    const key = trainingIdempotencyKey('risk', 'snap-1', DEFAULT_CONTROLS);
    expect(trainingIdempotencyKey('risk', 'snap-1', { ...DEFAULT_CONTROLS })).toBe(key);
    // A control the chosen runtime does not read changes nothing about the fit.
    expect(trainingIdempotencyKey('risk', 'snap-1', { ...DEFAULT_CONTROLS, trees: 7 })).toBe(key);
    for (const other of [
      trainingIdempotencyKey('risk', 'snap-2', DEFAULT_CONTROLS),
      trainingIdempotencyKey('risk', 'snap-1', { ...DEFAULT_CONTROLS, iterations: 300 }),
      trainingIdempotencyKey('risk', 'snap-1', {
        ...DEFAULT_CONTROLS,
        runtime: 'intraktible-gbm/v1'
      })
    ]) {
      expect(other).not.toBe(key);
    }
  });
});

describe('reading a training report', () => {
  it('names a runtime, and passes through one it does not know', () => {
    expect(runtimeLabel('intraktible-gbm/v1')).toBe('Gradient-boosted trees');
    expect(runtimeLabel('acme-forest/v2')).toBe('acme-forest/v2');
  });

  it('reports a logistic fit by its iterations', () => {
    expect(reportFacts(logistic)).toEqual([
      { label: 'Rows fitted', value: '400 (120 positive)' },
      { label: 'Iterations', value: '200' },
      { label: 'Training log-loss', value: '0.4123' },
      { label: 'Cross-validated AUC', value: '0.812 over 5 folds' }
    ]);
    expect(importanceMeasure(logistic)).toBe('share of standardized weight');
  });

  it('reports a boosted fit by its trees and where it stopped', () => {
    expect(reportFacts(boosted)).toEqual([
      { label: 'Rows fitted', value: '400 (120 positive)' },
      { label: 'Trees', value: '42, stopped early after 52 rounds' },
      { label: 'Validation log-loss', value: '0.2000 over 100 rows' },
      { label: 'Training log-loss', value: '0.4123' },
      { label: 'Cross-validated AUC', value: '0.812 over 5 folds' }
    ]);
    expect(importanceMeasure(boosted)).toBe('share of split gain');
  });

  it('leaves cross-validation out when none ran', () => {
    const labels = reportFacts({ ...logistic, folds: 0 }).map((fact) => fact.label);
    expect(labels).not.toContain('Cross-validated AUC');
  });
});
