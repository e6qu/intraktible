// SPDX-License-Identifier: AGPL-3.0-or-later

// API client for the intraktible backend, and the one path the application
// imports it by. Functions take an injectable fetcher so they are unit-testable
// without a browser, and fail loudly on non-2xx responses rather than returning
// partial/empty data. The default fetcher is recordingFetch (api/core.ts), which
// also logs {method, path, status} into the per-navigation recorder that feeds
// each page's "Export for AI" document.
//
// This file only re-exports. The calls live in one module per job under api/,
// in the order the navigation groups them: building (flows, authoring,
// deployment, policies, context, providers, agents, packs), operating
// (decisions, cases, monitoring), models (models, modeling), measuring
// (experiments), governing (compliance, legacy, workspace), and administering
// (session, tenancy).

// --- Domain enums (string-literal unions) ---------------------------------------
// The closed enums that mirror Go one-to-one are GENERATED from the Go consts
// (enums.generated.ts, via `make tsenums`) — the Go enum is the single source of
// truth, so the TS values cannot drift (a drift-check test fails CI otherwise). We
// re-export them here so callers keep importing from `#lib/api`. A typo'd or
// unhandled value fails type-check rather than silently rendering, and exhaustive
// switches use assertNever to flag a missing case at compile time.

export type {
  Disposition,
  RunStatus,
  Variant,
  NodeType,
  Aggregation,
  Role,
  Scope,
  Environment,
  CaseStatus,
  SLAState,
  AgentRunStatus,
  AgentAssistKind,
  AgentReleaseStatus,
  AgentDeploymentStatus,
  AgentToolApprovalMode,
  AgentToolApprovalStatus,
  AgentGraderKind,
  ModelKind,
  PreApprovalStatus,
  DeploymentRequestStatus,
  MonitorOp,
  MonitorMetric,
  ExperimentState,
  ExperimentArmKind,
  ExperimentMetricKind,
  ExperimentDirection,
  ExperimentAnalysisStatus,
  OutcomeKind,
  PopulationJobKind,
  PopulationJobState
} from './enums.generated';
export { ENVIRONMENTS, MONITOR_METRICS, AGGREGATIONS, ROLES, SCOPES } from './enums.generated';

export {
  recordingFetch,
  assertNever,
  type EventAck,
  ApiError,
  isRoleForbidden,
  whenPermitted
} from './api/core';
export * from './api/flows';
export * from './api/authoring';
export * from './api/deployment';
export * from './api/policies';
export * from './api/context';
export * from './api/providers';
export * from './api/agents';
export * from './api/packs';
export * from './api/decisions';
export * from './api/cases';
export * from './api/monitoring';
export * from './api/models';
export * from './api/modeling';
export * from './api/experiments';
export * from './api/compliance';
export * from './api/legacy';
export * from './api/workspace';
export * from './api/session';
export * from './api/tenancy';
