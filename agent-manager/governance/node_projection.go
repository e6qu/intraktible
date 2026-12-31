// SPDX-License-Identifier: AGPL-3.0-or-later

package governance

import (
	"context"
	"fmt"
	"net/http"
	"time"

	engine "github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// CollectionNodeRuns holds one document per call a decision's AI node made to a
// deployed release.
const CollectionNodeRuns = "agent_node_runs"

// maxListedNodeRuns bounds the calls returned beside a deployment's totals.
const maxListedNodeRuns = 50

// NodeRunView is one call a decision's AI node made to a deployed release.
type NodeRunView struct {
	Org          string             `json:"org"`
	Workspace    string             `json:"workspace"`
	RunID        string             `json:"run_id"`
	TemplateID   string             `json:"template_id"`
	Release      int                `json:"release"`
	DeploymentID string             `json:"deployment_id"`
	Environment  engine.Environment `json:"environment"`
	NodeID       string             `json:"node_id"`
	EffectKey    string             `json:"effect_key,omitempty"`
	Attempt      int                `json:"attempt,omitempty"`
	Status       NodeRunStatus      `json:"status"`
	NodeRunUsage
	ToolCalls   []ToolExecution `json:"tool_calls,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	RequestedBy string          `json:"requested_by"`
	RequestedAt time.Time       `json:"requested_at"`
	ClosedAt    time.Time       `json:"closed_at,omitzero"`
	Seq         uint64          `json:"seq"`
}

// NodeRunTotals sums every call one deployment has served to decisions.
type NodeRunTotals struct {
	Runs         int     `json:"runs"`
	Completed    int     `json:"completed"`
	Failed       int     `json:"failed"`
	Running      int     `json:"running"`
	PromptTokens int     `json:"prompt_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

func applyNodeRunRequested(ctx context.Context, event eventlog.Envelope, st store.Store) error {
	var payload NodeRunRequested
	if err := decodeEvent(event, &payload); err != nil {
		return err
	}
	if payload.RunID == "" || payload.DeploymentID == "" {
		return fmt.Errorf("agent governance: invalid node run request at seq %d", event.Seq)
	}
	if _, err := requireRelease(ctx, st, event, payload.TemplateID, payload.Release); err != nil {
		return err
	}
	return store.PutDoc(ctx, st, CollectionNodeRuns, store.Key(event.Org, event.Workspace, payload.RunID), NodeRunView{
		Org: event.Org, Workspace: event.Workspace, RunID: payload.RunID,
		TemplateID: payload.TemplateID, Release: payload.Release,
		DeploymentID: payload.DeploymentID, Environment: payload.Environment,
		NodeID: payload.NodeID, EffectKey: payload.EffectKey, Attempt: payload.Attempt,
		Status: NodeRunRunning, RequestedBy: payload.RequestedBy,
		RequestedAt: payload.RequestedAt, Seq: event.Seq,
	})
}

func applyNodeRunCompleted(ctx context.Context, event eventlog.Envelope, st store.Store) error {
	var payload NodeRunCompletedEvent
	if err := decodeEvent(event, &payload); err != nil {
		return err
	}
	return closeNodeRunView(ctx, event, st, payload.RunID, func(view *NodeRunView) {
		view.Status, view.NodeRunUsage = NodeRunCompleted, payload.NodeRunUsage
		view.ToolCalls, view.ClosedAt = payload.ToolCalls, payload.CompletedAt
	})
}

func applyNodeRunFailed(ctx context.Context, event eventlog.Envelope, st store.Store) error {
	var payload NodeRunFailedEvent
	if err := decodeEvent(event, &payload); err != nil {
		return err
	}
	return closeNodeRunView(ctx, event, st, payload.RunID, func(view *NodeRunView) {
		view.Status, view.NodeRunUsage = NodeRunFailed, payload.NodeRunUsage
		view.Reason, view.ClosedAt = payload.Reason, payload.FailedAt
	})
}

func closeNodeRunView(
	ctx context.Context,
	event eventlog.Envelope,
	st store.Store,
	runID string,
	mutate func(*NodeRunView),
) error {
	key := store.Key(event.Org, event.Workspace, runID)
	view, found, err := store.GetDoc[NodeRunView](ctx, st, CollectionNodeRuns, key)
	if err != nil {
		return err
	}
	if !found || view.Status != NodeRunRunning {
		return fmt.Errorf(
			"agent governance: event at seq %d references no open node run %q", event.Seq, runID,
		)
	}
	mutate(&view)
	view.Seq = event.Seq
	return store.PutDoc(ctx, st, CollectionNodeRuns, key, view)
}

// ListNodeRuns returns every call one deployment served, newest first.
func ListNodeRuns(
	ctx context.Context,
	st store.Store,
	id identity.Identity,
	deploymentID string,
) ([]NodeRunView, error) {
	return store.QueryDocs(ctx, st, CollectionNodeRuns, store.Key(id.Org, id.Workspace, ""),
		func(view NodeRunView) bool { return view.DeploymentID == deploymentID },
		func(a, b NodeRunView) bool { return a.Seq > b.Seq })
}

func totalNodeRuns(runs []NodeRunView) NodeRunTotals {
	var totals NodeRunTotals
	for _, run := range runs {
		totals.Runs++
		switch run.Status {
		case NodeRunCompleted:
			totals.Completed++
		case NodeRunFailed:
			totals.Failed++
		case NodeRunRunning:
			totals.Running++
		}
		totals.PromptTokens += run.PromptTokens
		totals.OutputTokens += run.OutputTokens
		totals.CostUSD += run.CostUSD
	}
	return totals
}

func (s *Service) listNodeRuns(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.Caller(w, r)
	if !ok {
		return
	}
	deploymentID := r.PathValue("deployment_id")
	if _, found, err := ReadDeployment(r.Context(), s.store, id, deploymentID); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	} else if !found {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("agent deployment not found"))
		return
	}
	runs, err := ListNodeRuns(r.Context(), s.store, id, deploymentID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	totals := totalNodeRuns(runs)
	if len(runs) > maxListedNodeRuns {
		runs = runs[:maxListedNodeRuns]
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"totals": totals, "node_runs": runs})
}
