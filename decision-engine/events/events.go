// SPDX-License-Identifier: AGPL-3.0-or-later

// Package events defines the Decision Engine's event payloads and the flow data
// model they carry. A flow is a versioned DAG of typed nodes; publishing a
// version appends an immutable event, so the full edit history is replayable.
package events

import (
	"encoding/json"
	"time"
)

// StreamFlows is the event stream for flow lifecycle (creation, version publish).
const StreamFlows = "decision.flows"

// StreamModels is the event stream for the predictive-model registry.
const StreamModels = "decision.models"

// Model registry + drift event types.
const (
	TypeModelDefined          = "decision.model.defined"
	TypeModelBaselineCaptured = "decision.model.baseline_captured"
	TypeModelMonitorSet       = "decision.model.monitor_set"
	// Drift alert-transition events: the model-drift scheduler records the ok→firing
	// edge (Alerted) and the firing→ok edge (Resolved) so a steadily-drifting model
	// is pushed to webhooks once, not every tick — mirroring the flow monitor.
	TypeModelDriftAlerted  = "decision.model.drift_alerted"
	TypeModelDriftResolved = "decision.model.drift_resolved"
	// Model governance (four-eyes) + validation evidence. A model version is the count
	// of ModelDefined events for a name; approval is granted to a specific version and
	// a redefine (new version) invalidates a prior approval — the same "changed logic
	// must be re-reviewed" rule flows already follow.
	TypeModelApprovalRequested  = "decision.model.approval_requested"
	TypeModelApprovalApproved   = "decision.model.approval_approved"
	TypeModelApprovalRejected   = "decision.model.approval_rejected"
	TypeModelValidationRecorded = "decision.model.validation_recorded"
	TypeModelRetired            = "decision.model.retired"
	// TypeModelOutcomeRecorded records a realized ground-truth label for a prediction a
	// model made, so live performance (calibration, accuracy, Brier, realized AUC) is
	// measured against actuals — not inferred from the prediction distribution alone.
	TypeModelOutcomeRecorded = "decision.model.outcome_recorded"
)

// ModelRetired removes the current version from serving eligibility while
// retaining its complete lineage and evidence.
type ModelRetired struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Reason  string `json:"reason"`
}

// ModelOutcomeRecorded reconciles one recorded Predict-node observation with the
// outcome that later materialized. Probability and ModelVersion are recovered from
// the immutable decision trace, never supplied by the caller. DecisionID + NodeID
// are mandatory lineage and uniquely identify the observation.
type ModelOutcomeRecorded struct {
	Name         string  `json:"name"`
	ModelVersion int     `json:"model_version,omitempty"`
	Probability  float64 `json:"probability"`
	Label        float64 `json:"label"`
	DecisionID   string  `json:"decision_id,omitempty"`
	NodeID       string  `json:"node_id,omitempty"`
}

// ModelMonitorSet sets (Threshold > 0) or clears (Threshold <= 0) the PSI drift
// threshold a model alerts on.
type ModelMonitorSet struct {
	Name      string  `json:"name"`
	Threshold float64 `json:"threshold"`
}

// ModelDriftAlerted records that a model's PSI crossed its threshold (and the
// drift was pushed to webhooks). PSI/Threshold are captured for the audit trail.
type ModelDriftAlerted struct {
	Name      string  `json:"name"`
	PSI       float64 `json:"psi"`
	Threshold float64 `json:"threshold"`
}

// ModelDriftResolved records that a previously-alerting model's PSI fell back
// under its threshold.
type ModelDriftResolved struct {
	Name string `json:"name"`
}

// ModelDefined registers a named predictive model. Spec is the opaque, kind-specific
// model definition (logistic | gbm | expression | external), validated by the models package.
type ModelDefined struct {
	Name     string               `json:"name"`
	Spec     json.RawMessage      `json:"spec"`
	Lineage  *ModelLineage        `json:"lineage,omitempty"`
	Training *TrainingPublication `json:"training,omitempty"`
	Source   *ArtifactSource      `json:"source,omitempty"`
}

// ArtifactSource pins a model to the registered external artifact its spec was
// read from. The platform fetched the bytes at StorageRef, found the hash the
// registration claims, and parsed them as the spec; none of it is the caller's.
type ArtifactSource struct {
	ArtifactID   string    `json:"artifact_id"`
	ArtifactHash string    `json:"artifact_hash"`
	Publisher    string    `json:"publisher"`
	StorageRef   string    `json:"storage_ref"`
	CheckedAt    time.Time `json:"checked_at"`
}

// ModelLineage pins a trained model to its exact source-to-artifact chain.
type ModelLineage struct {
	TrainingJobID  string `json:"training_job_id"`
	ArtifactID     string `json:"artifact_id"`
	ArtifactHash   string `json:"artifact_hash"`
	SnapshotID     string `json:"snapshot_id"`
	SnapshotHash   string `json:"snapshot_hash"`
	DatasetName    string `json:"dataset_name"`
	DatasetVersion int    `json:"dataset_version"`
	Runtime        string `json:"runtime"`
	CodeRevision   string `json:"code_revision"`
	ParametersHash string `json:"parameters_hash"`
	Seed           int64  `json:"seed"`
}

// TrainingPublication is the signed artifact evidence carried on the same
// immutable fact that registers the model and completes its training job.
type TrainingPublication struct {
	Attempt          int             `json:"attempt"`
	Signature        string          `json:"signature"`
	PublicKey        string          `json:"public_key"`
	StorageRef       string          `json:"storage_ref"`
	ModelSpecHash    string          `json:"model_spec_hash"`
	TrainingReport   json.RawMessage `json:"training_report"`
	EvaluationReport json.RawMessage `json:"evaluation_report"`
	EvaluationHash   string          `json:"evaluation_hash"`
	PublishedAt      time.Time       `json:"published_at"`
}

// ModelApprovalRequested proposes a model version for review (the maker side of
// four-eyes). Version pins the definition being submitted so a redefine after the
// request makes it stale.
type ModelApprovalRequested struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
}

// ModelApprovalApproved records a checker approving a pending model-approval request.
// The approver must differ from both the requester and the version's author.
type ModelApprovalApproved struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	Reason    string `json:"reason,omitempty"`
}

// ModelApprovalRejected records a checker rejecting a pending model-approval request.
type ModelApprovalRejected struct {
	RequestID string `json:"request_id"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	Reason    string `json:"reason,omitempty"`
}

// ModelValidationRecorded attaches independent validation evidence to a model
// version: the dataset it was validated on, named metrics (e.g. auc, ks), the
// validator, notes, and whether it passed. Validator is derived from the event actor
// at the command boundary rather than trusted from request data. A current-version
// passing record is required before four-eyes approval.
type ModelValidationRecorded struct {
	Name                string             `json:"name"`
	Version             int                `json:"version"`
	Dataset             string             `json:"dataset,omitempty"`
	Metrics             map[string]float64 `json:"metrics,omitempty"`
	Validator           string             `json:"validator,omitempty"`
	Notes               string             `json:"notes,omitempty"`
	Passed              bool               `json:"passed"`
	ArtifactID          string             `json:"artifact_id,omitempty"`
	SnapshotID          string             `json:"snapshot_id,omitempty"`
	EvaluationHash      string             `json:"evaluation_hash,omitempty"`
	LeakagePassed       bool               `json:"leakage_passed,omitempty"`
	CalibrationReviewed bool               `json:"calibration_reviewed,omitempty"`
	FairnessReviewed    bool               `json:"fairness_reviewed,omitempty"`
	ThresholdReviewed   bool               `json:"threshold_reviewed,omitempty"`
}

// ModelBaselineCaptured snapshots a model's current prediction-probability
// distribution as the reference that drift (PSI) is measured against.
type ModelBaselineCaptured struct {
	Name string `json:"name"`
}

// Flow lifecycle event types.
const (
	TypeFlowCreated = "decision.flow.created"
	// TypeFlowDetailsSet updates a flow's mutable details (name/description);
	// the slug and version history are immutable and never travel on it.
	TypeFlowDetailsSet       = "decision.flow.details_set"
	TypeFlowVersionPublished = "decision.flow.version_published"
	TypeFlowVersionDeployed  = "decision.flow.version_deployed"
	// Maker-checker (four-eyes) change control on deployments.
	TypeDeploymentRequested = "decision.flow.deployment_requested"
	TypeDeploymentApproved  = "decision.flow.deployment_approved"
	TypeDeploymentRejected  = "decision.flow.deployment_rejected"
	// Instant rollback + scheduled/time-boxed deploys.
	TypeFlowVersionRolledBack   = "decision.flow.version_rolled_back"
	TypeDeployScheduled         = "decision.flow.deploy_scheduled"
	TypeDeployScheduleActivated = "decision.flow.deploy_schedule_activated"
	TypeDeployScheduleReverted  = "decision.flow.deploy_schedule_reverted"
	TypeDeployScheduleCanceled  = "decision.flow.deploy_schedule_canceled"
	TypePromotionPolicySet      = "decision.flow.promotion_policy_set"
	// TypeShadowSet assigns (or clears) a per-environment shadow version: a
	// candidate evaluated alongside live decisions for divergence analysis.
	TypeShadowSet = "decision.flow.shadow_set"
	// TypeSLOSet records a flow's service-level objectives (success-rate + latency
	// targets) used to report attainment and error-budget burn.
	TypeSLOSet = "decision.flow.slo_set"
)

// MaxSLOWindowDays bounds a flow's rolling SLO window — and the daily history the
// metrics projection retains, since the window can't reach past what is kept.
const MaxSLOWindowDays = 90

// SLOConfig is a flow's service-level objectives. SuccessTarget is the minimum
// acceptable fraction of decisions that complete (vs fail), in [0,1] — e.g. 0.99.
// LatencyTargetMS is the maximum acceptable average decision latency in ms (0 =
// no latency objective). A zero SuccessTarget means no availability objective.
// WindowDays measures attainment over a rolling window of the most recent N days
// (0 = all-time, so a long-lived flow's recent breach isn't diluted by its history);
// capped at MaxSLOWindowDays.
type SLOConfig struct {
	SuccessTarget   float64 `json:"success_target"`
	LatencyTargetMS int64   `json:"latency_target_ms"`
	WindowDays      int     `json:"window_days"`
}

// SLOSet records a flow's service-level objectives.
type SLOSet struct {
	FlowID string    `json:"flow_id"`
	SLO    SLOConfig `json:"slo"`
}

// ShadowSet assigns the shadow version for one environment (Version 0 clears it).
type ShadowSet struct {
	FlowID      string `json:"flow_id"`
	Environment string `json:"environment"`
	Version     int    `json:"version"`
}

// NodeType enumerates the node kinds in the MVP palette (PLAN.md §4.1). Input
// and Output bound the graph; the rest carry per-type config evaluated at decide
// time once the execution runtime lands.
type NodeType string

// The MVP node palette.
const (
	NodeInput         NodeType = "input"
	NodeRule          NodeType = "rule"
	NodeSplit         NodeType = "split"
	NodeAssignment    NodeType = "assignment"
	NodeScorecard     NodeType = "scorecard"
	NodeDecisionTable NodeType = "decision_table"
	NodeMatrix2D      NodeType = "2d_matrix"
	NodeCode          NodeType = "code"
	NodeAI            NodeType = "ai"
	NodeConnect       NodeType = "connect"
	NodePredict       NodeType = "predict"
	NodeManualReview  NodeType = "manual_review"
	NodeReason        NodeType = "reason"
	NodeOutput        NodeType = "output"
	// NodeSubflow is an authoring-only reference to an immutable reusable
	// component version. The authoring compiler expands it into ordinary runtime
	// nodes before FlowVersionPublished.Graph is recorded; the decision
	// interpreter therefore never executes a mutable component lookup.
	NodeSubflow NodeType = "subflow"
)

// Node is one vertex of a flow graph. Config is opaque per-type configuration,
// validated by each node engine at decide time (not by the graph structure).
// Position is the builder's saved canvas coordinate; the execution runtime never
// reads it, but persisting it keeps a flow's layout stable across edits/reloads.
// Lane is the swimlane the node belongs to (e.g. "Automated", "Underwriting") —
// also presentation/organizational, ignored by the runtime.
type Node struct {
	ID       string          `json:"id"`
	Type     NodeType        `json:"type"`
	Name     string          `json:"name,omitempty"`
	Config   json.RawMessage `json:"config,omitempty"`
	Position *NodePosition   `json:"position,omitempty"`
	Lane     string          `json:"lane,omitempty"`
}

// NodePosition is a node's saved x/y on the builder canvas (presentation only).
type NodePosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Edge is a directed connection between two nodes. Branch labels a conditional
// outgoing edge (e.g. "yes"/"no" for a Split); empty for unconditional flow.
type Edge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Branch string `json:"branch,omitempty"`
}

// Graph is the node/edge structure of one flow version. It is the unit that the
// execution runtime walks and that the builder UI renders.
type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

// FlowDependency pins one reusable component version used to compile a
// published flow. ComponentID is the stable registry identity; Version and Etag
// prove the exact immutable content used.
type FlowDependency struct {
	ComponentID string `json:"component_id"`
	Version     int    `json:"version"`
	Etag        string `json:"etag"`
}

// FlowCreated records a new (empty, unversioned) flow. Slug is the stable,
// URL-safe identifier used in the decide path; it is unique per tenant.
// Description is optional prose about what the flow decides; events recorded
// before the field existed simply decode it as "".
type FlowCreated struct {
	FlowID      string `json:"flow_id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// FlowDetailsSet records a flow's mutable details (name + description) in full:
// the command resolves the caller's partial update against the current values,
// so the event — and therefore the projection — never has to branch on which
// field changed.
type FlowDetailsSet struct {
	FlowID      string `json:"flow_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// FlowVersionPublished records an immutable flow version. Version is monotonic
// per flow (1, 2, …); Etag is the content hash of (Graph, InputSchema), so an
// identical republish is detectable. InputSchema is the per-flow decide contract
// (JSON Schema), stored opaquely until schema validation lands.
type FlowVersionPublished struct {
	FlowID      string          `json:"flow_id"`
	Version     int             `json:"version"`
	Etag        string          `json:"etag"`
	Graph       Graph           `json:"graph"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	// SourceGraph is the author-facing graph before reusable subflows were
	// expanded. It is absent on pre-E4 and direct runtime-only publications.
	SourceGraph   *Graph           `json:"source_graph,omitempty"`
	Dependencies  []FlowDependency `json:"dependencies,omitempty"`
	ChangeSetID   string           `json:"changeset_id,omitempty"`
	DraftID       string           `json:"draft_id,omitempty"`
	DraftRevision int              `json:"draft_revision,omitempty"`
}

// FlowVersionDeployed records which version is live in an environment, optionally
// with an A/B challenger version receiving ChallengerPct percent of decisions.
type FlowVersionDeployed struct {
	FlowID            string `json:"flow_id"`
	Environment       string `json:"environment"`
	Version           int    `json:"version"`
	ChallengerVersion int    `json:"challenger_version,omitempty"`
	ChallengerPct     int    `json:"challenger_pct,omitempty"`
}

// DeploymentRequested proposes a deployment for review (maker-checker). The
// proposer is the envelope actor; production deployments must go through this.
type DeploymentRequested struct {
	RequestID         string     `json:"request_id"`
	FlowID            string     `json:"flow_id"`
	Environment       string     `json:"environment"`
	Version           int        `json:"version"`
	ChallengerVersion int        `json:"challenger_version,omitempty"`
	ChallengerPct     int        `json:"challenger_pct,omitempty"`
	At                *time.Time `json:"at,omitempty"`
	Until             *time.Time `json:"until,omitempty"`
}

// DeploymentApproved records that a proposed deployment was approved by a
// different user (the checker, the envelope actor) — and is the event that
// actually deploys the version.
type DeploymentApproved struct {
	RequestID         string `json:"request_id"`
	FlowID            string `json:"flow_id"`
	Environment       string `json:"environment"`
	Version           int    `json:"version"`
	ChallengerVersion int    `json:"challenger_version,omitempty"`
	ChallengerPct     int    `json:"challenger_pct,omitempty"`
	Reason            string `json:"reason,omitempty"` // the approver's note (explanation)
	// ScheduleID is set only for an approved future deployment. In that case this
	// single approval event creates the schedule; it does not make the version live.
	ScheduleID string     `json:"schedule_id,omitempty"`
	At         *time.Time `json:"at,omitempty"`
	Until      *time.Time `json:"until,omitempty"`
}

// DeploymentRejected records that a proposed deployment was rejected.
type DeploymentRejected struct {
	RequestID string `json:"request_id"`
	FlowID    string `json:"flow_id"`
	Reason    string `json:"reason,omitempty"`
}

// FlowVersionRolledBack records an instant rollback: the environment is reverted to
// FromVersion's predecessor (Version), a previously-live version. Distinct from a
// deploy so the audit trail shows the revert explicitly. It deploys Version with no
// challenger (a rollback returns to a single known-good version).
type FlowVersionRolledBack struct {
	FlowID      string `json:"flow_id"`
	Environment string `json:"environment"`
	Version     int    `json:"version"`      // the version made live again
	FromVersion int    `json:"from_version"` // the version it replaced (for the trail)
}

// DeployScheduled records a future deployment: at At the Version goes live in
// Environment; if Until is set, the deploy is time-boxed and auto-reverts after it.
type DeployScheduled struct {
	ScheduleID  string     `json:"schedule_id"`
	FlowID      string     `json:"flow_id"`
	Environment string     `json:"environment"`
	Version     int        `json:"version"`
	At          time.Time  `json:"at"`
	Until       *time.Time `json:"until,omitempty"`
}

// DeployScheduleActivated marks a scheduled deploy as activated (so it is not
// re-activated), recording PriorVersion — the version that was live before — so a
// time-boxed schedule can revert to it.
type DeployScheduleActivated struct {
	ScheduleID   string `json:"schedule_id"`
	FlowID       string `json:"flow_id"`
	Environment  string `json:"environment,omitempty"`
	Version      int    `json:"version,omitempty"`
	PriorVersion int    `json:"prior_version"`
}

// DeployScheduleReverted atomically marks a time-boxed schedule as reverted and,
// when Version is non-zero, restores the version that was live before activation.
type DeployScheduleReverted struct {
	ScheduleID  string `json:"schedule_id"`
	FlowID      string `json:"flow_id"`
	Environment string `json:"environment,omitempty"`
	Version     int    `json:"version,omitempty"`
	FromVersion int    `json:"from_version,omitempty"`
	// Superseded closes the schedule without restoring Version because a newer
	// deployment already replaced the scheduled version. This prevents an expired
	// window from overwriting an operator's later deliberate deployment.
	Superseded bool `json:"superseded,omitempty"`
}

// DeployScheduleCanceled cancels a pending schedule or atomically closes an active
// one. Active cancellations restore Version (the captured prior version) unless a
// newer deployment superseded the scheduled FromVersion.
type DeployScheduleCanceled struct {
	ScheduleID  string `json:"schedule_id"`
	FlowID      string `json:"flow_id"`
	Environment string `json:"environment,omitempty"`
	Version     int    `json:"version,omitempty"`
	FromVersion int    `json:"from_version,omitempty"`
	Active      bool   `json:"active,omitempty"`
	Superseded  bool   `json:"superseded,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// PromotionStagePolicy is the gate applied when promoting into one target
// environment.
type PromotionStagePolicy struct {
	RequireAssertions       bool `json:"require_assertions"`
	RequireNoFiringMonitors bool `json:"require_no_firing_monitors"`
	AllowForce              bool `json:"allow_force"`
	RequireReview           bool `json:"require_review"`
}

// PromotionPolicySet records a flow's per-stage promotion gate policy.
type PromotionPolicySet struct {
	FlowID string                          `json:"flow_id"`
	Policy map[string]PromotionStagePolicy `json:"policy"`
}
