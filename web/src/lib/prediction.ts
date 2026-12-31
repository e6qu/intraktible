// SPDX-License-Identifier: AGPL-3.0-or-later

// Reading what a Predict node recorded. A model that can explain itself records,
// with each prediction, the log-odds of a reference applicant (the baseline) and
// what each input moved this applicant by; together they are the log-odds of the
// probability the decision was made on. This turns that record into rows to show.

export interface Contribution {
  feature: string;
  /** Change in the log-odds of the modeled event: above zero raises its probability. */
  value: number;
}

export interface Explanation {
  /** The key the prediction was written under: predict.<output>. */
  output: string;
  /** The model that scored it, which the engine records beside the prediction. */
  model: string;
  probability: number;
  points?: number;
  /** The probability the model gives the reference applicant. */
  referenceProbability: number;
  /** Largest movement first; ties by name. */
  contributions: Contribution[];
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function sigmoid(z: number): number {
  return 1 / (1 + Math.exp(-z));
}

/**
 * The explained predictions in a Predict node's output. A prediction the model did
 * not explain (an expression, an external model, a tree written by hand) is left
 * out: it has no contributions, which is not the same as contributions of zero.
 */
export function explanations(output: unknown): Explanation[] {
  if (!isRecord(output)) return [];
  const found: Explanation[] = [];
  for (const [key, prediction] of Object.entries(output)) {
    if (!isRecord(prediction)) continue;
    const { baseline, contributions, probability, points, model } = prediction;
    if (
      typeof baseline !== 'number' ||
      typeof probability !== 'number' ||
      typeof model !== 'string' ||
      !isRecord(contributions)
    )
      continue;
    const rows: Contribution[] = [];
    for (const [feature, value] of Object.entries(contributions)) {
      if (typeof value === 'number') rows.push({ feature, value });
    }
    rows.sort(
      (a, b) => Math.abs(b.value) - Math.abs(a.value) || a.feature.localeCompare(b.feature)
    );
    found.push({
      output: key,
      model,
      probability,
      points: typeof points === 'number' ? points : undefined,
      referenceProbability: sigmoid(baseline),
      contributions: rows
    });
  }
  return found.sort((a, b) => a.output.localeCompare(b.output));
}

/** A movement in log-odds with its sign always shown. */
export function signed(value: number): string {
  if (value === 0) return '0.00';
  return `${value > 0 ? '+' : '−'}${Math.abs(value).toFixed(2)}`;
}

export function percent(probability: number): string {
  return `${(probability * 100).toFixed(1)}%`;
}
