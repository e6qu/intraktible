// SPDX-License-Identifier: AGPL-3.0-or-later

package governance

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	engine "github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/platform/ai"
	"github.com/e6qu/intraktible/platform/effect"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
)

// nodeProvider answers a decision node the way the test scripts it, and keeps
// what it was asked so a test can read the release's reviewed configuration
// back out of the call.
type nodeProvider struct {
	reply    string
	err      error
	requests []ai.Request
}

func (*nodeProvider) Name() string { return "local" }

func (p *nodeProvider) Complete(_ context.Context, request ai.Request) (ai.Response, error) {
	p.requests = append(p.requests, request)
	if p.err != nil {
		return ai.Response{}, p.err
	}
	return ai.Response{
		Structured: json.RawMessage(p.reply),
		Usage:      ai.Usage{PromptTokens: 1000, CompletionTokens: 500},
	}, nil
}

// nodeSpec is a release a decision can run: no person and no case in its loop.
func nodeSpec() ReleaseSpec {
	spec := testReleaseSpec()
	spec.Instructions = "Explain the fraud signals in the application."
	spec.Tools = nil
	spec.RequireCitations, spec.RequireHumanGate = false, false
	spec.InputSchema = json.RawMessage(`{"type":"object","required":["amount"],"properties":{"amount":{"type":"number"}}}`)
	spec.OutputSchema = json.RawMessage(`{"type":"object","required":["risk"],"properties":{"risk":{"type":"string"}}}`)
	spec.Budget.InputCostPerMTok, spec.Budget.OutputCostPerMTok = 10, 20
	return spec
}

type nodeFixture struct {
	ctx      context.Context
	log      eventlog.Log
	handler  *Handler
	runner   *NodeRunner
	provider *nodeProvider
	now      *time.Time
	maker    identity.Identity
	checker  identity.Identity
	operator identity.Identity
	suite    EvalSuite
}

func newNodeFixture(t *testing.T) *nodeFixture {
	t.Helper()
	now := time.Date(2026, 7, 30, 15, 0, 0, 0, time.UTC)
	f := &nodeFixture{
		ctx: context.Background(), log: eventlog.NewMemory(), now: &now,
		provider: &nodeProvider{reply: `{"risk":"low"}`},
		maker:    identity.Identity{Org: "o", Workspace: "w", Actor: "maker"},
		checker:  identity.Identity{Org: "o", Workspace: "w", Actor: "checker"},
		operator: identity.Identity{Org: "o", Workspace: "w", Actor: "operator"},
	}
	f.handler = NewHandler(f.log).WithNow(func() time.Time { return *f.now })
	registry := ai.NewRegistry()
	registry.Register(f.provider)
	f.runner = NewNodeRunner(f.handler, registry)
	f.suite = passingSuite(t, f.ctx, f.handler, f.maker)
	return f
}

// deploy registers a template, gets a release with spec approved, and makes it
// active in environment.
func (f *nodeFixture) deploy(t *testing.T, templateID string, spec ReleaseSpec, environment engine.Environment) (int, string) {
	t.Helper()
	if _, _, err := f.handler.RegisterTemplate(f.ctx, f.maker, Template{
		TemplateID: templateID, Slug: templateID, Name: templateID, Task: "Explain",
	}); err != nil {
		t.Fatal(err)
	}
	release := approveReleaseWithSpec(
		t, f.ctx, f.handler, f.maker, f.checker, templateID, f.suite, spec,
	)
	return release, f.activate(t, templateID, release, environment)
}

func (f *nodeFixture) activate(t *testing.T, templateID string, release int, environment engine.Environment) string {
	t.Helper()
	deploymentID := templateID + "-" + string(environment) + "-" + f.handler.newID()
	if _, err := f.handler.RequestDeployment(f.ctx, f.operator, DeploymentRequest{
		DeploymentID: deploymentID, TemplateID: templateID, Release: release,
		Environment: environment, Reason: "approved rollout",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handler.ActivateDeployment(f.ctx, f.operator, deploymentID); err != nil {
		t.Fatal(err)
	}
	return deploymentID
}

func (f *nodeFixture) call(templateID string, release int, environment string) (json.RawMessage, error) {
	return f.runner.RunRelease(f.ctx, f.operator, engine.AgentCall{
		Template: templateID, Release: release, Environment: environment,
		NodeID: "explain", Input: map[string]any{"amount": 1200},
	})
}

func (f *nodeFixture) runs(t *testing.T, deploymentID string) ([]NodeRunView, NodeRunTotals) {
	t.Helper()
	st := store.NewMemory()
	if err := projection.New(f.log, st, Projector{}).Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	runs, err := ListNodeRuns(f.ctx, st, f.operator, deploymentID)
	if err != nil {
		t.Fatal(err)
	}
	return runs, totalNodeRuns(runs)
}

func TestADecisionNodeRunsTheReleaseDeployedInItsEnvironment(t *testing.T) {
	f := newNodeFixture(t)
	release, deploymentID := f.deploy(t, "fraud", nodeSpec(), engine.EnvStaging)

	if got, err := f.runner.DeployedRelease(f.ctx, f.operator, "fraud", "staging"); err != nil || got != release {
		t.Fatalf("deployed release in staging = %d, %v; want %d", got, err, release)
	}
	// Staging's deployment says nothing about production.
	_, err := f.runner.DeployedRelease(f.ctx, f.operator, "fraud", "production")
	var bad interface{ BadProviderRef() bool }
	if !errors.As(err, &bad) || !strings.Contains(err.Error(), "no release deployed in production") {
		t.Fatalf("production lookup = %v, want a caller-fixable refusal", err)
	}

	ctx, err := effect.WithRequest(f.ctx, effect.Request{Key: "decision-effect-1", Attempt: 1})
	if err != nil {
		t.Fatal(err)
	}
	output, err := f.runner.RunRelease(ctx, f.operator, engine.AgentCall{
		Template: "fraud", Release: release, Environment: "staging",
		NodeID: "explain", Instruction: "Be brief.", Input: map[string]any{"amount": 1200},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != `{"risk":"low"}` {
		t.Fatalf("node output = %s", output)
	}
	// The model was asked with what the release was reviewed with, not with
	// anything the flow supplied beyond its instruction and input.
	if len(f.provider.requests) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(f.provider.requests))
	}
	asked := f.provider.requests[0]
	if asked.Model != "deterministic-test" ||
		!strings.HasPrefix(asked.System, "Explain the fraud signals in the application.") ||
		string(asked.Schema) != string(nodeSpec().OutputSchema) {
		t.Fatalf("provider request = %+v, want the release's model, instructions and output contract", asked)
	}
	var prompt struct {
		Trust       string         `json:"trust"`
		Instruction string         `json:"instruction"`
		Input       map[string]any `json:"input"`
	}
	if err := json.Unmarshal([]byte(asked.Prompt), &prompt); err != nil {
		t.Fatal(err)
	}
	if prompt.Trust != "governed" || prompt.Instruction != "Be brief." || prompt.Input["amount"] != float64(1200) {
		t.Fatalf("prompt = %+v", prompt)
	}

	// The same decision effect cannot spend the release twice.
	if _, err := f.runner.RunRelease(ctx, f.operator, engine.AgentCall{
		Template: "fraud", Release: release, Environment: "staging",
		NodeID: "explain", Input: map[string]any{"amount": 1200},
	}); err == nil || !strings.Contains(err.Error(), "already admitted") {
		t.Fatalf("repeated effect attempt = %v, want refusal", err)
	}

	runs, totals := f.runs(t, deploymentID)
	if len(runs) != 1 || runs[0].Status != NodeRunCompleted || runs[0].EffectKey != "decision-effect-1" ||
		runs[0].Release != release || runs[0].NodeID != "explain" {
		t.Fatalf("recorded runs = %+v", runs)
	}
	// 1000 prompt tokens at 10 USD and 500 output tokens at 20 USD per million.
	if totals.Completed != 1 || totals.PromptTokens != 1000 || totals.OutputTokens != 500 ||
		totals.CostUSD < 0.0199 || totals.CostUSD > 0.0201 {
		t.Fatalf("totals = %+v", totals)
	}
}

func TestADecisionNodeStopsWhenItsReleaseStopsServing(t *testing.T) {
	f := newNodeFixture(t)
	release, deploymentID := f.deploy(t, "fraud", nodeSpec(), engine.EnvStaging)
	if _, err := f.call("fraud", release, "staging"); err != nil {
		t.Fatal(err)
	}

	if _, err := f.handler.PauseDeployment(f.ctx, f.operator, deploymentID, "investigating"); err != nil {
		t.Fatal(err)
	}
	calls := len(f.provider.requests)
	if _, err := f.call("fraud", release, "staging"); err == nil ||
		!strings.Contains(err.Error(), "no release deployed in staging") {
		t.Fatalf("call against a paused deployment = %v, want refusal", err)
	}
	if len(f.provider.requests) != calls {
		t.Fatal("the provider was called for a paused deployment")
	}

	// A newer release takes the environment; a call still naming the old one is
	// refused instead of silently running something else.
	next := approveReleaseWithSpec(
		t, f.ctx, f.handler, f.maker, f.checker, "fraud", f.suite, nodeSpec(),
	)
	f.activate(t, "fraud", next, engine.EnvStaging)
	if _, err := f.call("fraud", release, "staging"); err == nil ||
		!strings.Contains(err.Error(), "no longer the one deployed") {
		t.Fatalf("call naming a replaced release = %v, want refusal", err)
	}
	if _, err := f.call("fraud", next, "staging"); err != nil {
		t.Fatal(err)
	}

	// An open critical incident stops the release wherever it is deployed.
	if _, _, err := f.handler.OpenSafetyIncident(f.ctx, f.operator, SafetyIncidentOpened{
		TemplateID: "fraud", Release: next, Kind: "unsafe_output", Severity: SeverityCritical,
		Summary: "Unsafe explanation", Evidence: json.RawMessage(`{"source":"review"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.call("fraud", next, "staging"); err == nil ||
		!strings.Contains(err.Error(), "open critical safety incident") {
		t.Fatalf("call during a critical incident = %v, want refusal", err)
	}
}

func TestAReleaseThatNeedsAPersonOrACaseCannotBackADecisionNode(t *testing.T) {
	cases := map[string]func(*ReleaseSpec){
		"requires a person to act": func(s *ReleaseSpec) { s.RequireHumanGate = true },
		"must cite case evidence":  func(s *ReleaseSpec) { s.RequireCitations = true },
		"needs a person's approval": func(s *ReleaseSpec) {
			s.Tools = []ToolPolicy{{
				Name: "wire_transfer", Mode: ToolHumanBeforeCall, Purpose: "case_review",
				ParameterSchema: json.RawMessage(`{"type":"object"}`),
			}}
		},
	}
	for want, change := range cases {
		t.Run(want, func(t *testing.T) {
			f := newNodeFixture(t)
			spec := nodeSpec()
			change(&spec)
			release, _ := f.deploy(t, "assist", spec, engine.EnvStaging)

			_, err := f.runner.DeployedRelease(f.ctx, f.operator, "assist", "staging")
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("lookup = %v, want a refusal naming %q", err, want)
			}
			if _, err := f.call("assist", release, "staging"); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("call = %v, want a refusal naming %q", err, want)
			}
			if len(f.provider.requests) != 0 {
				t.Fatal("the provider was called for a release a decision cannot run")
			}
		})
	}
}

func TestADecisionNodeIsHeldToTheReleaseContractsAndBreaker(t *testing.T) {
	f := newNodeFixture(t)
	spec := nodeSpec()
	spec.CircuitBreaker = &CircuitBreakerPolicy{WindowMinutes: 10, MinSamples: 2, FailureRate: 0.5}
	release, deploymentID := f.deploy(t, "fraud", spec, engine.EnvProduction)

	// An input outside the reviewed contract never reaches the model.
	if _, err := f.runner.RunRelease(f.ctx, f.operator, engine.AgentCall{
		Template: "fraud", Release: release, Environment: "production",
		NodeID: "explain", Input: map[string]any{"amount": "a lot"},
	}); err == nil || !strings.Contains(err.Error(), "node input violates release contract") {
		t.Fatalf("bad input = %v, want contract refusal", err)
	}
	if len(f.provider.requests) != 0 {
		t.Fatal("the provider was called with an input outside the release contract")
	}

	// An output outside the reviewed contract is a failure, not a result.
	f.provider.reply = `{"verdict":"approve"}`
	if _, err := f.call("fraud", release, "production"); err == nil ||
		!strings.Contains(err.Error(), "node output violates release contract") {
		t.Fatalf("bad output = %v, want contract refusal", err)
	}

	// Two failures in the window open the breaker: the next call is refused
	// before the model is asked, and the incident is on the record.
	f.provider.reply = `{"risk":"low"}`
	calls := len(f.provider.requests)
	if _, err := f.call("fraud", release, "production"); err == nil ||
		!strings.Contains(err.Error(), "circuit breaker opened") {
		t.Fatalf("call after two failures = %v, want an open circuit", err)
	}
	if len(f.provider.requests) != calls {
		t.Fatal("the provider was called through an open circuit")
	}
	runs, totals := f.runs(t, deploymentID)
	if totals.Failed != 2 || totals.Completed != 0 || len(runs) != 2 {
		t.Fatalf("totals = %+v, want the two failures and nothing else", totals)
	}
	for _, run := range runs {
		if run.Reason == "" {
			t.Fatalf("failed run %+v carries no reason", run)
		}
	}
	state, err := f.handler.fold(f.ctx, f.operator)
	if err != nil {
		t.Fatal(err)
	}
	if !state.hasOpenCircuitIncident(deploymentID) {
		t.Fatal("no circuit breaker incident was opened")
	}
}

func TestDecisionNodesAndCaseAssistsSpendOnePeriodBudget(t *testing.T) {
	f := newNodeFixture(t)
	spec := nodeSpec()
	// Each run reserves the reviewed 0.10 USD maximum, then settles at its
	// actual 0.02 USD. A day's 0.13 USD admits two settled runs and a third
	// reservation would exceed it once a failed run holds its full maximum.
	spec.Budget.Period, spec.Budget.PeriodCostUSD = "day", 0.13
	release, _ := f.deploy(t, "fraud", spec, engine.EnvProduction)

	if _, err := f.call("fraud", release, "production"); err != nil {
		t.Fatal(err)
	}
	f.provider.err = errors.New("upstream unavailable")
	if _, err := f.call("fraud", release, "production"); err == nil {
		t.Fatal("a failing provider returned a result")
	}
	f.provider.err = nil
	calls := len(f.provider.requests)
	// 0.02 settled + 0.10 held by the failure + 0.10 for the next > 0.13.
	if _, err := f.call("fraud", release, "production"); err == nil ||
		!strings.Contains(err.Error(), "day budget exhausted") {
		t.Fatalf("call past the period budget = %v, want refusal", err)
	}
	if len(f.provider.requests) != calls {
		t.Fatal("the provider was called past the period budget")
	}

	// The next day's budget is its own.
	*f.now = f.now.Add(24 * time.Hour)
	if _, err := f.call("fraud", release, "production"); err != nil {
		t.Fatal(err)
	}
}
