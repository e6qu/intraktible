// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/vm"

	"github.com/e6qu/intraktible/decision-engine/events"
)

// evalContext carries the per-execution wall-clock deadline down to the leaf
// evaluators (expr and Starlark), so a pathological expression a flow author ships
// is cut off rather than hanging the synchronous decide. A nil/Background ctx
// (the plain Execute path) imposes no deadline.
type evalContext struct {
	ctx context.Context
}

// RunStatus is the terminal outcome of executing a flow. A named type (mirroring
// case-manager's CaseStatus) so a status can't be a typo'd bare string in the
// decision core or its result family; it is JSON wire-compatible with a plain string.
type RunStatus string

// Decision run status values. Suspended is non-terminal: a flow that pauses at a
// human-task (a manual_review node configured to suspend) records a suspended run
// and resumes — to completion or failure — once a reviewer acts.
const (
	StatusCompleted RunStatus = "completed"
	StatusFailed    RunStatus = "failed"
	StatusSuspended RunStatus = "suspended"
)

// Valid reports whether s is a known run status.
func (s RunStatus) Valid() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusSuspended
}

// NodeResult is one node's evaluation output, captured in execution order.
type NodeResult struct {
	NodeID string          `json:"node_id"`
	Type   events.NodeType `json:"type"`
	Output json.RawMessage `json:"output,omitempty"`
}

// Run is the result of executing a flow against an input. It always carries the
// per-node trace; on failure Status is StatusFailed and Err/FailedNode are set
// (the failure is reported, never swallowed).
type Run struct {
	Status     RunStatus      `json:"status"`
	Output     map[string]any `json:"output,omitempty"`
	Results    []NodeResult   `json:"results"`
	FailedNode string         `json:"failed_node,omitempty"`
	Err        string         `json:"error,omitempty"`
	// Suspend is set only when Status is StatusSuspended: the durable instance state
	// needed to resume the flow from where a human-task paused it.
	Suspend *SuspendState `json:"suspend,omitempty"`
}

// SuspendState is the captured state of a flow paused at a human-task (a manual_review
// node with suspend set). It is persisted as a DecisionSuspended event so the decision
// resumes deterministically: the record (every computed field at the pause), the node
// to resume into, where to inject the reviewer's outcome, and the case fields.
type SuspendState struct {
	NodeID    string           `json:"node_id"`
	Resume    string           `json:"resume_node"`
	OutputKey string           `json:"output_key"`
	Record    map[string]any   `json:"record"`
	Case      ManualReviewCase `json:"case"`
}

// ManualReviewCase is the case escalation a suspended human-task opens.
type ManualReviewCase struct {
	CompanyName string `json:"company_name"`
	CaseType    string `json:"case_type"`
	SLADays     int    `json:"sla_days"`
}

// NodeObserver is notified around each node's evaluation during ExecuteObserved.
// NodeStart is called just before a node runs and returns a finish callback
// invoked with the node's error (nil on success). It lets the imperative shell
// time or trace node execution WITHOUT the pure core importing any effect package
// — the core knows only this tiny interface, and the observer (with its spans)
// lives in the shell. A nil observer disables it, which is exactly plain Execute.
type NodeObserver interface {
	NodeStart(nodeID string, nodeType events.NodeType) func(err error)
}

// Execute runs a (validated, acyclic) flow graph against input and returns the
// ordered node trace plus the final output. It is pure and deterministic: the
// same graph and input always yield the same Run, which is the prerequisite for
// replay. Expression evaluation (expr-lang) is side-effect free.
//
// The MVP executes Input, Assignment, Rule, Split, and Output nodes; any other
// node type fails loudly until its engine lands.
func Execute(g events.Graph, input map[string]any) Run {
	return ExecuteObserved(g, input, nil)
}

// ExecuteObserved is Execute with an optional per-node observer (used by the
// decide shell to open a tracing span per node). The observer never affects the
// result — it is called purely for its side effect in the shell — so the function
// stays deterministic and replay-stable for any given graph+input.
func ExecuteObserved(g events.Graph, input map[string]any, obs NodeObserver) Run {
	return ExecuteContext(context.Background(), g, input, obs)
}

// ExecuteContext is ExecuteObserved with a context whose deadline bounds the
// per-node expression and Code (Starlark) evaluation: a CPU-heavy expression a
// flow author ships can't tie up the synchronous decide indefinitely — it is cut
// off with a deadline error instead. The context only bounds wall-clock; the
// result stays deterministic for any graph+input that completes within it.
func ExecuteContext(runCtx context.Context, g events.Graph, input map[string]any, obs NodeObserver) Run {
	state := StartExecution(g, input)
	for {
		step := AdvanceExecution(runCtx, g, state, obs)
		if step.Run != nil {
			return *step.Run
		}
		req := *step.Effect
		value, err := preResolvedValue(step.State.Record, req)
		if err != nil {
			run := Run{Status: StatusCompleted, Results: step.State.Results}
			run.Results = append(run.Results, NodeResult{NodeID: req.NodeID, Type: nodeTypeForEffect(req.Kind)})
			return fail(run, req.NodeID, err.Error())
		}
		if obs != nil {
			done := obs.NodeStart(req.NodeID, nodeTypeForEffect(req.Kind))
			state, err = ResolveEffect(g, step.State, req, value)
			done(err)
		} else {
			state, err = ResolveEffect(g, step.State, req, value)
		}
		if err != nil {
			run := Run{Status: StatusCompleted, Results: step.State.Results}
			return fail(run, req.NodeID, err.Error())
		}
	}
}

// Resume continues a flow that paused at a human-task, from the saved instance state,
// after injecting the reviewer's outcome into the record. It is the deterministic
// counterpart of the suspend in walk: same graph + same captured record + same outcome
// always yields the same completion, which is what keeps a resumed decision replayable.
func Resume(g events.Graph, s SuspendState, outcome map[string]any) Run {
	state := ResumeExecution(s, outcome)
	if state.NextNode == "" {
		return Run{Status: StatusCompleted, Output: cloneContext(state.Record)}
	}
	for {
		step := AdvanceExecution(context.Background(), g, state, nil)
		if step.Run != nil {
			return *step.Run
		}
		req := *step.Effect
		value, err := preResolvedValue(step.State.Record, req)
		if err != nil {
			run := Run{Status: StatusCompleted, Results: step.State.Results}
			run.Results = append(run.Results, NodeResult{NodeID: req.NodeID, Type: nodeTypeForEffect(req.Kind)})
			return fail(run, req.NodeID, err.Error())
		}
		state, err = ResolveEffect(g, step.State, req, value)
		if err != nil {
			run := Run{Status: StatusCompleted, Results: step.State.Results}
			return fail(run, req.NodeID, err.Error())
		}
	}
}

func indexGraph(g events.Graph) (map[string]events.Node, map[string][]events.Edge) {
	nodes := make(map[string]events.Node, len(g.Nodes))
	for _, n := range g.Nodes {
		nodes[n.ID] = n
	}
	outgoing := make(map[string][]events.Edge)
	for _, e := range g.Edges {
		outgoing[e.From] = append(outgoing[e.From], e)
	}
	return nodes, outgoing
}

func preResolvedValue(record map[string]any, req EffectRequest) (any, error) {
	bucket, ok := record[string(req.Kind)].(map[string]any)
	if !ok {
		return nil, fmt.Errorf(
			"decision-engine: %s node %q has no resolved data (no %s provider configured?)",
			req.Kind, req.NodeID, effectProviderName(req.Kind),
		)
	}
	value, ok := bucket[req.Output]
	if !ok {
		return nil, fmt.Errorf("decision-engine: %s node %q output %q was not resolved", req.Kind, req.NodeID, req.Output)
	}
	return value, nil
}

func effectProviderName(kind EffectKind) string {
	switch kind {
	case EffectConnect:
		return "connector"
	case EffectAI:
		return "agent"
	case EffectPredict:
		return "model"
	default:
		return "effect"
	}
}

func nodeTypeForEffect(kind EffectKind) events.NodeType {
	switch kind {
	case EffectConnect:
		return events.NodeConnect
	case EffectAI:
		return events.NodeAI
	case EffectPredict:
		return events.NodePredict
	default:
		return ""
	}
}

// caseFrom extracts the case-escalation fields from a manual_review node's output.
func caseFrom(output any) ManualReviewCase {
	m := asMap(output)
	c := ManualReviewCase{}
	if s, ok := m["company_name"].(string); ok {
		c.CompanyName = s
	}
	if s, ok := m["case_type"].(string); ok {
		c.CaseType = s
	}
	switch v := m["sla_days"].(type) {
	case int:
		c.SLADays = v
	case float64:
		c.SLADays = int(v)
	}
	return c
}

func evalNode(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	switch n.Type {
	case events.NodeInput:
		return map[string]any{}, firstEdge(edges), nil
	case events.NodeAssignment:
		return evalAssignment(ec, n, ctx, edges)
	case events.NodeRule:
		return evalRule(ec, n, ctx, edges)
	case events.NodeSplit:
		return evalSplit(ec, n, ctx, edges)
	case events.NodeScorecard:
		return evalScorecard(ec, n, ctx, edges)
	case events.NodeDecisionTable:
		return evalDecisionTable(ec, n, ctx, edges)
	case events.NodeMatrix2D:
		return evalMatrix(ec, n, ctx, edges)
	case events.NodeCode:
		return evalCode(ec, n, ctx, edges)
	case events.NodeConnect:
		return evalConnect(n, ctx, edges)
	case events.NodeAI:
		return evalAI(n, ctx, edges)
	case events.NodePredict:
		return evalPredict(n, ctx, edges)
	case events.NodeManualReview:
		return evalManualReview(ec, n, ctx, edges)
	case events.NodeReason:
		return evalReason(ec, n, ctx, edges)
	case events.NodeOutput:
		return evalOutput(n, ctx)
	default:
		return nil, "", fmt.Errorf("decision-engine: node %q has no execution engine for type %q", n.ID, n.Type)
	}
}

func evalAssignment(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg assignmentConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	applied := make(map[string]any, len(cfg.Assignments))
	for _, a := range cfg.Assignments {
		v, err := evalAny(ec, a.Expr, ctx)
		if err != nil {
			return nil, "", fmt.Errorf("decision-engine: node %q assignment %q: %w", n.ID, a.Target, err)
		}
		ctx[a.Target] = v
		applied[a.Target] = v
	}
	return applied, firstEdge(edges), nil
}

func evalRule(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg ruleConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	applied := make(map[string]any)
	for i, r := range cfg.Rules {
		match, err := evalBool(ec, r.When, ctx)
		if err != nil {
			return nil, "", fmt.Errorf("decision-engine: node %q rule %d condition: %w", n.ID, i, err)
		}
		if !match {
			continue
		}
		for _, a := range r.Then {
			v, err := evalAny(ec, a.Expr, ctx)
			if err != nil {
				return nil, "", fmt.Errorf("decision-engine: node %q rule %d assignment %q: %w", n.ID, i, a.Target, err)
			}
			ctx[a.Target] = v
			applied[a.Target] = v
		}
	}
	return applied, firstEdge(edges), nil
}

func evalSplit(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg splitConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	match, err := evalBool(ec, cfg.Condition, ctx)
	if err != nil {
		return nil, "", fmt.Errorf("decision-engine: node %q split condition: %w", n.ID, err)
	}
	branch := splitBranchNo
	if match {
		branch = splitBranchYes
	}
	next := edgeForBranch(edges, branch)
	if next == "" {
		return nil, "", fmt.Errorf("decision-engine: node %q split has no %q branch edge", n.ID, branch)
	}
	return map[string]any{"branch": branch}, next, nil
}

func evalScorecard(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg scorecardConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	output := cfg.Output
	if output == "" {
		output = "score"
	}
	var score float64
	for i, f := range cfg.Factors {
		match, err := evalBool(ec, f.When, ctx)
		if err != nil {
			return nil, "", fmt.Errorf("decision-engine: node %q factor %d: %w", n.ID, i, err)
		}
		if match {
			score += f.Weight
		}
	}
	ctx[output] = score
	out := map[string]any{output: score}
	if band, ok := scorecardBandFor(cfg.Bands, score); ok {
		bandKey := cfg.Band
		if bandKey == "" {
			bandKey = "band"
		}
		ctx[bandKey] = band.Label
		out[bandKey] = band.Label
		if len(band.ReasonCodes) > 0 {
			codes := existingReasonCodes(ctx)
			for _, rc := range band.ReasonCodes {
				codes = append(codes, map[string]any{"code": rc.Code, "description": rc.Description})
			}
			ctx[reasonCodesField] = codes
			out[reasonCodesField] = codes
		}
	}
	return out, firstEdge(edges), nil
}

// scorecardBandFor selects the band the score falls into: the highest Min the score
// reaches (>=). ok is false when no band's Min is met, so a score below the lowest
// floor is left ungraded rather than forced into a band.
func scorecardBandFor(bands []scorecardBand, score float64) (scorecardBand, bool) {
	best := -1
	for i, b := range bands {
		if score >= b.Min && (best == -1 || b.Min > bands[best].Min) {
			best = i
		}
	}
	if best < 0 {
		return scorecardBand{}, false
	}
	return bands[best], true
}

// reasonCodesField is the reserved context/output key that accumulates structured
// adverse-action reason codes. The Output node always surfaces it.
const reasonCodesField = "reason_codes"

// evalReason appends a {code, description} entry for every reason whose condition
// holds to the reserved reason_codes list, accumulating across the flow.
func evalReason(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg reasonConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	codes := existingReasonCodes(ctx)
	added := make([]any, 0, len(cfg.Reasons))
	for i, r := range cfg.Reasons {
		match, err := evalBool(ec, r.When, ctx)
		if err != nil {
			return nil, "", fmt.Errorf("decision-engine: node %q reason %d condition: %w", n.ID, i, err)
		}
		if !match {
			continue
		}
		code := map[string]any{"code": r.Code, "description": r.Description}
		codes = append(codes, code)
		added = append(added, code)
	}
	ctx[reasonCodesField] = codes
	return map[string]any{reasonCodesField: added}, firstEdge(edges), nil
}

// existingReasonCodes returns a copy of the accumulated reason_codes list (empty
// when absent or the wrong shape) so Reason nodes append without aliasing ctx.
func existingReasonCodes(ctx map[string]any) []any {
	if v, ok := ctx[reasonCodesField].([]any); ok {
		return append([]any{}, v...)
	}
	return []any{}
}

// hitPolicy is a DMN-style decision-table hit policy. It is a named type so the
// resolution switch below ranges over typed constants rather than bare string
// literals — a mistyped policy name fails to compile instead of silently falling
// through to the runtime "unknown hit policy" error.
type hitPolicy string

// DMN-style hit policies for the decision table.
const (
	hitFirst     hitPolicy = "first"
	hitUnique    hitPolicy = "unique"
	hitAny       hitPolicy = "any"
	hitRuleOrder hitPolicy = "rule_order"
	hitCollect   hitPolicy = "collect"
)

func evalDecisionTable(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg decisionTableConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	hit := hitPolicy(strings.ToLower(strings.TrimSpace(cfg.Hit)))
	if hit == "" {
		// Back-compat with the predecessor "mode" field: "all" applied every
		// matching row in order (last write wins per target); anything else was FIRST.
		if strings.EqualFold(strings.TrimSpace(cfg.Mode), "all") {
			return evalTableApplyAll(ec, n, cfg, ctx, edges)
		}
		hit = hitFirst
	}

	// Evaluate matching rows against the input context (rules are independent — a
	// row's outputs are not visible to other rows). FIRST stops at the first match.
	type rowOutput struct {
		idx     int
		outputs map[string]any
	}
	var matched []rowOutput
	for i, row := range cfg.Rows {
		// Conditions read the input context; outputs write to a per-row scratch env
		// (a clone) so a later output in the SAME row can read an earlier one without
		// leaking across rows.
		out, ok, err := evalTableRow(ec, n.ID, i, row, ctx, cloneEnv(ctx))
		if err != nil {
			return nil, "", err
		}
		if !ok {
			continue
		}
		matched = append(matched, rowOutput{i, out})
		if hit == hitFirst {
			break
		}
	}

	applied := make(map[string]any)
	switch hit {
	case hitFirst, hitUnique, hitAny:
		if hit == hitUnique && len(matched) > 1 {
			return nil, "", fmt.Errorf("decision-engine: node %q UNIQUE hit policy: %d rows matched", n.ID, len(matched))
		}
		if hit == hitAny {
			// Compare every matched row to the first. Ranging the full slice (not
			// matched[1:]) is safe when no row matched — matched[1:] would panic with
			// slice bounds [1:0], and the len>0 guard below is too late.
			for _, m := range matched {
				if !reflect.DeepEqual(m.outputs, matched[0].outputs) {
					return nil, "", fmt.Errorf("decision-engine: node %q ANY hit policy: matching rows produce conflicting outputs", n.ID)
				}
			}
		}
		if len(matched) > 0 {
			for k, v := range matched[0].outputs {
				ctx[k] = v
				applied[k] = v
			}
		}
	case hitRuleOrder, hitCollect:
		agg := ""
		if hit == hitCollect {
			agg = strings.ToLower(strings.TrimSpace(cfg.Aggregate))
		}
		// Collect each target's values across matching rows, in rule (then output-
		// declaration) order, then reduce by the aggregator.
		lists := map[string][]any{}
		var order []string
		for _, m := range matched {
			for _, a := range cfg.Rows[m.idx].Outputs {
				if _, seen := lists[a.Target]; !seen {
					order = append(order, a.Target)
				}
				lists[a.Target] = append(lists[a.Target], m.outputs[a.Target])
			}
		}
		for _, target := range order {
			v, err := aggregateValues(agg, lists[target])
			if err != nil {
				return nil, "", fmt.Errorf("decision-engine: node %q COLLECT %q of %q: %w", n.ID, agg, target, err)
			}
			ctx[target] = v
			applied[target] = v
		}
	default:
		return nil, "", fmt.Errorf("decision-engine: node %q unknown hit policy %q", n.ID, hit)
	}
	return applied, firstEdge(edges), nil
}

// evalTableApplyAll is the deprecated mode:"all" path: apply every matching row's
// outputs in order, last write winning per target (rows see earlier rows' writes,
// so condition and outputs share the live context).
func evalTableApplyAll(ec evalContext, n events.Node, cfg decisionTableConfig, ctx map[string]any, edges []events.Edge) (any, string, error) {
	applied := make(map[string]any)
	for i, row := range cfg.Rows {
		out, ok, err := evalTableRow(ec, n.ID, i, row, ctx, ctx)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			continue
		}
		for k, v := range out {
			applied[k] = v
		}
	}
	return applied, firstEdge(edges), nil
}

// evalTableRow evaluates one row: its condition against condEnv and, on a match, its
// outputs against outEnv (each output visible to later outputs in the same row, since
// they are written back into outEnv). It returns the row's output map and whether it
// matched. Callers pass outEnv == condEnv to apply outputs to the live context, or a
// clone to keep rows independent.
func evalTableRow(ec evalContext, nodeID string, i int, row decisionRow, condEnv, outEnv map[string]any) (map[string]any, bool, error) {
	ok, err := evalBool(ec, row.When, condEnv)
	if err != nil {
		return nil, false, fmt.Errorf("decision-engine: node %q row %d condition: %w", nodeID, i, err)
	}
	if !ok {
		return nil, false, nil
	}
	out := make(map[string]any, len(row.Outputs))
	for _, a := range row.Outputs {
		v, err := evalAny(ec, a.Expr, outEnv)
		if err != nil {
			return nil, false, fmt.Errorf("decision-engine: node %q row %d output %q: %w", nodeID, i, a.Target, err)
		}
		outEnv[a.Target] = v
		out[a.Target] = v
	}
	return out, true, nil
}

// cloneEnv shallow-copies an evaluation context so per-row output writes don't
// mutate the shared context (which would leak one row's outputs into another's).
func cloneEnv(ctx map[string]any) map[string]any {
	c := make(map[string]any, len(ctx)+2)
	for k, v := range ctx {
		c[k] = v
	}
	return c
}

// aggregateValues reduces a COLLECT target's values by aggregator: "" or "list"
// keeps the list, "count" yields the length, and sum/min/max reduce numerically.
func aggregateValues(agg string, vals []any) (any, error) {
	switch agg {
	case "", "list":
		return vals, nil
	case "count":
		return len(vals), nil
	case "sum", "min", "max":
		nums := make([]float64, len(vals))
		for i, v := range vals {
			f, ok := toFloat(v)
			if !ok {
				return nil, fmt.Errorf("non-numeric value %v", v)
			}
			// Reject NaN/±Inf inputs: a NaN makes min/max order-dependent (every
			// comparison with NaN is false) and poisons sum, which would otherwise
			// silently yield a non-finite, order-sensitive aggregate.
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, fmt.Errorf("non-finite value %v", v)
			}
			nums[i] = f
		}
		if len(nums) == 0 {
			if agg == "sum" {
				return float64(0), nil
			}
			// min/max of no values is undefined — fail loudly rather than inject a
			// silent null that a downstream expr-lang node would mis-evaluate.
			return nil, fmt.Errorf("%s of no values", agg)
		}
		acc := nums[0]
		for _, f := range nums[1:] {
			switch agg {
			case "sum":
				acc += f
			case "min":
				if f < acc {
					acc = f
				}
			case "max":
				if f > acc {
					acc = f
				}
			}
		}
		// A sum of finite values can still overflow to ±Inf; fail loudly rather than
		// emit a non-finite aggregate into downstream expr/rule evaluation.
		if math.IsInf(acc, 0) || math.IsNaN(acc) {
			return nil, fmt.Errorf("%s overflowed to a non-finite value", agg)
		}
		return acc, nil
	default:
		return nil, fmt.Errorf("unknown aggregator %q", agg)
	}
}

// toFloat coerces the numeric types expr-lang yields (and JSON's float64) to float64.
func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	default:
		return 0, false
	}
}

func evalMatrix(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg matrixConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	output := cfg.Output
	if output == "" {
		output = "result"
	}
	row, err := matchAxis(ec, n, "row", cfg.Rows, ctx)
	if err != nil {
		return nil, "", err
	}
	col, err := matchAxis(ec, n, "col", cfg.Cols, ctx)
	if err != nil {
		return nil, "", err
	}
	if row >= len(cfg.Cells) || col >= len(cfg.Cells[row]) {
		return nil, "", fmt.Errorf("decision-engine: node %q matrix cell [%d][%d] out of range", n.ID, row, col)
	}
	var v any
	if err := json.Unmarshal(cfg.Cells[row][col], &v); err != nil {
		return nil, "", fmt.Errorf("decision-engine: node %q matrix cell [%d][%d]: %w", n.ID, row, col, err)
	}
	ctx[output] = v
	return map[string]any{output: v}, firstEdge(edges), nil
}

// matchAxis returns the index of the first axis condition that holds, failing
// loudly when none match (a 2D matrix must cover the input).
func matchAxis(ec evalContext, n events.Node, axis string, conds []axisCond, ctx map[string]any) (int, error) {
	for i, c := range conds {
		match, err := evalBool(ec, c.When, ctx)
		if err != nil {
			return 0, fmt.Errorf("decision-engine: node %q %s %d: %w", n.ID, axis, i, err)
		}
		if match {
			return i, nil
		}
	}
	return 0, fmt.Errorf("decision-engine: node %q matrix has no matching %s", n.ID, axis)
}

// ConnectSpec names a Connect node's connector + the key its response lands under,
// plus an optional consent purpose the subject must have granted before the fetch.
type ConnectSpec struct {
	NodeID          string
	Connector       string
	Output          string
	RequiresConsent string
	SharesNPI       bool
}

// ConnectSpecs extracts the Connect nodes for read-only provider-reference
// validation before a recorded invocation begins. Runtime calls are still yielded
// lazily by the interpreter only when execution reaches the node.
func ConnectSpecs(g events.Graph) ([]ConnectSpec, error) {
	return nodeSpecs(g, events.NodeConnect, func(n events.Node, cfg connectConfig) ConnectSpec {
		return ConnectSpec{NodeID: n.ID, Connector: cfg.Connector, Output: cfg.Output, RequiresConsent: cfg.RequiresConsent, SharesNPI: cfg.SharesNPI}
	})
}

type namedOutputConfig interface {
	namedOutput() (kind, referenceKind, reference, output string)
}

func (c connectConfig) namedOutput() (string, string, string, string) {
	return "connect", "connector", c.Connector, c.Output
}

func (c aiConfig) namedOutput() (string, string, string, string) {
	return "ai", "agent or template", c.reference(), c.Output
}

func (c predictConfig) namedOutput() (string, string, string, string) {
	return "predict", "model", c.Model, c.Output
}

// nodeSpecs walks the graph and builds the provider-reference spec for every node
// of one type — the single extractor behind ConnectSpecs/AISpecs/PredictSpecs,
// including their shared name/output contract.
func nodeSpecs[C namedOutputConfig, S any](g events.Graph, nt events.NodeType, build func(n events.Node, cfg C) S) ([]S, error) {
	var out []S
	for _, n := range g.Nodes {
		if n.Type != nt {
			continue
		}
		var cfg C
		if err := decodeConfig(n, &cfg); err != nil {
			return nil, err
		}
		kind, referenceKind, reference, output := cfg.namedOutput()
		if reference == "" || output == "" {
			return nil, fmt.Errorf(
				"decision-engine: %s node %q needs a %s and an output",
				kind, n.ID, referenceKind,
			)
		}
		out = append(out, build(n, cfg))
	}
	return out, nil
}

// evalConnect consumes the response that the yielded-effect shell injected under
// connect.<output>; it echoes that value into the node trace and fails loudly if
// the effect was not resolved.
func evalConnect(n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg connectConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	return preResolved(n, ctx, edges, "connect", cfg.Output, "connector")
}

// AISpec names what an AI node runs + the key its output lands under (and the
// literal prompt, empty meaning "send the current input"). Exactly one of Agent
// (the drafting registry, at Version) and Template (a governed template) is set.
type AISpec struct {
	NodeID   string
	Agent    string
	Version  int
	Template string
	Output   string
	Prompt   string
}

// Governed reports whether the node runs a governed template's deployed release.
func (s AISpec) Governed() bool { return s.Template != "" }

// AISpecs extracts the AI nodes for read-only provider-reference and immutable
// version validation. Runtime calls remain lazy yielded effects.
func AISpecs(g events.Graph) ([]AISpec, error) {
	specs, err := nodeSpecs(g, events.NodeAI, func(n events.Node, cfg aiConfig) aiNodeSpec {
		return aiNodeSpec{
			AISpec: AISpec{
				NodeID: n.ID, Agent: cfg.Agent, Version: cfg.Version, Template: cfg.Template,
				Output: cfg.Output, Prompt: cfg.Prompt,
			},
			err: cfg.binding(n.ID),
		}
	})
	if err != nil {
		return nil, err
	}
	out := make([]AISpec, 0, len(specs))
	for _, spec := range specs {
		if spec.err != nil {
			return nil, spec.err
		}
		out = append(out, spec.AISpec)
	}
	return out, nil
}

type aiNodeSpec struct {
	AISpec
	err error
}

// evalAI consumes the yielded-effect response under ai.<output> and echoes it
// into the recorded node output.
func evalAI(n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg aiConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	return preResolved(n, ctx, edges, "ai", cfg.Output, "agent")
}

// PredictSpec names a Predict node's model + the key its prediction lands under.
type PredictSpec struct {
	NodeID string
	Model  string
	Output string
}

// PredictSpecs extracts the Predict nodes for read-only provider-reference
// validation. Runtime predictions remain lazy yielded effects.
func PredictSpecs(g events.Graph) ([]PredictSpec, error) {
	return nodeSpecs(g, events.NodePredict, func(n events.Node, cfg predictConfig) PredictSpec {
		return PredictSpec{NodeID: n.ID, Model: cfg.Model, Output: cfg.Output}
	})
}

// evalPredict consumes the yielded-effect response under predict.<output> and
// echoes it into the recorded node output.
func evalPredict(n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg predictConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	return preResolved(n, ctx, edges, "predict", cfg.Output, "model")
}

// preResolved echoes a shell-injected value at ctx[bucket][output] as the node's
// output, failing loudly when the bucket or key is absent (no provider wired).
func preResolved(n events.Node, ctx map[string]any, edges []events.Edge, bucket, output, kind string) (any, string, error) {
	b, ok := ctx[bucket].(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("decision-engine: %s node %q has no resolved data (no %s provider configured?)", bucket, n.ID, kind)
	}
	v, ok := b[output]
	if !ok {
		return nil, "", fmt.Errorf("decision-engine: %s node %q output %q was not resolved", bucket, n.ID, output)
	}
	return map[string]any{output: v}, firstEdge(edges), nil
}

// manualReviewCode is the reason code a manual_review node contributes, so a
// decision escalated to a human carries a structured, explainable code even when
// the flow has no explicit Reason node.
const (
	manualReviewCode = "MANUAL_REVIEW"
	manualReviewDesc = "Escalated to manual review"
)

// evalManualReview evaluates the case fields for an escalation. It is pass-through
// (the flow continues); the decide shell turns the recorded output into a
// ManualReviewRequested event. It also appends a MANUAL_REVIEW reason code to the
// reserved reason_codes list so the escalation is explainable in the decision.
func evalManualReview(ec evalContext, n events.Node, ctx map[string]any, edges []events.Edge) (any, string, error) {
	var cfg manualReviewConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	company, err := evalString(ec, cfg.CompanyName, ctx)
	if err != nil {
		return nil, "", fmt.Errorf("decision-engine: node %q company_name: %w", n.ID, err)
	}
	caseType, err := evalString(ec, cfg.CaseType, ctx)
	if err != nil {
		return nil, "", fmt.Errorf("decision-engine: node %q case_type: %w", n.ID, err)
	}
	code := map[string]any{"code": manualReviewCode, "description": manualReviewDesc}
	ctx[reasonCodesField] = append(existingReasonCodes(ctx), code)
	return map[string]any{
		"company_name":   company,
		"case_type":      caseType,
		"sla_days":       cfg.SLADays,
		reasonCodesField: []any{code},
	}, firstEdge(edges), nil
}

func evalString(ec evalContext, code string, env map[string]any) (string, error) {
	v, err := evalAny(ec, code, env)
	if err != nil {
		return "", err
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("expression %q did not evaluate to a string", code)
	}
	return s, nil
}

func evalOutput(n events.Node, ctx map[string]any) (any, string, error) {
	var cfg outputConfig
	if err := decodeConfig(n, &cfg); err != nil {
		return nil, "", err
	}
	if len(cfg.Fields) == 0 {
		return cloneContext(ctx), "", nil
	}
	resp := make(map[string]any, len(cfg.Fields))
	for _, f := range cfg.Fields {
		resp[f] = ctx[f]
	}
	// reason_codes is a reserved compliance field — always surface it so an
	// adverse-action explanation is never dropped by output field selection.
	if rc, ok := ctx[reasonCodesField]; ok {
		if _, selected := resp[reasonCodesField]; !selected {
			resp[reasonCodesField] = rc
		}
	}
	return resp, "", nil
}

func evalAny(ec evalContext, code string, env map[string]any) (any, error) {
	program, err := compile(code, env)
	if err != nil {
		return nil, err
	}
	return runProgram(ec, code, program, env)
}

func evalBool(ec evalContext, code string, env map[string]any) (bool, error) {
	program, err := compile(code, env)
	if err != nil {
		return false, err
	}
	out, err := runProgram(ec, code, program, env)
	if err != nil {
		return false, err
	}
	b, ok := out.(bool)
	if !ok {
		return false, fmt.Errorf("condition %q did not evaluate to a boolean", code)
	}
	return b, nil
}

// runProgram runs a compiled expression, bounded by the execution context's
// wall-clock deadline. The expr VM is not context-interruptible, so the run
// happens on a goroutine and the caller returns a deadline error the moment the
// context expires — a CPU-heavy expression a flow author ships can't tie up the
// synchronous decide past its budget. With no deadline (the plain Execute path) it
// runs inline. The expression language has no unbounded loop construct, so the
// abandoned goroutine still finishes and is reclaimed.
func runProgram(ec evalContext, code string, program *vm.Program, env map[string]any) (any, error) {
	if ec.ctx == nil {
		return expr.Run(program, env)
	}
	if _, ok := ec.ctx.Deadline(); !ok {
		return expr.Run(program, env)
	}
	// Fast-fail when the budget is already spent (e.g. a long-running earlier node
	// consumed it), so a later expression isn't even started.
	if err := ec.ctx.Err(); err != nil {
		return nil, fmt.Errorf("decision-engine: expression %q skipped past the evaluation deadline: %w", code, err)
	}
	type result struct {
		out any
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := expr.Run(program, env)
		done <- result{out, err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-ec.ctx.Done():
		return nil, fmt.Errorf("decision-engine: expression %q exceeded the evaluation deadline: %w", code, ec.ctx.Err())
	}
}

func compile(code string, env map[string]any) (*vm.Program, error) {
	if code == "" {
		return nil, fmt.Errorf("expression is empty")
	}
	return expr.Compile(code, exprCompileOptions(env)...)
}

// nonDeterministicBuiltins name expr-lang builtins that read ambient state (the wall
// clock). A decision is a pure, replayable function of its input and the flow version
// (docs/EXPRESSIONS.md guarantees "no clock, no randomness, no I/O"), so a flow that
// called now() would replay to a different value and corrupt the audit trail. They are
// DISABLED at every compile site and rejected at publish (see checkExpr).
var nonDeterministicBuiltins = []string{"now"}

// exprCompileOptions is the expr-lang options for node execution: the typed
// environment plus the determinism guard. The other expression surfaces mirror the
// same guard (Predict models and policies disable now() at their own compile sites;
// publish validation rejects it via disabledBuiltinsUsed), so the guarantee holds
// uniformly across the engine.
func exprCompileOptions(env map[string]any) []expr.Option {
	opts := []expr.Option{expr.Env(env)}
	for _, b := range nonDeterministicBuiltins {
		opts = append(opts, expr.DisableBuiltin(b))
	}
	return opts
}

// disabledBuiltinsUsed reports which non-deterministic builtins an expression calls,
// compiling env-less (unknown identifiers permitted) so it can run at publish before
// any input shape is known. Returns "" when the expression is clean.
func disabledBuiltinsUsed(code string) (string, error) {
	found := map[string]bool{}
	collect := exprBuiltinCollector(func(name string) { found[name] = true })
	if _, err := expr.Compile(code, expr.Patch(collect)); err != nil {
		return "", err
	}
	for _, b := range nonDeterministicBuiltins {
		if found[b] {
			return b, nil
		}
	}
	return "", nil
}

// exprBuiltinCollector adapts a callback to expr-lang's ast.Visitor so a compile pass
// can enumerate the builtins an expression calls.
type exprBuiltinCollector func(name string)

// Visit satisfies expr-lang's ast.Visitor, whose signature fixes the *ast.Node
// pointer parameter (it lets a visitor rewrite the node in place).
//
//nolint:gocritic // ast.Visitor requires the *ast.Node pointer receiver.
func (c exprBuiltinCollector) Visit(node *ast.Node) {
	if b, ok := (*node).(*ast.BuiltinNode); ok {
		c(b.Name)
	}
}

func inputNode(g events.Graph) string {
	for _, n := range g.Nodes {
		if n.Type == events.NodeInput {
			return n.ID
		}
	}
	return ""
}

func firstEdge(edges []events.Edge) string {
	if len(edges) == 0 {
		return ""
	}
	return edges[0].To
}

// A split evaluates one boolean condition and follows the edge labelled with the
// answer. ValidateGraph requires both edges, so a published split can never take a
// branch that isn't wired.
const (
	splitBranchYes = "yes"
	splitBranchNo  = "no"
)

func edgeForBranch(edges []events.Edge, branch string) string {
	for _, e := range edges {
		if e.Branch == branch {
			return e.To
		}
	}
	return ""
}

func fail(run Run, nodeID, msg string) Run {
	run.Status = StatusFailed
	run.FailedNode = nodeID
	run.Err = msg
	return run
}

func cloneContext(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func toJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return b
}
