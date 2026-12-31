// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, expect, it } from 'vitest';
import { explanations, percent, signed } from './prediction';

describe('reading a recorded prediction', () => {
  it('orders what moved the applicant by how far, and reads the reference off the baseline', () => {
    const [explanation] = explanations({
      risk: {
        model: 'credit-risk',
        score: 3.1,
        probability: 0.9569,
        points: 510.55,
        baseline: 0,
        contributions: { tenure: -0.2, utilization: 1.6, inquiries: 0.2, age_of_file: 0 }
      }
    });
    expect(explanation.output).toBe('risk');
    expect(explanation.model).toBe('credit-risk');
    expect(explanation.points).toBe(510.55);
    expect(explanation.referenceProbability).toBe(0.5);
    expect(explanation.contributions.map((row) => row.feature)).toEqual([
      'utilization',
      'inquiries',
      'tenure',
      'age_of_file'
    ]);
  });

  it('leaves out a prediction the model did not explain', () => {
    expect(
      explanations({
        fraud: { model: 'vendor-fraud', score: 0.2, probability: 0.2 },
        rule: { model: 'expr', score: 12 }
      })
    ).toEqual([]);
    expect(explanations(undefined)).toEqual([]);
    expect(explanations('high')).toEqual([]);
  });

  it('keeps an explained prediction with no points', () => {
    const [explanation] = explanations({
      risk: { model: 'flat', score: 0, probability: 0.5, baseline: 0, contributions: {} }
    });
    expect(explanation.points).toBeUndefined();
    expect(explanation.contributions).toEqual([]);
  });

  it('writes a movement with its sign', () => {
    expect(signed(1.6)).toBe('+1.60');
    expect(signed(-0.204)).toBe('−0.20');
    expect(signed(0)).toBe('0.00');
    expect(percent(0.9569)).toBe('95.7%');
  });
});
