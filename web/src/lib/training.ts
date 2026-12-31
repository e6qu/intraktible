// SPDX-License-Identifier: AGPL-3.0-or-later

// What the modeling page needs to ask for a training job and to read what a fit
// reported: which controls belong to which runtime, and how a report reads for
// each. The rules themselves are the server's; this mirrors them so the form
// offers only what will be accepted.

import type { BinaryEvaluation, TrainingParameters, TrainReport } from '#lib/api';
import type { TrainingRuntime } from '#lib/enums.generated';

export const RUNTIME_LABEL: Record<TrainingRuntime, string> = {
  'intraktible-logistic/v1': 'Logistic regression',
  'intraktible-gbm/v1': 'Gradient-boosted trees'
};

/** One line on what the method is good for, shown under the choice. */
export const RUNTIME_NOTE: Record<TrainingRuntime, string> = {
  'intraktible-logistic/v1':
    'One weight per feature. Reads as a scorecard; cannot express a risk that rises and then falls.',
  'intraktible-gbm/v1':
    'Many shallow trees. Fits thresholds and interactions; stops where the validation rows stop improving, so the dataset needs a test partition to be evaluated on.'
};

/** The label for a runtime name read off an artifact, which may be one this build does not train. */
export function runtimeLabel(runtime: string): string {
  return runtime in RUNTIME_LABEL ? RUNTIME_LABEL[runtime as TrainingRuntime] : runtime;
}

/** What the training form holds: every control, whichever runtime is chosen. */
export interface TrainingControls {
  runtime: TrainingRuntime;
  learningRate: number;
  iterations: number;
  trees: number;
  depth: number;
  minLeaf: number;
  /** Fit a calibration to the validation partition after the fit. */
  calibrate: boolean;
  /** Report points as well as a probability, on the scale below. */
  scale: boolean;
  basePoints: number;
  baseOdds: number;
  pdo: number;
}

export const DEFAULT_CONTROLS: TrainingControls = {
  runtime: 'intraktible-logistic/v1',
  learningRate: 0.1,
  iterations: 200,
  trees: 100,
  depth: 3,
  minLeaf: 20,
  calibrate: false,
  scale: false,
  basePoints: 600,
  baseOdds: 50,
  pdo: 20
};

/** The parameters the chosen runtime reads. The other runtime's controls are left out: the server refuses them. */
export function trainingParameters(controls: TrainingControls): TrainingParameters {
  const parameters = runtimeParameters(controls);
  if (controls.calibrate) parameters.calibrate = true;
  if (controls.scale) {
    parameters.scaling = {
      base_points: controls.basePoints,
      base_odds: controls.baseOdds,
      pdo: controls.pdo
    };
  }
  return parameters;
}

function runtimeParameters(controls: TrainingControls): TrainingParameters {
  switch (controls.runtime) {
    case 'intraktible-logistic/v1':
      return { iterations: controls.iterations, learning_rate: controls.learningRate };
    case 'intraktible-gbm/v1':
      return {
        trees: controls.trees,
        depth: controls.depth,
        min_leaf: controls.minLeaf,
        learning_rate: controls.learningRate
      };
  }
}

/** What a points scale says in words, for the line under its inputs. */
export function scaleSentence(controls: TrainingControls): string {
  return `${controls.basePoints} points at odds of ${controls.baseOdds} to 1 against the labelled event; every doubling of the odds adds ${controls.pdo}.`;
}

/**
 * Which partitions the fit will read, and so which are left to evaluate it on. The
 * boosted runtime and a calibration both read the validation partition.
 */
export function evaluatedOn(controls: TrainingControls): string {
  return controls.runtime === 'intraktible-gbm/v1' || controls.calibrate
    ? 'Evaluated on the test partition only: the fit reads the validation partition.'
    : 'Evaluated on the validation and test partitions.';
}

/**
 * A key that is the same for the same request and different for a different one. The
 * server treats a repeated key as the same job, so a key built from the model and
 * snapshot alone would hand back the logistic job when a boosted one was asked for.
 */
export function trainingIdempotencyKey(
  model: string,
  snapshot: string,
  controls: TrainingControls
): string {
  const parameters = trainingParameters(controls);
  const settings = Object.entries(parameters)
    .map(([name, value]) => `${name}=${JSON.stringify(value)}`)
    .sort()
    .join(',');
  return `ui-training-${model}-${snapshot}-${controls.runtime}-${settings}`;
}

export interface ReportFact {
  label: string;
  value: string;
}

/** The headline facts of a fit, in reading order. */
export function reportFacts(report: TrainReport): ReportFact[] {
  const facts: ReportFact[] = [
    { label: 'Rows fitted', value: `${report.rows} (${report.positives} positive)` }
  ];
  if (report.trees === undefined) {
    facts.push({ label: 'Iterations', value: String(report.iterations) });
  } else {
    facts.push({
      label: 'Trees',
      value: report.stopped_early
        ? `${report.trees}, stopped early after ${report.iterations} rounds`
        : String(report.trees)
    });
  }
  if (report.validation_rows !== undefined && report.validation_log_loss !== undefined) {
    facts.push({
      label: 'Validation log-loss',
      value: `${report.validation_log_loss.toFixed(4)} over ${report.validation_rows} rows`
    });
  }
  facts.push({ label: 'Training log-loss', value: report.train_log_loss.toFixed(4) });
  if (report.calibration) {
    const fit = report.calibration;
    facts.push({
      label: 'Calibration',
      value: `slope ${fit.slope.toFixed(3)}, offset ${fit.offset.toFixed(3)} from ${fit.rows} validation rows`
    });
  }
  if (report.folds > 0) {
    facts.push({
      label: 'Cross-validated AUC',
      value: `${report.cv_auc.toFixed(3)} over ${report.folds} folds`
    });
  }
  return facts;
}

/**
 * How far the model's probabilities are from what happened, on rows nothing was
 * fitted to. A calibrated model is shown beside itself without the calibration.
 */
export function calibrationSentence(report: BinaryEvaluation): string | null {
  if (report.calibration_error === undefined) return null;
  const now = `Calibration error ${report.calibration_error.toFixed(3)}`;
  return report.uncalibrated_calibration_error === undefined
    ? now
    : `${now}, ${report.uncalibrated_calibration_error.toFixed(3)} without the calibration`;
}

/** What the importance column measures for this fit. */
export function importanceMeasure(report: TrainReport): string {
  return report.trees === undefined ? 'share of standardized weight' : 'share of split gain';
}
