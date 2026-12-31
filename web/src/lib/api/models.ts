// SPDX-License-Identifier: AGPL-3.0-or-later

// The model registry: definitions, approval, performance, and drift.

import type { Environment, ModelKind } from '../enums.generated';
import { authHeaders, errorOrStatus, type EventAck, jsonHeaders, recordingFetch } from './core';

export interface ModelValidation {
  version: number;
  dataset?: string;
  metrics?: Record<string, number>;
  validator?: string;
  notes?: string;
  passed: boolean;
  recorded_by?: string;
  recorded_at?: string;
  artifact_id?: string;
  snapshot_id?: string;
  evaluation_hash?: string;
  leakage_passed?: boolean;
  calibration_reviewed?: boolean;
  fairness_reviewed?: boolean;
  threshold_reviewed?: boolean;
}

export interface ModelPendingApproval {
  request_id: string;
  version: number;
  requested_by: string;
  requested_at: string;
}

export interface Model {
  name: string;
  kind: ModelKind;
  spec: unknown;
  owner?: string;
  updated_at: string;
  version?: number;
  approved_version?: number;
  approved_by?: string;
  approved_at?: string;
  pending?: ModelPendingApproval | null;
  validations?: ModelValidation[];
  lineage?: {
    training_job_id: string;
    artifact_id: string;
    artifact_hash: string;
    snapshot_id: string;
    snapshot_hash: string;
    dataset_name: string;
    dataset_version: number;
    runtime: string;
    code_revision: string;
    parameters_hash: string;
    seed: number;
  };
  /**
   * Set when the version's spec was read from a registered external artifact. A
   * version with neither lineage nor source was defined by hand and serves the
   * sandbox only.
   */
  source?: {
    artifact_id: string;
    artifact_hash: string;
    publisher: string;
    storage_ref: string;
    checked_at: string;
  };
  retired_version?: number;
  retired_by?: string;
  retired_at?: string;
  retire_reason?: string;
}

// modelApproved mirrors the backend's Approved(): the current version is the one a
// checker signed off on.
export function modelApproved(m: Model): boolean {
  return (
    (m.version ?? 0) > 0 && m.approved_version === m.version && m.retired_version !== m.version
  );
}

// requestModelApproval proposes a model's current version for four-eyes review (maker).
export async function requestModelApproval(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<{ request_id: string }> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/approval-request`, {
    method: 'POST',
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'request model approval');
  }
  return (await res.json()) as { request_id: string };
}

// approveModel / rejectModel are the checker side (a different actor than the maker).
export async function approveModel(
  key: string,
  name: string,
  requestId: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/approve`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ request_id: requestId, reason })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'approve model');
  }
}

export async function rejectModel(
  key: string,
  name: string,
  requestId: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/reject`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ request_id: requestId, reason })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'reject model');
  }
}

// recordModelValidation attaches validation evidence to the model's current version.
export async function recordModelValidation(
  key: string,
  name: string,
  body: {
    dataset: string;
    metrics: Record<string, number>;
    notes: string;
    passed: boolean;
    artifact_id?: string;
    snapshot_id?: string;
    evaluation_hash?: string;
    leakage_passed?: boolean;
    calibration_reviewed?: boolean;
    fairness_reviewed?: boolean;
    threshold_reviewed?: boolean;
  },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/validation`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'record model validation');
  }
}

export async function retireModel(
  key: string,
  name: string,
  reason: string,
  fetcher: typeof fetch = recordingFetch
): Promise<EventAck> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/retire`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ reason })
  });
  if (!res.ok) return errorOrStatus(res, 'retire model');
  return (await res.json()) as EventAck;
}

export async function listModels(
  key: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Model[]> {
  const res = await fetcher('/v1/models', { headers: authHeaders(key) });
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/models');
  }
  return ((await res.json()) as { models: Model[] }).models ?? [];
}

export async function defineModel(
  key: string,
  body: { name: string; spec: unknown },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher('/v1/models', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/models');
  }
}

export interface FeatureImportance {
  feature: string;
  /** The raw-space logistic coefficient; absent for a model that has none. */
  coefficient?: number;
  /** Share of the total, 0 to 1: of standardized weight (logistic) or of split gain (boosted). */
  importance: number;
}

export interface TrainReport {
  rows: number;
  positives: number;
  features: string[];
  /** Gradient-descent steps of a logistic fit, or boosting rounds of a boosted one. */
  iterations: number;
  train_log_loss: number;
  /** Folds that were scored; 0 when cross-validation did not run. */
  folds: number;
  cv_auc: number;
  cv_log_loss: number;
  cv_accuracy: number;
  importance: FeatureImportance[];
  /** Boosted fits only: trees in the published model. */
  trees?: number;
  /** Boosted fits only: rows that decided where boosting stopped. */
  validation_rows?: number;
  validation_log_loss?: number;
  /** Boosted fits only: fewer trees were kept than were asked for. */
  stopped_early?: boolean;
  /** Present when the fit was followed by a calibration on the validation partition. */
  calibration?: {
    rows: number;
    slope: number;
    offset: number;
    log_loss_before: number;
    log_loss_after: number;
  };
}

export interface TrainRow {
  features: Record<string, number>;
  label: number; // 0 or 1
}

// trainModel fits a logistic model from a labelled dataset, defines it under name, and
// returns the training report (cross-validated metrics + feature importance).
export async function trainModel(
  key: string,
  body: {
    name: string;
    dataset: TrainRow[];
    options?: { iterations?: number; learning_rate?: number; l2?: number; folds?: number };
  },
  fetcher: typeof fetch = recordingFetch
): Promise<TrainReport> {
  const res = await fetcher('/v1/models/train', {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/models/train');
  }
  return ((await res.json()) as { report: TrainReport }).report;
}

/** One group of an input's values, and the share of each population that fell in it. */
export interface FeatureBin {
  /** The value the group ends at; absent for the last group, which has no upper end. */
  upper?: number;
  baseline_share: number;
  share: number;
}

export interface FeatureDrift {
  feature: string;
  /** Observations of the input in the reported window. */
  count: number;
  baseline_count: number;
  /** Population stability index over bins; absent when the window holds no observations. */
  psi?: number;
  /**
   * The index sampling alone reaches one time in twenty for these counts and groups;
   * absent when either side has too few observations to judge.
   */
  psi_noise?: number;
  bins: FeatureBin[];
  /** A psi above 0.25 and above psi_noise. */
  drifting: boolean;
  // The moments describe the two distributions; they do not decide drifting.
  mean: number;
  std: number;
  baseline_mean: number;
  baseline_std: number;
  mean_shift: number;
  var_ratio: number;
}

export interface ModelDrift {
  model: string;
  model_version?: number;
  count: number;
  hist: number[];
  window_days: number;
  has_baseline: boolean;
  psi?: number;
  /** As FeatureDrift.psi_noise, for the prediction distribution. */
  psi_noise?: number;
  threshold?: number;
  /** The psi is past the threshold and past psi_noise. */
  firing: boolean;
  alerting: boolean;
  /**
   * This version of the model has recorded what it was scored on. A logistic or boosted
   * model does from its first prediction; an expression or external model never does.
   */
  inputs_recorded: boolean;
  /** False when the baseline was captured before any inputs were recorded. */
  has_input_baseline: boolean;
  /** Each input against the baseline over the same window, the furthest moved first. */
  features?: FeatureDrift[];
}

export interface Calibration {
  bucket: number;
  predicted: number;
  actual: number;
  count: number;
}

export interface ModelPerformance {
  model: string;
  model_version?: number;
  outcome_key?: string;
  node_id?: string;
  environment?: Environment;
  experiment_id?: string;
  cohort?: number;
  arm?: string;
  count: number;
  positives: number;
  excluded_actuals?: number;
  accuracy: number;
  brier: number;
  auc: number;
  calibration: Calibration[];
}

export interface ModelPerformanceFilter {
  outcome_key?: string;
  node_id?: string;
  environment?: Environment;
  experiment_id?: string;
  cohort?: number;
  arm?: string;
}

export async function getModelPerformance(
  key: string,
  name: string,
  filter: ModelPerformanceFilter = {},
  fetcher: typeof fetch = recordingFetch
): Promise<ModelPerformance> {
  const query = new URLSearchParams();
  if (filter.outcome_key) query.set('outcome_key', filter.outcome_key);
  if (filter.node_id) query.set('node_id', filter.node_id);
  if (filter.environment) query.set('env', filter.environment);
  if (filter.experiment_id) query.set('experiment', filter.experiment_id);
  if (filter.cohort) query.set('cohort', String(filter.cohort));
  if (filter.arm) query.set('arm', filter.arm);
  const suffix = query.size ? `?${query}` : '';
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/performance${suffix}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, `GET /v1/models/${name}/performance`);
  }
  return (await res.json()) as ModelPerformance;
}

// recordModelOutcome reconciles a realized label with an immutable prediction.
// Probability and model version are recovered by the backend from the decision trace.
export async function recordModelOutcome(
  key: string,
  name: string,
  body: { label: number; decision_id: string; node_id?: string },
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/outcomes`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify(body)
  });
  if (!res.ok) {
    return errorOrStatus(res, `POST /v1/models/${name}/outcomes`);
  }
}

export async function modelDrift(
  key: string,
  name: string,
  windowDays = 0,
  fetcher: typeof fetch = recordingFetch
): Promise<ModelDrift> {
  const q = windowDays > 0 ? `?window=${windowDays}d` : '';
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/drift${q}`, {
    headers: authHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'GET model drift');
  }
  return (await res.json()) as ModelDrift;
}

export async function setModelMonitor(
  key: string,
  name: string,
  threshold: number,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/monitor`, {
    method: 'POST',
    headers: jsonHeaders(key),
    body: JSON.stringify({ threshold })
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST model monitor');
  }
}

export async function captureModelBaseline(
  key: string,
  name: string,
  fetcher: typeof fetch = recordingFetch
): Promise<void> {
  const res = await fetcher(`/v1/models/${encodeURIComponent(name)}/baseline`, {
    method: 'POST',
    headers: jsonHeaders(key)
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST model baseline');
  }
}
