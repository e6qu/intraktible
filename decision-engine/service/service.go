// SPDX-License-Identifier: AGPL-3.0-or-later

// Package service is the Decision Engine's HTTP surface (imperative shell): flow
// management endpoints wiring the command write side and the flows read model.
package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/intraktible/decision-engine/analytics"
	"github.com/e6qu/intraktible/decision-engine/assertions"
	"github.com/e6qu/intraktible/decision-engine/command"
	"github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/decision-engine/grants"
	"github.com/e6qu/intraktible/decision-engine/history"
	"github.com/e6qu/intraktible/decision-engine/legacy"
	"github.com/e6qu/intraktible/decision-engine/models"
	"github.com/e6qu/intraktible/decision-engine/monitor"
	"github.com/e6qu/intraktible/decision-engine/policy"
	"github.com/e6qu/intraktible/decision-engine/preapproval"
	"github.com/e6qu/intraktible/decision-engine/schedule"
	"github.com/e6qu/intraktible/decision-engine/shadow"
	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/entity"
	"github.com/e6qu/intraktible/platform/erasure"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/openapi"
	"github.com/e6qu/intraktible/platform/privacy"
	"github.com/e6qu/intraktible/platform/store"
)

// AICompleter is the LLM seam the authoring copilot uses. Complete is a plain text
// completion; CompleteJSON requests a structured response conforming to a JSON Schema
// (used to generate an applyable flow graph). The port lives here so the engine never
// imports the AI provider directly; the composition root supplies an adapter.
type AICompleter interface {
	Complete(ctx context.Context, system, prompt string) (string, error)
	CompleteJSON(ctx context.Context, system, prompt string, schema json.RawMessage) (json.RawMessage, error)
}

// Service wires flow commands, the decide runtime, and the read models to HTTP.
type Service struct {
	cmd     *command.Handler
	decide  *command.DecideHandler
	pa      *preapproval.Handler
	store   store.Store
	eraser  *erasure.Vault
	copilot AICompleter
}

// New builds the service. The pre-approval handler is shared with the standalone
// pre-approval service so a batch run can promote approved entities into grants.
func New(cmd *command.Handler, decide *command.DecideHandler, pa *preapproval.Handler, st store.Store) *Service {
	return &Service{cmd: cmd, decide: decide, pa: pa, store: st}
}

// UseEraser enables unsealing of a decision record's crypto-shredded PII fields
// at the read boundary (sealed at decide time under the entity subject; shown
// "[erased]" once the subject is erased).
func (s *Service) UseEraser(v *erasure.Vault) { s.eraser = v }

// UseCopilot enables the authoring copilot endpoints (explain / suggest), backed by
// the given LLM completer. Without it, the copilot endpoints return 503.
func (s *Service) UseCopilot(c AICompleter) { s.copilot = c }

// Routes registers the flow-management, decide, and decision-history endpoints.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/flows", s.create)
	mux.HandleFunc("POST /v1/flows/import", s.importFlow)
	mux.HandleFunc("POST /v1/flows/import-bundle", s.importBundle)
	mux.HandleFunc("GET /v1/flows", s.list)
	mux.HandleFunc("GET /v1/legacy-dependencies", s.legacyDependencies)
	mux.HandleFunc("GET /v1/flows/{flow_id}", s.get)
	mux.HandleFunc("PATCH /v1/flows/{flow_id}", s.update)
	mux.HandleFunc("GET /v1/flows/{slug}/openapi.json", s.flowOpenAPI)
	mux.HandleFunc("GET /v1/flows/{flow_id}/metrics", s.metrics)
	mux.HandleFunc("GET /v1/flows/{flow_id}/slo", s.getSLO)
	mux.HandleFunc("PUT /v1/flows/{flow_id}/slo", s.setSLO)
	mux.HandleFunc("POST /v1/flows/{flow_id}/versions", s.publish)
	mux.HandleFunc("POST /v1/flows/{flow_id}/deployments", s.deploy)
	mux.HandleFunc("POST /v1/flows/{flow_id}/deployments/rollback", s.rollback)
	mux.HandleFunc("POST /v1/flows/{flow_id}/deployments/schedule", s.scheduleDeploy)
	mux.HandleFunc("GET /v1/flows/{flow_id}/deployments/schedules", s.listSchedules)
	mux.HandleFunc("DELETE /v1/flows/{flow_id}/deployments/schedules/{schedule_id}", s.cancelSchedule)
	mux.HandleFunc("POST /v1/flows/{flow_id}/promote", s.promote)
	mux.HandleFunc("GET /v1/flows/{flow_id}/promotion-policy", s.getPromotionPolicy)
	mux.HandleFunc("PUT /v1/flows/{flow_id}/promotion-policy", s.setPromotionPolicy)
	mux.HandleFunc("GET /v1/flows/{flow_id}/shadow", s.getShadow)
	mux.HandleFunc("PUT /v1/flows/{flow_id}/shadow", s.setShadow)
	mux.HandleFunc("POST /v1/flows/{flow_id}/deployment-requests", s.requestDeployment)
	mux.HandleFunc("POST /v1/flows/{flow_id}/deployment-requests/{req_id}/approve", s.approveDeployment)
	mux.HandleFunc("POST /v1/flows/{flow_id}/deployment-requests/{req_id}/reject", s.rejectDeployment)
	mux.HandleFunc("POST /v1/flows/{slug}/{env}/decide", s.runDecide)
	mux.HandleFunc("POST /v1/flows/{slug}/{env}/decide/batch", s.decideBatch)
	mux.HandleFunc("POST /v1/flows/{slug}/{env}/decide/stream", s.decideStream)
	mux.HandleFunc("POST /v1/flows/{slug}/{env}/preapprove/batch", s.preapproveBatch)
	mux.HandleFunc("GET /v1/flows/{flow_id}/export", s.exportFlow)
	mux.HandleFunc("POST /v1/flows/{flow_id}/backtest", s.backtestFlow)
	mux.HandleFunc("POST /v1/flows/{flow_id}/whatif", s.whatifFlow)
	mux.HandleFunc("GET /v1/flows/{flow_id}/node-stats", s.nodeStats)
	mux.HandleFunc("POST /v1/flows/{flow_id}/coverage", s.coverage)
	mux.HandleFunc("GET /v1/decisions", s.listDecisions)
	mux.HandleFunc("GET /v1/decisions/summary", s.decisionSummary)
	mux.HandleFunc("GET /v1/decisions/{decision_id}", s.getDecision)
	mux.HandleFunc("GET /v1/decisions/{decision_id}/export", s.exportDecision)
	mux.HandleFunc("POST /v1/decisions/{decision_id}/resume", s.resumeDecision)
	mux.HandleFunc("POST /v1/decisions/{decision_id}/counterfactual", s.counterfactual)
	mux.HandleFunc("POST /v1/models", s.defineModel)
	mux.HandleFunc("POST /v1/models/train", s.trainModel)
	mux.HandleFunc("GET /v1/models", s.listModels)
	mux.HandleFunc("GET /v1/models/{name}", s.getModel)
	mux.HandleFunc("GET /v1/models/{name}/drift", s.modelDrift)
	mux.HandleFunc("GET /v1/models/{name}/performance", s.modelPerformance)
	mux.HandleFunc("POST /v1/models/{name}/outcomes", s.recordModelOutcome)
	mux.HandleFunc("POST /v1/models/{name}/baseline", s.captureModelBaseline)
	mux.HandleFunc("POST /v1/models/{name}/monitor", s.setModelMonitor)
	mux.HandleFunc("POST /v1/models/{name}/validation", s.recordModelValidation)
	mux.HandleFunc("POST /v1/models/{name}/retire", s.retireModel)
	mux.HandleFunc("POST /v1/models/{name}/approval-request", s.requestModelApproval)
	mux.HandleFunc("POST /v1/models/{name}/approve", s.approveModel)
	mux.HandleFunc("POST /v1/models/{name}/reject", s.rejectModel)
	mux.HandleFunc("POST /v1/copilot/explain", s.copilotExplain)
	mux.HandleFunc("POST /v1/copilot/suggest", s.copilotSuggest)
	mux.HandleFunc("POST /v1/copilot/generate", s.copilotGenerate)
}

type retireModelRequest struct {
	Reason string `json:"reason"`
}

func (s *Service) retireModel(w http.ResponseWriter, r *http.Request) {
	var request retireModelRequest
	httpx.Emit(w, r, &request, func(id identity.Identity) (eventlog.Envelope, error) {
		name := r.PathValue("name")
		dependants, err := s.modelDependents(r.Context(), id, name)
		if err != nil {
			return eventlog.Envelope{}, err
		}
		if len(dependants) > 0 {
			return eventlog.Envelope{}, fmt.Errorf(
				"decision-engine: %d deployed flow(s) still reference model %q (%v); migrate them first",
				len(dependants), name, dependants,
			)
		}
		return s.cmd.RetireModel(r.Context(), id, name, request.Reason)
	})
}

// modelDependents returns the flows with a live deployment whose graph runs a
// Predict node on the named model, so retirement can refuse to strand serving.
type deployedModelReference struct {
	FlowID string `json:"flow_id"`
	Env    string `json:"environment"`
}

func (s *Service) modelDependents(
	ctx context.Context,
	id identity.Identity,
	name string,
) ([]deployedModelReference, error) {
	all, err := flows.List(ctx, s.store, id)
	if err != nil {
		return nil, err
	}
	var dependants []deployedModelReference
	for _, fv := range all {
		for env, deployment := range fv.Deployments {
			graph, err := flows.GraphForVersion(fv, deployment.Version)
			if err != nil {
				continue
			}
			if graphReferencesModel(graph, name) {
				dependants = append(dependants, deployedModelReference{
					FlowID: fv.FlowID, Env: env,
				})
			}
		}
	}
	return dependants, nil
}

// graphReferencesModel reports whether a deployed graph runs a Predict node on
// the named model. The config shape mirrors domain.predictConfig but stays
// unexported here so the service does not reach into the domain's internals.
func graphReferencesModel(graph events.Graph, name string) bool {
	for _, node := range graph.Nodes {
		if node.Type != events.NodePredict {
			continue
		}
		var cfg struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(node.Config, &cfg); err != nil {
			continue
		}
		if cfg.Model == name {
			return true
		}
	}
	return false
}

// graphSchema is the JSON Schema the copilot asks the model to fill when generating
// a flow — kept small and concrete so the model returns an applyable graph.
const graphSchema = `{
  "type": "object",
  "required": ["nodes", "edges"],
  "properties": {
    "nodes": {"type": "array", "items": {"type": "object", "required": ["id", "type"],
      "properties": {"id": {"type": "string"}, "type": {"type": "string"},
        "name": {"type": "string"}, "config": {"type": "object"}}}},
    "edges": {"type": "array", "items": {"type": "object", "required": ["from", "to"],
      "properties": {"from": {"type": "string"}, "to": {"type": "string"}, "branch": {"type": "string"}}}}
  }
}`

// copilotGenerate turns a natural-language requirement into an APPLYABLE flow graph:
// the model returns a structured graph, which is validated server-side before being
// returned (so the builder only ever applies a graph the engine would accept).
func (s *Service) copilotGenerate(w http.ResponseWriter, r *http.Request) {
	if _, ok := httpx.Caller(w, r); !ok {
		return
	}
	if s.copilot == nil {
		httpx.Error(w, http.StatusServiceUnavailable, fmt.Errorf("copilot is not configured"))
		return
	}
	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("a prompt is required"))
		return
	}
	prompt := "Design a complete decision flow for this requirement as a graph. Start with one " +
		"`input` node and end at one `output` node; use split/rule/scorecard/decision_table nodes for the " +
		"logic, with expr-lang conditions. Every edge's from/to must reference a node id; a split's outgoing " +
		"edges use branch \"yes\"/\"no\". Requirement:\n" + req.Prompt
	raw, err := s.copilot.CompleteJSON(r.Context(), copilotSystem, prompt, json.RawMessage(graphSchema))
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	var graph events.Graph
	if err := json.Unmarshal(raw, &graph); err != nil {
		httpx.Error(w, http.StatusUnprocessableEntity, fmt.Errorf("the model did not return a usable graph: %w", err))
		return
	}
	if err := domain.ValidateFlow(graph); err != nil {
		httpx.Error(w, http.StatusUnprocessableEntity, fmt.Errorf("the generated flow is not valid (try rephrasing): %w", err))
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"graph": graph})
}

const copilotSystem = "You are a decisioning-platform assistant for the intraktible decision engine. " +
	"Flows are DAGs of typed nodes (input, rule, split, scorecard, decision_table, 2d_matrix, code, " +
	"connect, ai, predict, reason, manual_review, output); conditions/expressions are expr-lang and the " +
	"code node runs Starlark. Be concise, concrete, and practical."

// copilotExplain returns a plain-language explanation of a flow graph.
func (s *Service) copilotExplain(w http.ResponseWriter, r *http.Request) {
	if _, ok := httpx.Caller(w, r); !ok {
		return
	}
	if s.copilot == nil {
		httpx.Error(w, http.StatusServiceUnavailable, fmt.Errorf("copilot is not configured"))
		return
	}
	var req struct {
		Graph events.Graph `json:"graph"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	graphJSON, _ := json.Marshal(req.Graph)
	prompt := "Explain, in plain language for a business reviewer, what this decision flow does — the " +
		"path through it and what each meaningful node contributes. Flow graph JSON:\n" + string(graphJSON)
	text, err := s.copilot.Complete(r.Context(), copilotSystem, prompt)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"text": text})
}

// copilotSuggest turns a natural-language description into suggested decision logic.
func (s *Service) copilotSuggest(w http.ResponseWriter, r *http.Request) {
	if _, ok := httpx.Caller(w, r); !ok {
		return
	}
	if s.copilot == nil {
		httpx.Error(w, http.StatusServiceUnavailable, fmt.Errorf("copilot is not configured"))
		return
	}
	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("a prompt is required"))
		return
	}
	prompt := "Propose decision logic for this requirement, as a short ordered list of nodes (type + what " +
		"each does, with example expr-lang conditions where relevant) that an author can build:\n" + req.Prompt
	text, err := s.copilot.Complete(r.Context(), copilotSystem, prompt)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"text": text})
}

func (s *Service) modelDrift(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	// ?window=7d or ?window=7 → measure the most recent 7 day-buckets; absent → all-time.
	windowDays := atoiDefault(strings.TrimSuffix(r.URL.Query().Get("window"), "d"), 0)
	rep, err := models.Drift(r.Context(), s.store, id, r.PathValue("name"), windowDays)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusOK, rep)
}

// modelPerformance reports a model's live performance reconciled against recorded
// actuals: calibration, accuracy, Brier score, and realized AUC. Supplying
// outcome_key selects the generalized, corrected business-outcome stream and
// supports exact experiment cohort dimensions; omitting it retains the legacy
// model-actual cohort for API compatibility.
func (s *Service) modelPerformance(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var (
		perf models.Performance
		err  error
	)
	q := r.URL.Query()
	if outcomeKey := strings.TrimSpace(q.Get("outcome_key")); outcomeKey != "" {
		filter := models.OutcomePerformanceFilter{
			OutcomeKey: outcomeKey, NodeID: strings.TrimSpace(q.Get("node_id")),
			Environment:  strings.TrimSpace(q.Get("env")),
			ExperimentID: strings.TrimSpace(q.Get("experiment")),
			Arm:          strings.TrimSpace(q.Get("arm")),
		}
		if raw := q.Get("cohort"); raw != "" {
			filter.Cohort, err = strconv.Atoi(raw)
			if err != nil || filter.Cohort < 1 {
				httpx.Error(w, http.StatusBadRequest, fmt.Errorf("cohort must be a positive integer"))
				return
			}
		}
		if (filter.Cohort > 0 || filter.Arm != "") && filter.ExperimentID == "" {
			httpx.Error(w, http.StatusBadRequest, fmt.Errorf("experiment is required when cohort or arm is set"))
			return
		}
		perf, err = models.ReadOutcomePerformance(
			r.Context(), s.store, id, r.PathValue("name"), filter,
		)
	} else {
		perf, err = models.ReadPerformance(r.Context(), s.store, id, r.PathValue("name"))
	}
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusOK, perf)
}

// recordModelOutcome records a realized ground-truth outcome for a model prediction.
func (s *Service) recordModelOutcome(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req struct {
		Label      float64 `json:"label"`
		DecisionID string  `json:"decision_id"`
		NodeID     string  `json:"node_id"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := s.cmd.RecordModelOutcome(
		r.Context(), id, r.PathValue("name"), req.Label, req.DecisionID, req.NodeID,
	)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, eventlog.ErrConflict) {
			status = http.StatusConflict
		}
		httpx.Error(w, status, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"event_id": e.ID, "seq": e.Seq})
}

func (s *Service) setModelMonitor(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req struct {
		Threshold float64 `json:"threshold"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := s.cmd.SetModelMonitor(r.Context(), id, r.PathValue("name"), req.Threshold)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"status": "set", "threshold": req.Threshold, "event_id": e.ID, "seq": e.Seq})
}

func (s *Service) captureModelBaseline(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	e, err := s.cmd.CaptureModelBaseline(r.Context(), id, r.PathValue("name"))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"status": "captured", "event_id": e.ID, "seq": e.Seq})
}

type defineModelRequest struct {
	Name string          `json:"name"`
	Spec json.RawMessage `json:"spec"`
}

func (s *Service) defineModel(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req defineModelRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := s.cmd.DefineModel(r.Context(), id, req.Name, req.Spec)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"name": req.Name, "event_id": e.ID, "seq": e.Seq})
}

// requestModelApproval is the maker side of model four-eyes: propose the current
// version for review.
func (s *Service) requestModelApproval(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	reqID, e, err := s.cmd.RequestModelApproval(r.Context(), id, r.PathValue("name"))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"request_id": reqID, "event_id": e.ID, "seq": e.Seq})
}

type modelDecisionRequest struct {
	RequestID string `json:"request_id"`
	Reason    string `json:"reason,omitempty"`
}

// approveModel / rejectModel are the checker side: a different actor decides a pending
// request. They share modelApprovalDecision (the only difference is which command runs).
func (s *Service) approveModel(w http.ResponseWriter, r *http.Request) {
	s.modelApprovalDecision(w, r, s.cmd.ApproveModelApproval)
}

func (s *Service) rejectModel(w http.ResponseWriter, r *http.Request) {
	s.modelApprovalDecision(w, r, s.cmd.RejectModelApproval)
}

func (s *Service) modelApprovalDecision(w http.ResponseWriter, r *http.Request, decide func(context.Context, identity.Identity, string, string, string) (eventlog.Envelope, error)) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req modelDecisionRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := decide(r.Context(), id, r.PathValue("name"), req.RequestID, req.Reason)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"event_id": e.ID, "seq": e.Seq})
}

type modelValidationRequest struct {
	Dataset             string             `json:"dataset"`
	Metrics             map[string]float64 `json:"metrics"`
	Notes               string             `json:"notes"`
	Passed              bool               `json:"passed"`
	ArtifactID          string             `json:"artifact_id,omitempty"`
	SnapshotID          string             `json:"snapshot_id,omitempty"`
	EvaluationHash      string             `json:"evaluation_hash,omitempty"`
	LeakagePassed       bool               `json:"leakage_passed,omitempty"`
	CalibrationReviewed bool               `json:"calibration_reviewed,omitempty"`
	FairnessReviewed    bool               `json:"fairness_reviewed,omitempty"`
	ThresholdReviewed   bool               `json:"threshold_reviewed,omitempty"`
}

// recordModelValidation attaches validation evidence to the model's current version.
func (s *Service) recordModelValidation(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req modelValidationRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, err := s.cmd.RecordModelValidation(r.Context(), id, r.PathValue("name"), events.ModelValidationRecorded{
		Dataset: req.Dataset, Metrics: req.Metrics, Notes: req.Notes, Passed: req.Passed,
		ArtifactID: req.ArtifactID, SnapshotID: req.SnapshotID,
		EvaluationHash: req.EvaluationHash, LeakagePassed: req.LeakagePassed,
		CalibrationReviewed: req.CalibrationReviewed, FairnessReviewed: req.FairnessReviewed,
		ThresholdReviewed: req.ThresholdReviewed,
	})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"event_id": e.ID, "seq": e.Seq})
}

type trainModelRequest struct {
	Name    string              `json:"name"`
	Dataset []models.Row        `json:"dataset"`
	Options models.TrainOptions `json:"options"`
}

// trainModel fits a logistic model to the posted labelled dataset and defines it, so
// the operator gets a servable model plus the training report (CV metrics + feature
// importance) in one call instead of hand-authoring coefficients.
func (s *Service) trainModel(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req trainModelRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	e, report, err := s.cmd.TrainModel(r.Context(), id, req.Name, req.Dataset, req.Options)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"name": req.Name, "event_id": e.ID, "seq": e.Seq, "report": report})
}

func (s *Service) listModels(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	list, err := models.List(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"models": list})
}

func (s *Service) getModel(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	mv, found, err := models.Read(r.Context(), s.store, id, r.PathValue("name"))
	httpx.WriteOne(w, mv, found, err, "model not found")
}

type createRequest struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req createRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	flowID, e, err := s.cmd.CreateFlow(r.Context(), id, domain.CreateFlow{Slug: req.Slug, Name: req.Name, Description: req.Description})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"flow_id": flowID, "event_id": e.ID, "seq": e.Seq})
}

// updateRequest is a PATCH body: a nil field means "leave unchanged", so a
// caller can set the description without knowing (or re-sending) the name.
type updateRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// update changes a flow's mutable details (name/description). The slug and the
// version history are immutable and not accepted here.
func (s *Service) update(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req updateRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	// Editing flow details is change-control on the flow, not tied to one
	// environment — gate it like publish (any grant when grant-restricted).
	if !s.allowFlowAny(w, r, id, r.PathValue("flow_id")) {
		return
	}
	name, description, e, err := s.cmd.UpdateFlow(r.Context(), id, domain.UpdateFlow{
		FlowID:      r.PathValue("flow_id"),
		Name:        req.Name,
		Description: req.Description,
	})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"flow_id": r.PathValue("flow_id"), "name": name, "description": description,
		"event_id": e.ID, "seq": e.Seq,
	})
}

// importFlow is retained as an explicit migration boundary. The legacy route
// published directly and therefore cannot coexist with governed repository
// authoring; callers must create an idempotent canonical draft instead.
func (s *Service) importFlow(w http.ResponseWriter, r *http.Request) {
	if _, ok := httpx.Caller(w, r); !ok {
		return
	}
	httpx.Error(
		w, http.StatusGone,
		errors.New(
			"flow import no longer publishes directly; use POST /v1/authoring/import "+
				"with intraktible.authoring/v1 and Idempotency-Key",
		),
	)
}

// importBundle is the matching migration boundary for the old best-effort,
// direct-publication bundle contract.
func (s *Service) importBundle(w http.ResponseWriter, r *http.Request) {
	if _, ok := httpx.Caller(w, r); !ok {
		return
	}
	httpx.Error(
		w, http.StatusGone,
		errors.New(
			"flow bundle import no longer publishes directly; use POST "+
				"/v1/authoring/import-bundle with intraktible.authoring/v1 and Idempotency-Key",
		),
	)
}

type publishRequest struct {
	Graph       events.Graph    `json:"graph"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

func (s *Service) publish(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req publishRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if !s.allowFlowAny(w, r, id, r.PathValue("flow_id")) {
		return
	}
	version, etag, e, err := s.cmd.PublishVersion(r.Context(), id, domain.PublishVersion{
		FlowID:      r.PathValue("flow_id"),
		Graph:       req.Graph,
		InputSchema: req.InputSchema,
	})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"version": version, "etag": etag, "event_id": e.ID, "seq": e.Seq,
	})
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	fvs, err := flows.List(r.Context(), s.store, id)
	httpx.WriteList(w, "flows", fvs, err)
}

// legacyDependencies lists what the workspace still runs on a retired path,
// with the step that replaces each.
func (s *Service) legacyDependencies(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	items, err := legacy.List(r.Context(), s.store, id)
	httpx.WriteList(w, "items", items, err)
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	fv, found, err := flows.Read(r.Context(), s.store, id, r.PathValue("flow_id"))
	httpx.WriteOne(w, fv, found, err, "flow not found")
}

// deployRequest proposes a deployment for review. The proposal may be timed.
type deployRequest struct {
	Environment string `json:"environment"`
	Version     int    `json:"version"`
	At          string `json:"at,omitempty"`
	Until       string `json:"until,omitempty"`
}

// versionPlacement is the body of a write that puts one version of a flow in an
// environment now: a direct deployment, or a shadow assignment (where version 0
// clears the shadow). Neither is timed, so a body that carries a time is refused
// rather than applied immediately.
type versionPlacement struct {
	Environment string `json:"environment"`
	Version     int    `json:"version"`
}

// placeVersion is the shared shape of those writes: decode, gate on the key's
// environment scope and the caller's grant on the flow, run the command, and
// answer with what was placed.
func (s *Service) placeVersion(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	run func(id identity.Identity, flowID string, placement versionPlacement) (eventlog.Envelope, error),
) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req versionPlacement
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if !allowEnv(w, r, req.Environment) {
		return
	}
	if !s.allowFlow(w, r, id, r.PathValue("flow_id"), req.Environment) {
		return
	}
	e, err := run(id, r.PathValue("flow_id"), req)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, status, map[string]any{
		"environment": req.Environment, "version": req.Version, "event_id": e.ID, "seq": e.Seq,
	})
}

// deploy makes a flow version live in an environment.
func (s *Service) deploy(w http.ResponseWriter, r *http.Request) {
	s.placeVersion(w, r, http.StatusCreated,
		func(id identity.Identity, flowID string, req versionPlacement) (eventlog.Envelope, error) {
			return s.cmd.Deploy(r.Context(), id, domain.DeployVersion{
				FlowID: flowID, Environment: req.Environment, Version: req.Version,
			})
		})
}

type rollbackRequest struct {
	Environment string `json:"environment"`
}

// rollback reverts an environment to its previous live version (instant rollback).
func (s *Service) rollback(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req rollbackRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if !allowEnv(w, r, req.Environment) {
		return
	}
	if !s.allowFlow(w, r, id, r.PathValue("flow_id"), req.Environment) {
		return
	}
	e, err := s.cmd.Rollback(r.Context(), id, r.PathValue("flow_id"), req.Environment)
	if err != nil {
		httpx.Error(w, decideStatus(err), err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"environment": req.Environment, "event_id": e.ID, "seq": e.Seq})
}

type scheduleRequest struct {
	Environment string `json:"environment"`
	Version     int    `json:"version"`
	At          string `json:"at"`              // RFC3339
	Until       string `json:"until,omitempty"` // RFC3339; set = time-boxed (auto-revert)
}

// scheduleDeploy queues a deployment for a future time (optionally time-boxed).
func (s *Service) scheduleDeploy(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req scheduleRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	at, err := time.Parse(time.RFC3339, req.At)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("at must be an RFC3339 timestamp: %w", err))
		return
	}
	var until *time.Time
	if req.Until != "" {
		u, err := time.Parse(time.RFC3339, req.Until)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, fmt.Errorf("until must be an RFC3339 timestamp: %w", err))
			return
		}
		until = &u
	}
	if !allowEnv(w, r, req.Environment) {
		return
	}
	if !s.allowFlow(w, r, id, r.PathValue("flow_id"), req.Environment) {
		return
	}
	scheduleID, e, err := s.cmd.ScheduleDeploy(r.Context(), id, r.PathValue("flow_id"), req.Environment, req.Version, at, until)
	if err != nil {
		httpx.Error(w, decideStatus(err), err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"schedule_id": scheduleID, "event_id": e.ID, "seq": e.Seq})
}

// listSchedules returns the flow's scheduled deploys (newest first).
func (s *Service) listSchedules(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	vs, err := schedule.List(r.Context(), s.store, id, r.PathValue("flow_id"))
	httpx.WriteList(w, "schedules", vs, err)
}

// cancelSchedule cancels a pending or active scheduled deploy.
func (s *Service) cancelSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	if !s.allowFlowAny(w, r, id, r.PathValue("flow_id")) {
		return
	}
	e, err := s.cmd.CancelSchedule(r.Context(), id, r.PathValue("flow_id"), r.PathValue("schedule_id"), "")
	if err != nil {
		httpx.Error(w, decideStatus(err), err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"event_id": e.ID, "seq": e.Seq})
}

type promoteRequest struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Force bool   `json:"force,omitempty"` // override the firing-monitor gate
}

type promotionStageRequest struct {
	RequireAssertions       *bool `json:"require_assertions,omitempty"`
	RequireNoFiringMonitors *bool `json:"require_no_firing_monitors,omitempty"`
	AllowForce              *bool `json:"allow_force,omitempty"`
	RequireReview           *bool `json:"require_review,omitempty"`
}

type promotionPolicyRequest struct {
	Policy map[string]promotionStageRequest `json:"policy"`
}

func (s *Service) getPromotionPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	fv, found, err := flows.Read(r.Context(), s.store, id, r.PathValue("flow_id"))
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("flow not found"))
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"policy": fv.PromotionPolicy})
}

func (s *Service) setPromotionPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	// A grant-restricted flow's promotion gates are change-control: require a grant
	// like the other deploy-path writes (it spans environments, so any grant suffices).
	if !s.allowFlowAny(w, r, id, r.PathValue("flow_id")) {
		return
	}
	var req promotionPolicyRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	merged := mergePromotionPolicy(req.Policy)
	e, err := s.cmd.SetPromotionPolicy(r.Context(), id, domain.SetPromotionPolicy{
		FlowID: r.PathValue("flow_id"),
		Policy: merged,
	})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"policy": merged, "event_id": e.ID, "seq": e.Seq})
}

func mergePromotionPolicy(req map[string]promotionStageRequest) map[string]events.PromotionStagePolicy {
	merged := flows.DefaultPromotionPolicy()
	for env, patch := range req {
		stage := merged[env]
		if patch.RequireAssertions != nil {
			stage.RequireAssertions = *patch.RequireAssertions
		}
		if patch.RequireNoFiringMonitors != nil {
			stage.RequireNoFiringMonitors = *patch.RequireNoFiringMonitors
		}
		if patch.AllowForce != nil {
			stage.AllowForce = *patch.AllowForce
		}
		if patch.RequireReview != nil {
			stage.RequireReview = *patch.RequireReview
		}
		if domain.Environment(env) == domain.EnvProduction {
			stage.RequireReview = true
		}
		merged[env] = stage
	}
	return merged
}

// getShadow returns the current shadow assignments and the divergence report.
func (s *Service) getShadow(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	fv, found, err := flows.Read(r.Context(), s.store, id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("flow not found"))
		return
	}
	report, _, err := shadow.Read(r.Context(), s.store, id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"shadows": fv.Shadows, "report": report.ByEnv, "cohorts": report.Cohorts,
	})
}

// setShadow assigns (or clears, with version 0) the shadow version for an env.
func (s *Service) setShadow(w http.ResponseWriter, r *http.Request) {
	s.placeVersion(w, r, http.StatusOK,
		func(id identity.Identity, flowID string, req versionPlacement) (eventlog.Envelope, error) {
			return s.cmd.SetShadow(r.Context(), id, domain.SetShadow{
				FlowID: flowID, Environment: req.Environment, Version: req.Version,
			})
		})
}

// promote ships the version live in `from` to `to`, carrying the champion only
// (a promotion is a known-good version moving up the chain, not an A/B split). It
// honors the same gate as a direct action on the target: promoting into a
// non-production env deploys immediately; promoting into production opens a
// maker-checker deployment request instead of deploying directly.
func (s *Service) promote(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req promoteRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if !domain.ValidEnvironment(req.From) || !domain.ValidEnvironment(req.To) {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("promote: from and to must be valid environments"))
		return
	}
	if req.From == req.To {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("promote: from and to must differ"))
		return
	}
	if !allowEnv(w, r, req.From) || !allowEnv(w, r, req.To) {
		return
	}
	if !s.allowFlow(w, r, id, r.PathValue("flow_id"), req.To) {
		return
	}
	flowID := r.PathValue("flow_id")
	fv, found, err := flows.Read(r.Context(), s.store, id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("flow not found"))
		return
	}
	src, ok := fv.Deployments[req.From]
	if !ok || src.Version == 0 {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("promote: nothing deployed in %q to promote", req.From))
		return
	}
	promotion, err := s.cmd.PromotionPolicy(r.Context(), id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("promote: read current promotion policy: %w", err))
		return
	}
	stage := promotion[req.To]
	cmd := domain.DeployVersion{FlowID: flowID, Environment: req.To, Version: src.Version}
	if stage.RequireReview {
		// A review target only raises a request here — nothing goes live, so the
		// gates wait for the approval (which re-checks against current health). This
		// keeps a fix for a firing monitor proposable.
		reqID, e, derr := s.cmd.RequestDeployment(r.Context(), id, cmd)
		if derr != nil {
			httpx.Error(w, http.StatusBadRequest, derr)
			return
		}
		httpx.JSON(w, http.StatusCreated, map[string]any{
			"promoted": false, "pending": true, "request_id": reqID, "from": req.From, "to": req.To,
			"version": src.Version, "event_id": e.ID, "seq": e.Seq,
		})
		return
	}
	// A direct deploy goes live now, so it gates now.
	if err := s.checkPromotionGates(r.Context(), id, flowID, src.Version, req.To, stage, req.Force); err != nil {
		httpx.Error(w, http.StatusConflict, err)
		return
	}
	e, derr := s.cmd.Deploy(r.Context(), id, cmd)
	if derr != nil {
		httpx.Error(w, http.StatusBadRequest, derr)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"promoted": true, "from": req.From, "to": req.To, "version": src.Version,
		"event_id": e.ID, "seq": e.Seq,
	})
}

func (s *Service) checkPromotionGates(ctx context.Context, id identity.Identity, flowID string, version int, target string, stage events.PromotionStagePolicy, force bool) error {
	if force && stage.AllowForce {
		return nil
	}
	advice := "fix them or pass force to override"
	if !stage.AllowForce {
		advice = fmt.Sprintf("fix them; force is disabled for %s", target)
	}
	if stage.RequireNoFiringMonitors {
		// Fail closed: if the monitor state can't be read, block rather than
		// promote a flow whose health is unknown.
		firing, err := s.firingMonitors(ctx, id, flowID)
		if err != nil {
			return fmt.Errorf("promote blocked: cannot evaluate monitors: %w", err)
		}
		if len(firing) > 0 {
			return fmt.Errorf("promote blocked: monitors firing (%s) — %s", strings.Join(firing, ", "), advice)
		}
	}
	if stage.RequireAssertions {
		rep, err := assertions.RunForFlow(ctx, s.store, id, flowID, version)
		if err != nil {
			return fmt.Errorf("promote blocked: cannot run assertions: %w", err)
		}
		if rep.Failed > 0 {
			return fmt.Errorf("promote blocked: %d/%d assertions failing on v%d — %s", rep.Failed, rep.Total, version, advice)
		}
	}
	return nil
}

// firingMonitors returns the metrics of the flow's monitors that are currently
// firing — the promotion gate's input.
func (s *Service) firingMonitors(ctx context.Context, id identity.Identity, flowID string) ([]string, error) {
	rules, err := monitor.ListByFlow(ctx, s.store, id, flowID)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, nil
	}
	snap, err := monitor.LoadSnapshot(ctx, s.store, id, flowID)
	if err != nil {
		return nil, err
	}
	var firing []string
	for _, m := range rules {
		if st := monitor.Evaluate(snap, m.Rule()); st.Firing {
			firing = append(firing, m.Metric)
		}
	}
	return firing, nil
}

// requestDeployment proposes a deployment for review (maker-checker maker side).
func (s *Service) requestDeployment(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req deployRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if !allowEnv(w, r, req.Environment) {
		return
	}
	if !s.allowFlow(w, r, id, r.PathValue("flow_id"), req.Environment) {
		return
	}
	// Raising a request is not deploying, so the promotion gates do not run here: a
	// flow whose live version is unhealthy is exactly the one whose fix must be
	// proposable. The gates run on the approval, which is the write that goes live.
	cmd := domain.DeployVersion{
		FlowID:      r.PathValue("flow_id"),
		Environment: req.Environment,
		Version:     req.Version,
	}
	var reqID string
	var e eventlog.Envelope
	var err error
	if req.At == "" {
		if req.Until != "" {
			httpx.Error(w, http.StatusBadRequest, fmt.Errorf("until requires at"))
			return
		}
		reqID, e, err = s.cmd.RequestDeployment(r.Context(), id, cmd)
	} else {
		at, until, parseErr := parseScheduleTimes(req.At, req.Until)
		if parseErr != nil {
			httpx.Error(w, http.StatusBadRequest, parseErr)
			return
		}
		reqID, e, err = s.cmd.RequestScheduledDeployment(r.Context(), id, cmd, at, until)
	}
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"request_id": reqID, "status": "pending", "event_id": e.ID, "seq": e.Seq,
	})
}

func parseScheduleTimes(atRaw, untilRaw string) (time.Time, *time.Time, error) {
	at, err := time.Parse(time.RFC3339, atRaw)
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("at must be an RFC3339 timestamp: %w", err)
	}
	var until *time.Time
	if untilRaw != "" {
		u, err := time.Parse(time.RFC3339, untilRaw)
		if err != nil {
			return time.Time{}, nil, fmt.Errorf("until must be an RFC3339 timestamp: %w", err)
		}
		until = &u
	}
	return at, until, nil
}

// approveDeployment is the checker side: a *different* user approves a pending
// request (four-eyes), which deploys the version. Promotion to production is
// governed by this human review — two people, seeing the flow's live health — not
// by an automated re-check at approval: a firing monitor on the live version is
// what a fix addresses, and a version's exact-value assertions go stale the moment
// it deliberately changes behavior, so hard-blocking the approval on either would
// trap the flow rather than let the reviewer ship the fix.
func (s *Service) approveDeployment(w http.ResponseWriter, r *http.Request) {
	s.decideDeploymentRequest(w, r, "approved", s.cmd.ApproveDeployment)
}

// rejectDeployment rejects a pending request.
func (s *Service) rejectDeployment(w http.ResponseWriter, r *http.Request) {
	s.decideDeploymentRequest(w, r, "rejected", s.cmd.RejectDeployment)
}

// decideDeploymentRequest is the shared checker shape: an optional reason body,
// the per-flow grant gate, the environment-scope gate against the request's
// target, then the verdict command. A malformed body is a loud 400, never ignored.
func (s *Service) decideDeploymentRequest(w http.ResponseWriter, r *http.Request, verdict string,
	decide func(context.Context, identity.Identity, string, string, string) (eventlog.Envelope, error)) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
	}
	if !s.allowFlowAny(w, r, id, r.PathValue("flow_id")) {
		return
	}
	if !s.allowRequestEnv(w, r, id) {
		return
	}
	e, err := decide(r.Context(), id, r.PathValue("flow_id"), r.PathValue("req_id"), req.Reason)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"status": verdict, "event_id": e.ID, "seq": e.Seq})
}

type decideRequest struct {
	Data              map[string]any          `json:"data"`
	EntityType        string                  `json:"entity_type,omitempty"`
	EntityID          string                  `json:"entity_id,omitempty"`
	BusinessReference string                  `json:"business_reference,omitempty"`
	CorrelationID     string                  `json:"correlation_id,omitempty"`
	MockData          map[string]any          `json:"mock_data,omitempty"`
	Metadata          json.RawMessage         `json:"metadata,omitempty"`
	Control           events.ExecutionControl `json:"control,omitempty"`
	// Preview runs the flow without recording anything (no decision event, no case,
	// no metrics/audit) — the builder's "Test decision". The response carries the
	// same shape but an empty decision_id, since no decision was recorded.
	Preview bool `json:"preview,omitempty"`
}

type decideResponse struct {
	DecisionID  string         `json:"decision_id"`
	Status      string         `json:"status"`
	Data        map[string]any `json:"data,omitempty"`
	Disposition string         `json:"disposition,omitempty"`
	Seq         uint64         `json:"seq,omitempty"`
	// DispositionReason names what assigned the disposition (a policy band, or
	// "pre-approval honored"); PreApprovalID links the grant when a decision was
	// served from one — the caller-visible evidence that the flow never ran.
	DispositionReason string `json:"disposition_reason,omitempty"`
	PreApprovalID     string `json:"preapproval_id,omitempty"`
	ExperimentID      string `json:"experiment_id,omitempty"`
	ExperimentCohort  int    `json:"experiment_cohort,omitempty"`
	ExperimentArm     string `json:"experiment_arm,omitempty"`
	Error             string `json:"error,omitempty"`
}

// runDecide executes a published flow. A flow whose logic errors is a recorded
// "failed" decision returned with HTTP 200 and status "failed" (the call
// succeeded; the decision outcome did not); only lookup/validation problems 4xx.
// flowOpenAPI serves a generated, flow-specific OpenAPI 3.1 contract: the decide /
// decide/batch endpoints for this flow, with its latest published input schema as
// the request `data` schema. Integrators point codegen/Swagger at it per flow.
func (s *Service) flowOpenAPI(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	fv, found, err := flows.BySlug(r.Context(), s.store, id, slug)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("flow %q not found", slug))
		return
	}
	var inputSchema json.RawMessage
	for i := range fv.Versions {
		if fv.Versions[i].Version == fv.Latest {
			inputSchema = fv.Versions[i].InputSchema
		}
	}
	doc, err := openapi.ForFlow(fv.Slug, fv.Name, inputSchema)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(doc)
}

// allowRequestEnv enforces the caller's environment scope against the environment a
// pending deployment request targets — approve/reject are the writes that actually
// make (or kill) a deployment, so they carry the same scope gate as deploy itself.
func (s *Service) allowRequestEnv(w http.ResponseWriter, r *http.Request, id identity.Identity) bool {
	env, ok, err := s.cmd.RequestEnv(r.Context(), id, r.PathValue("flow_id"), r.PathValue("req_id"))
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return false
	}
	if !ok {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("decision-engine: unknown deployment request %q", r.PathValue("req_id")))
		return false
	}
	return allowEnv(w, r, env)
}

// allowEnv enforces the caller's scope against the path environment. Every
// authenticated caller carries a scope — API keys from the key, sessions inherited
// from the key they were minted from (SSO sessions are unrestricted). It fails
// closed: a missing or non-permitting scope is a 403, so a session can no longer
// escape a scoped key's environment restriction.
func allowEnv(w http.ResponseWriter, r *http.Request, env string) bool {
	scope, ok := httpx.Scope(r.Context())
	if !ok || !scope.Allows(env) {
		httpx.Error(w, http.StatusForbidden, fmt.Errorf("scope %q does not permit environment %q", scope, env))
		return false
	}
	return true
}

// allowFlow enforces fine-grained per-flow grants on a change-control action, on top
// of the global RBAC the middleware already checked. Admins always pass; otherwise,
// when the flow has any grants, the caller must hold one for this environment.
// Backward-compatible: a flow with no grants is allowed. Writes a 403 and returns
// false when denied (or 500 on a store error).
func (s *Service) allowFlow(w http.ResponseWriter, r *http.Request, id identity.Identity, flowID, env string) bool {
	if httpx.RoleOf(r.Context()) == auth.RoleAdmin {
		return true
	}
	ok, err := grants.Allowed(r.Context(), s.store, id, flowID, env, id.Actor)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return false
	}
	if !ok {
		httpx.Error(w, http.StatusForbidden, fmt.Errorf("requires a per-flow grant for %q in %q", flowID, env))
		return false
	}
	return true
}

// allowFlowAny is allowFlow for change-control actions not tied to one environment
// (publishing a version, cancelling a schedule): the caller must hold any grant for
// the flow when it is grant-restricted. Admins always pass; an ungranted flow is open.
func (s *Service) allowFlowAny(w http.ResponseWriter, r *http.Request, id identity.Identity, flowID string) bool {
	if httpx.RoleOf(r.Context()) == auth.RoleAdmin {
		return true
	}
	ok, err := grants.AllowedAny(r.Context(), s.store, id, flowID, id.Actor)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return false
	}
	if !ok {
		httpx.Error(w, http.StatusForbidden, fmt.Errorf("requires a per-flow grant for %q", flowID))
		return false
	}
	return true
}

// decideStatus maps a decide error to an HTTP status by its cause, so a client
// mistake (400) and a missing flow (404) are not reported as the same code, and a
// real infrastructure failure surfaces as 500 (retryable) rather than 400.
func decideStatus(err error) int {
	switch {
	case errors.Is(err, command.ErrBadRequest):
		return http.StatusBadRequest
	case errors.Is(err, command.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, command.ErrInProgress):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func (s *Service) runDecide(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	env := r.PathValue("env")
	if !allowEnv(w, r, env) {
		return
	}
	var req decideRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	ref := command.EntityRef{Type: entity.Type(req.EntityType), ID: entity.ID(req.EntityID)}
	correlationID := req.CorrelationID
	if correlationID == "" {
		correlationID = r.Header.Get("X-Correlation-ID")
	}
	invocation := command.Invocation{
		Data: req.Data, Entity: ref,
		IdempotencyKey:    r.Header.Get("Idempotency-Key"),
		BusinessReference: req.BusinessReference, CorrelationID: correlationID,
		Metadata: req.Metadata, Control: req.Control, MockData: req.MockData,
	}
	// Preview ("Test decision") runs the flow without recording anything; the live
	// path records and deduplicates the complete invocation contract.
	var (
		result command.DecideResult
		err    error
	)
	if req.Preview {
		result, err = s.decide.PreviewWithInvocation(
			r.Context(), id, r.PathValue("slug"), env, invocation,
		)
	} else {
		result, err = s.decide.DecideWithInvocation(
			r.Context(), id, r.PathValue("slug"), env, invocation,
		)
	}
	if err != nil {
		httpx.Error(w, decideStatus(err), err)
		return
	}
	httpx.JSON(w, http.StatusOK, decideResponse{
		DecisionID: result.DecisionID, Status: string(result.Status), Data: result.Output,
		Disposition: string(result.Disposition), DispositionReason: result.DispositionReason,
		PreApprovalID: result.PreApprovalID, Error: result.Error, Seq: result.EventSeq,
		ExperimentID: result.ExperimentID, ExperimentCohort: result.ExperimentCohort,
		ExperimentArm: result.ExperimentArm,
	})
}

// maxBatch caps a batch-decide dataset. Unlike backtest (which records nothing),
// every batch row is a real recorded decision, so the cap is conservative.
const maxBatch = 500

type batchRequest struct {
	Dataset    []map[string]any `json:"dataset"`
	EntityType string           `json:"entity_type,omitempty"`
	EntityID   string           `json:"entity_id,omitempty"`
	// EntityKey, when set, reads each row's entity id from that input field so a
	// multi-entity batch records (and seals PII) under the correct per-row subject
	// instead of misattributing every row to a single EntityID.
	EntityKey string `json:"entity_key,omitempty"`
}

type batchResult struct {
	Index       int            `json:"index"`
	EntityID    string         `json:"entity_id,omitempty"`
	DecisionID  string         `json:"decision_id,omitempty"`
	Status      string         `json:"status"` // completed | failed | rejected
	Data        map[string]any `json:"data,omitempty"`
	Disposition string         `json:"disposition,omitempty"`
	Error       string         `json:"error,omitempty"`
	Seq         uint64         `json:"seq,omitempty"`
}

type batchResponse struct {
	Total     int           `json:"total"`
	Completed int           `json:"completed"`
	Failed    int           `json:"failed"`
	Rejected  int           `json:"rejected"`
	Results   []batchResult `json:"results"`
	Seq       uint64        `json:"seq,omitempty"`
}

// decideBatch runs a dataset of inputs through the published flow, recording a
// real decision per row (so they appear in history, metrics, and the audit log).
// A row whose input fails validation/lookup is "rejected" (no decision recorded);
// a row whose flow logic errors is a recorded "failed" decision — the batch call
// itself still returns 200 with a per-row breakdown.
func (s *Service) decideBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req batchRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Dataset) == 0 {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("batch: dataset is empty"))
		return
	}
	if len(req.Dataset) > maxBatch {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("batch: dataset too large (%d > %d)", len(req.Dataset), maxBatch))
		return
	}

	slug, env := r.PathValue("slug"), r.PathValue("env")
	if !allowEnv(w, r, env) {
		return
	}
	resp := batchResponse{Total: len(req.Dataset), Results: make([]batchResult, 0, len(req.Dataset))}
	for i, input := range req.Dataset {
		// Per-row entity id when entity_key is set, else the batch-level EntityID.
		entityID := req.EntityID
		if req.EntityKey != "" {
			entityID = stringField(input, req.EntityKey)
			if entityID == "" {
				resp.Rejected++
				resp.Results = append(resp.Results, batchResult{Index: i, Status: "rejected", Error: "missing entity id field " + req.EntityKey})
				continue
			}
		}
		ref := command.EntityRef{Type: entity.Type(req.EntityType), ID: entity.ID(entityID)}
		res, err := s.decide.Decide(r.Context(), id, slug, env, input, ref)
		if err != nil {
			// A client-level error (bad input / missing flow) rejects only this row.
			// An infrastructure failure (store/replay) is not the row's fault: abort
			// the batch with 500 (retryable) instead of silently recording it — and
			// every remaining row — as a permanent rejection under an overall 200.
			if decideStatus(err) == http.StatusInternalServerError {
				httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("batch: row %d: %w", i, err))
				return
			}
			resp.Rejected++
			resp.Results = append(resp.Results, batchResult{Index: i, EntityID: entityID, Status: "rejected", Error: err.Error()})
			continue
		}
		switch res.Status {
		case domain.StatusCompleted:
			resp.Completed++
		case domain.StatusFailed:
			resp.Failed++
		}
		resp.Results = append(resp.Results, batchResult{
			Index: i, EntityID: entityID, DecisionID: res.DecisionID, Status: string(res.Status), Data: res.Output,
			Disposition: string(res.Disposition), Error: res.Error, Seq: res.EventSeq,
		})
		resp.Seq = max(resp.Seq, res.EventSeq)
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// maxStreamLine caps a single NDJSON input row (1 MiB) on the streaming path.
const maxStreamLine = 1 << 20

// decideStream is the large-job batch path: the request body is NDJSON (one input
// object per line) and the response is NDJSON streamed one result per line, flushed
// as each row decides. Unlike decideBatch it holds no dataset in memory and has no
// row cap, so it scales to very large jobs; entity_type / entity_key come from the
// query string and apply to every row. (A dependency-light alternative to a gRPC/
// Arrow wire — the same recorded decide path, just streamed.)
func (s *Service) decideStream(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	slug, env := r.PathValue("slug"), r.PathValue("env")
	if !allowEnv(w, r, env) {
		return
	}
	entityType := r.URL.Query().Get("entity_type")
	entityKey := r.URL.Query().Get("entity_key")

	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	emit := func(v any) {
		_ = enc.Encode(v)
		if flusher != nil {
			flusher.Flush()
		}
	}

	sc := bufio.NewScanner(r.Body)
	sc.Buffer(make([]byte, 0, 64*1024), maxStreamLine)
	i := -1
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		i++
		out := batchResult{Index: i}
		var input map[string]any
		if err := json.Unmarshal(line, &input); err != nil {
			out.Status = "rejected"
			out.Error = "invalid json: " + err.Error()
			emit(out)
			continue
		}
		entityID := ""
		if entityKey != "" {
			entityID = stringField(input, entityKey)
			if entityID == "" {
				out.Status = "rejected"
				out.Error = "missing entity id field " + entityKey
				emit(out)
				continue
			}
		}
		out.EntityID = entityID
		res, err := s.decide.Decide(r.Context(), id, slug, env, input, command.EntityRef{Type: entity.Type(entityType), ID: entity.ID(entityID)})
		if err != nil {
			if decideStatus(err) == http.StatusInternalServerError {
				// Infra failure: the 200 + body already started, so we cannot change
				// the status. Emit a terminal error line and stop, rather than
				// mislabeling it a per-row client rejection the caller treats as final.
				emit(map[string]string{"error": fmt.Sprintf("infrastructure error at row %d: %s", i, err.Error())})
				return
			}
			out.Status = "rejected"
			out.Error = err.Error()
			emit(out)
			continue
		}
		out.DecisionID, out.Status, out.Data = res.DecisionID, string(res.Status), res.Output
		out.Disposition, out.Error, out.Seq = string(res.Disposition), res.Error, res.EventSeq
		emit(out)
	}
	if err := sc.Err(); err != nil {
		// The 200 + body already started, so surface the read failure as a final line.
		emit(map[string]string{"error": "stream read: " + err.Error()})
	}
}

type preapproveBatchRequest struct {
	Dataset     []map[string]any `json:"dataset"`
	EntityType  string           `json:"entity_type"`
	EntityKey   string           `json:"entity_key"`            // field in each row read as the entity id
	Disposition string           `json:"disposition,omitempty"` // grant rows the policy gave this (default approve)
	ValidDays   int              `json:"valid_days"`
	Note        string           `json:"note,omitempty"`
}

type preapproveResult struct {
	Index         int    `json:"index"`
	EntityID      string `json:"entity_id,omitempty"`
	DecisionID    string `json:"decision_id,omitempty"`
	Status        string `json:"status"` // completed | failed | rejected
	Disposition   string `json:"disposition,omitempty"`
	Granted       bool   `json:"granted"`
	PreApprovalID string `json:"preapproval_id,omitempty"`
	Reason        string `json:"reason,omitempty"` // why a decided row was not granted
	Error         string `json:"error,omitempty"`
	Seq           uint64 `json:"seq,omitempty"`
}

type preapproveBatchResponse struct {
	Total    int                `json:"total"`
	Granted  int                `json:"granted"`
	Skipped  int                `json:"skipped"`  // decided, but disposition did not match (or grant failed)
	Failed   int                `json:"failed"`   // flow logic errored
	Rejected int                `json:"rejected"` // could not decide (missing entity id / validation)
	Results  []preapproveResult `json:"results"`
	Seq      uint64             `json:"seq,omitempty"`
}

// preapproveBatch promotes a population into pre-approvals: each row runs through
// the recorded decide path (applying the flow's bound policy), and every row the
// policy disposes to the target disposition (default approve) is granted a
// time-boxed pre-approval keyed by the row's entity id — its output becomes the
// stored terms. This is the bridge from bulk decisioning to durable pre-decisions.
func (s *Service) preapproveBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req preapproveBatchRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	switch {
	case len(req.Dataset) == 0:
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("preapprove batch: dataset is empty"))
		return
	case len(req.Dataset) > maxBatch:
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("preapprove batch: dataset too large (%d > %d)", len(req.Dataset), maxBatch))
		return
	case req.EntityType == "" || req.EntityKey == "":
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("preapprove batch: entity_type and entity_key are required"))
		return
	case req.ValidDays <= 0:
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("preapprove batch: valid_days must be positive"))
		return
	}
	target := req.Disposition
	if target == "" {
		target = string(policy.Approve)
	}
	if target != string(policy.Approve) && target != string(policy.Decline) {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("preapprove batch: disposition must be approve or decline"))
		return
	}

	slug, env := r.PathValue("slug"), r.PathValue("env")
	if !allowEnv(w, r, env) {
		return
	}
	resp := preapproveBatchResponse{Total: len(req.Dataset), Results: make([]preapproveResult, 0, len(req.Dataset))}
	for i, input := range req.Dataset {
		row := preapproveResult{Index: i, EntityID: stringField(input, req.EntityKey)}
		if row.EntityID == "" {
			row.Status, row.Reason = "rejected", "missing entity id field "+req.EntityKey
			resp.Rejected++
			resp.Results = append(resp.Results, row)
			continue
		}
		res, err := s.decide.Decide(r.Context(), id, slug, env, input,
			command.EntityRef{Type: entity.Type(req.EntityType), ID: entity.ID(row.EntityID)})
		if err != nil {
			row.Status, row.Error = "rejected", err.Error()
			resp.Rejected++
			resp.Results = append(resp.Results, row)
			continue
		}
		row.DecisionID, row.Status, row.Disposition = res.DecisionID, string(res.Status), string(res.Disposition)
		row.Seq = res.EventSeq
		resp.Seq = max(resp.Seq, res.EventSeq)
		switch {
		case res.Status != domain.StatusCompleted:
			row.Reason = "decision " + string(res.Status)
			resp.Failed++
		case string(res.Disposition) != target:
			row.Reason = "disposition " + dispositionOrNone(string(res.Disposition))
			resp.Skipped++
		default:
			terms, mErr := json.Marshal(res.Output)
			if mErr != nil {
				row.Reason = "terms: " + mErr.Error()
				resp.Skipped++
				break
			}
			paID, grantEvent, gErr := s.pa.Grant(r.Context(), id, preapproval.GrantCmd{
				EntityType: req.EntityType, EntityID: row.EntityID, Disposition: target,
				Terms: terms, FlowSlug: slug, ValidDays: req.ValidDays, Note: req.Note,
			})
			if gErr != nil {
				row.Reason = "grant: " + gErr.Error()
				resp.Skipped++
				break
			}
			row.Granted, row.PreApprovalID = true, paID
			row.Seq = grantEvent.Seq
			resp.Seq = max(resp.Seq, grantEvent.Seq)
			resp.Granted++
		}
		resp.Results = append(resp.Results, row)
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// stringField reads a dataset field as a string id (numbers are formatted without
// scientific notation so an integer-looking id stays stable).
func stringField(m map[string]any, key string) string {
	switch v := m[key].(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func dispositionOrNone(d string) string {
	if d == "" {
		return "none"
	}
	return d
}

func (s *Service) listDecisions(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	filter, err := decisionFilter(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	page, err := history.ListPage(r.Context(), s.store, id, filter)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	// Fail closed: if the masking config can't be read, surface the error rather
	// than serving records that should have been masked.
	fields, ferr := privacy.Fields(r.Context(), s.store, id)
	if ferr != nil {
		httpx.Error(w, http.StatusInternalServerError, ferr)
		return
	}
	for i := range page.Records {
		page.Records[i] = maskRecord(page.Records[i], fields)
	}
	// The per-node trace is heavy and belongs on the detail endpoint; a list caller
	// can drop it for a lighter response (it defaults to included for back-compat).
	if !includeNodeResults(r) {
		for i := range page.Records {
			page.Records[i].Nodes = nil
			page.Records[i].TimeOrdered = nil
		}
	}
	httpx.JSON(w, http.StatusOK, page)
}

func (s *Service) decisionSummary(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	summary, err := history.SummarizeExecution(r.Context(), s.store, id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.JSON(w, http.StatusOK, summary)
}

// decisionFilter parses the Decisions list query string: flow/env/status/variant,
// subject and caller tracking dimensions, a cross-reference search q, an RFC3339
// time range (start_time/end_time, with since/until accepted as aliases), and
// limit/offset.
func decisionFilter(r *http.Request) (history.Filter, error) {
	q := r.URL.Query()
	metadata, err := metadataFilter(q)
	if err != nil {
		return history.Filter{}, err
	}
	limit, err := decisionPageInt("limit", q.Get("limit"))
	if err != nil {
		return history.Filter{}, err
	}
	offset, err := decisionPageInt("offset", q.Get("offset"))
	if err != nil {
		return history.Filter{}, err
	}
	f := history.Filter{
		Slug: q.Get("flow"), Environment: q.Get("env"),
		Status: q.Get("status"), Variant: q.Get("variant"),
		EntityType: q.Get("entity_type"), EntityID: q.Get("entity_id"),
		BusinessReference: q.Get("business_reference"), CorrelationID: q.Get("correlation_id"),
		Metadata: metadata, Query: q.Get("q"), Limit: limit, Offset: offset,
	}
	// A malformed bound is refused rather than dropped. Dropping it returned the
	// UNFILTERED set for a caller who believes they are looking at a time window —
	// the answer looks like data rather than like an error, so a typo in a date
	// silently widens an audit or a metrics read to everything.
	since, err := optionalTime(firstNonEmpty(q.Get("start_time"), q.Get("since")))
	if err != nil {
		return history.Filter{}, fmt.Errorf("start_time/since: %w", err)
	}
	until, err := optionalTime(firstNonEmpty(q.Get("end_time"), q.Get("until")))
	if err != nil {
		return history.Filter{}, fmt.Errorf("end_time/until: %w", err)
	}
	f.Since, f.Until = since, until
	return f, nil
}

func decisionPageInt(name, raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", name)
	}
	if name == "limit" && value > history.MaxPageSize {
		return 0, fmt.Errorf("limit must be at most %d", history.MaxPageSize)
	}
	return value, nil
}

// metadataFilter implements OpenAPI deepObject query encoding:
// metadata[channel]=branch. Only top-level scalar values are indexed; repeated
// keys are rejected so a caller never receives an ambiguously widened result.
func metadataFilter(query url.Values) (map[string]string, error) {
	const prefix = "metadata["
	var fields map[string]string
	for parameter, values := range query {
		if !strings.HasPrefix(parameter, prefix) {
			continue
		}
		if !strings.HasSuffix(parameter, "]") || len(parameter) <= len(prefix)+1 {
			return nil, fmt.Errorf("metadata filter %q must use metadata[field]", parameter)
		}
		if len(values) != 1 {
			return nil, fmt.Errorf("metadata filter %q must have exactly one value", parameter)
		}
		if fields == nil {
			fields = make(map[string]string)
		}
		fields[parameter[len(prefix):len(parameter)-1]] = values[0]
	}
	return fields, nil
}

// optionalTime parses an RFC3339 bound. An absent bound is the zero time (no
// bound); a present but unparseable one is an error.
func optionalTime(v string) (time.Time, error) {
	if strings.TrimSpace(v) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not an RFC3339 timestamp", v)
	}
	return t, nil
}

// includeNodeResults reports whether the list should carry each decision's per-node
// trace. It defaults to true (back-compat); pass include_node_results=false to omit.
func includeNodeResults(r *http.Request) bool {
	switch strings.ToLower(r.URL.Query().Get("include_node_results")) {
	case "false", "0", "no":
		return false
	default:
		return true
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

func (s *Service) getDecision(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	rec, found, err := history.Read(r.Context(), s.store, id, r.PathValue("decision_id"))
	if found && err == nil {
		rec, err = s.maskRecord(r.Context(), id, rec)
	}
	httpx.WriteOne(w, rec, found, err, "decision not found")
}

// resumeDecision un-pauses a decision suspended at a durable human task, injecting the
// reviewer's outcome so the flow runs on to a terminal. POST /v1/decisions/{id}/resume
// with {"outcome": {...}} — the outcome fields are merged into the decision's record.
func (s *Service) resumeDecision(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req struct {
		Outcome map[string]any `json:"outcome"`
	}
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	// Resuming completes a real decision in the suspended decision's environment,
	// so it carries the same scope gate as the decide path itself.
	rec, found, err := history.Read(r.Context(), s.store, id, r.PathValue("decision_id"))
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusBadRequest, fmt.Errorf("decision-engine: unknown decision %q", r.PathValue("decision_id")))
		return
	}
	if !allowEnv(w, r, rec.Environment) {
		return
	}
	res, err := s.decide.ResumeDecision(r.Context(), id, r.PathValue("decision_id"), req.Outcome)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"decision_id": res.DecisionID,
		"status":      res.Status,
		"disposition": res.Disposition,
		"seq":         res.EventSeq,
	})
}

// maskRecord masks the configured sensitive fields in a decision record's input,
// output, and per-node outputs at the read boundary (the raw event log is intact).
func (s *Service) maskRecord(ctx context.Context, id identity.Identity, rec history.Record) (history.Record, error) {
	// Unseal crypto-shredded PII first (or surface "[erased]" once the subject is
	// erased), then apply read-boundary masking.
	if s.eraser != nil && rec.EntityType != "" && rec.EntityID != "" {
		subject := rec.EntityType + "/" + rec.EntityID
		// An erased subject yields "[erased]" inside OpenFields (not an error), so a
		// non-nil error is a genuine vault/decrypt fault — fail loudly.
		d, err := s.eraser.OpenFields(ctx, id, subject, rec.Data)
		if err != nil {
			return history.Record{}, fmt.Errorf("decision-engine: unseal data: %w", err)
		}
		rec.Data = d
		o, err := s.eraser.OpenFields(ctx, id, subject, rec.Output)
		if err != nil {
			return history.Record{}, fmt.Errorf("decision-engine: unseal output: %w", err)
		}
		rec.Output = o
		m, err := s.eraser.OpenFields(ctx, id, subject, rec.Metadata)
		if err != nil {
			return history.Record{}, fmt.Errorf("decision-engine: unseal metadata: %w", err)
		}
		rec.Metadata = m
		suspend, err := s.eraser.OpenFields(ctx, id, subject, rec.SuspendState)
		if err != nil {
			return history.Record{}, fmt.Errorf("decision-engine: unseal suspend state: %w", err)
		}
		rec.SuspendState = suspend
		// Node-trace outputs are sealed at write time too — unseal them here (or
		// surface "[erased]") so the trace stays readable while erasure still shreds.
		for i := range rec.Nodes {
			n, err := s.eraser.OpenFields(ctx, id, subject, rec.Nodes[i].Output)
			if err != nil {
				return history.Record{}, fmt.Errorf("decision-engine: unseal node %q: %w", rec.Nodes[i].NodeID, err)
			}
			rec.Nodes[i].Output = n
		}
		for i := range rec.Effects {
			output, err := s.eraser.OpenFields(ctx, id, subject, rec.Effects[i].Output)
			if err != nil {
				return history.Record{}, fmt.Errorf(
					"decision-engine: unseal effect %q: %w",
					rec.Effects[i].EffectID, err,
				)
			}
			rec.Effects[i].Output = output
		}
	}
	// Fail closed: a masking-config read error must block the record, not serve it raw.
	fields, err := privacy.Fields(ctx, s.store, id)
	if err != nil {
		return history.Record{}, fmt.Errorf("decision-engine: read privacy config: %w", err)
	}
	return maskRecord(rec, fields), nil
}

func maskRecord(rec history.Record, fields map[string]bool) history.Record {
	if len(fields) == 0 {
		return rec
	}
	rec.Data = privacy.Mask(rec.Data, fields)
	rec.Output = privacy.Mask(rec.Output, fields)
	rec.Metadata = privacy.Mask(rec.Metadata, fields)
	rec.SuspendState = privacy.Mask(rec.SuspendState, fields)
	for i := range rec.Nodes {
		rec.Nodes[i].Output = privacy.Mask(rec.Nodes[i].Output, fields)
	}
	for i := range rec.Effects {
		rec.Effects[i].Output = privacy.Mask(rec.Effects[i].Output, fields)
	}
	return rec
}

func (s *Service) metrics(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	m, found, err := analytics.Read(r.Context(), s.store, id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		// A flow with no decisions yet has zero metrics, not a 404.
		m = analytics.FlowMetrics{FlowID: flowID, ByEnvironment: map[string]int{}, ByVersion: map[int]int{}, ByVariant: map[string]analytics.VariantStats{}}
	}
	httpx.JSON(w, http.StatusOK, m)
}

type sloRequest struct {
	SuccessTarget   float64 `json:"success_target"`
	LatencyTargetMS int64   `json:"latency_target_ms"`
	WindowDays      int     `json:"window_days"`
}

// getSLO returns a flow's configured objectives (null when none) and its current
// attainment computed from the live metrics.
func (s *Service) getSLO(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	fv, found, err := flows.Read(r.Context(), s.store, id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("flow not found"))
		return
	}
	m, _, err := analytics.Read(r.Context(), s.store, id, flowID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	resp := map[string]any{"slo": fv.SLO}
	if fv.SLO != nil {
		// A read, not a recorded decision, so wall-clock now() is fine — the rolling
		// window ends at the moment the operator asks.
		resp["attainment"] = analytics.AttainmentWindow(m, fv.SLO.SuccessTarget, fv.SLO.LatencyTargetMS, time.Now(), fv.SLO.WindowDays)
	}
	httpx.JSON(w, http.StatusOK, resp)
}

// setSLO records a flow's objectives (a zeroed body clears them).
func (s *Service) setSLO(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	var req sloRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	slo := events.SLOConfig{SuccessTarget: req.SuccessTarget, LatencyTargetMS: req.LatencyTargetMS, WindowDays: req.WindowDays}
	e, err := s.cmd.SetSLO(r.Context(), id, domain.SetSLO{FlowID: r.PathValue("flow_id"), SLO: slo})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"slo": slo, "event_id": e.ID, "seq": e.Seq})
}
