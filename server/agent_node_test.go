// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/e6qu/intraktible/platform/ai"
	"github.com/e6qu/intraktible/server"
)

// riskModel stands in for a model vendor. It reads the amount out of whatever
// it is asked and answers with a risk band, and it counts the times it was
// asked under each system prompt so a test can tell which agent reached it.
type riskModel struct {
	mu      sync.Mutex
	systems []string
}

func (*riskModel) Name() string { return "scripted" }

func (m *riskModel) Complete(_ context.Context, request ai.Request) (ai.Response, error) {
	m.mu.Lock()
	m.systems = append(m.systems, request.System)
	m.mu.Unlock()
	var asked struct {
		Input struct {
			Amount float64 `json:"amount"`
		} `json:"input"`
		Amount float64 `json:"amount"`
	}
	if err := json.Unmarshal([]byte(request.Prompt), &asked); err != nil {
		return ai.Response{}, fmt.Errorf("scripted model cannot read %q: %w", request.Prompt, err)
	}
	risk := "low"
	if asked.Input.Amount+asked.Amount >= 5000 {
		risk = "high"
	}
	return ai.Response{
		Structured: json.RawMessage(`{"risk":"` + risk + `"}`),
		Usage:      ai.Usage{PromptTokens: 400, CompletionTokens: 20},
	}, nil
}

// asked counts the calls made under a system prompt that starts with prefix.
func (m *riskModel) asked(prefix string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, system := range m.systems {
		if strings.HasPrefix(system, prefix) {
			n++
		}
	}
	return n
}

func riskGraph(node map[string]any) map[string]any {
	node["id"], node["type"] = "explain", "ai"
	return map[string]any{
		"nodes": []map[string]any{
			{"id": "in", "type": "input"},
			node,
			{"id": "a", "type": "assignment", "config": map[string]any{
				"assignments": []map[string]any{{"target": "risk", "expr": "ai.fraud.risk"}},
			}},
			{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"risk"}}},
		},
		"edges": []map[string]any{{"from": "in", "to": "explain"}, {"from": "explain", "to": "a"}, {"from": "a", "to": "out"}},
	}
}

func TestAnAINodeOutsideTheSandboxRunsOnlyAReviewedDeployedRelease(t *testing.T) {
	model := &riskModel{}
	d := boot(t, func(cfg *server.Config) { cfg.AIProvider = model })
	admin := d.organization("acme", "alice")
	author := d.member(admin, "acme", "main", "dana", "editor")
	evaluator := d.member(admin, "acme", "main", "omar", "operator")
	reviewer := d.member(admin, "acme", "main", "rhea", "approver")
	const (
		draftSystem    = "Draft: guess the fraud risk."
		reviewedSystem = "Classify the fraud risk of the application."
	)
	created := func(as credential, method, path string, body any) map[string]any {
		t.Helper()
		status, out := d.do(as, method, path, body)
		if status < 200 || status > 299 {
			t.Fatalf("%s %s = %d %v", method, path, status, out)
		}
		return out
	}
	decide := func(environment string, amount float64) (int, map[string]any) {
		t.Helper()
		return d.do(author, http.MethodPost, "/v1/flows/fraud/"+environment+"/decide",
			map[string]any{"data": map[string]any{"amount": amount}})
	}

	// An agent in the drafting registry, and a flow whose AI node runs it.
	created(author, http.MethodPost, "/v1/agents", map[string]any{
		"name": "fraud-draft", "provider": "scripted", "model": "risk-1", "system": draftSystem,
		"schema": map[string]any{"type": "object"},
	})
	flow := d.want(author, http.MethodPost, "/v1/flows",
		map[string]any{"slug": "fraud", "name": "Fraud"}, http.StatusCreated)
	flowID, _ := flow["flow_id"].(string)
	publish := func(node map[string]any) {
		t.Helper()
		d.want(author, http.MethodPost, "/v1/flows/"+flowID+"/versions",
			map[string]any{"graph": riskGraph(node)}, http.StatusCreated)
	}
	deploy := func(environment string, version int) (int, map[string]any) {
		t.Helper()
		return d.do(reviewer, http.MethodPost, "/v1/flows/"+flowID+"/deployments",
			map[string]any{"environment": environment, "version": version})
	}
	publish(map[string]any{"config": map[string]any{"agent": "fraud-draft", "version": 1, "output": "fraud"}})

	// The sandbox is where it is drafted, and there it runs.
	if status, out := deploy("sandbox", 1); status != http.StatusCreated {
		t.Fatalf("sandbox deploy = %d %v", status, out)
	}
	if status, out := decide("sandbox", 9000); status != http.StatusOK || out["status"] != "completed" {
		t.Fatalf("sandbox decision = %d %v", status, out)
	}
	if model.asked(draftSystem) != 1 {
		t.Fatalf("the drafting agent was asked %d times in the sandbox, want 1", model.asked(draftSystem))
	}

	// Nothing reviewed it, so it goes no further: not by a direct deploy, a
	// promotion, or a production request.
	status, out := deploy("staging", 1)
	if status != http.StatusBadRequest {
		t.Fatalf("staging deploy of a registry agent = %d %v, want 400", status, out)
	}
	refusal(t, out, "drafting registry")
	status, out = d.do(reviewer, http.MethodPost, "/v1/flows/"+flowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging"})
	if status != http.StatusBadRequest {
		t.Fatalf("promotion of a registry agent = %d %v, want 400", status, out)
	}
	refusal(t, out, "drafting registry")
	status, out = d.do(author, http.MethodPost, "/v1/flows/"+flowID+"/deployment-requests",
		map[string]any{"environment": "production", "version": 1})
	if status != http.StatusBadRequest {
		t.Fatalf("production request for a registry agent = %d %v, want 400", status, out)
	}
	refusal(t, out, "drafting registry")
	if status, out := decide("staging", 9000); status == http.StatusOK && out["status"] == "completed" {
		t.Fatalf("an undeployed flow decided in staging: %v", out)
	}

	// The flow's owner binds the node to a governed template instead. Until a
	// release of it is deployed in staging, that version is refused there too.
	created(author, http.MethodPost, "/v1/agent-templates", map[string]any{
		"template_id": "fraud-explainer", "slug": "fraud-explainer", "name": "Fraud explainer",
		"task": "Classify the fraud risk of an application.",
	})
	publish(map[string]any{"config": map[string]any{"template": "fraud-explainer", "output": "fraud"}})
	status, out = deploy("staging", 2)
	if status != http.StatusBadRequest {
		t.Fatalf("staging deploy before any release = %d %v, want 400", status, out)
	}
	refusal(t, out, "no release deployed in staging")

	// A release is evaluated the way a decision will call it, reviewed by
	// someone other than its author, and deployed to staging.
	created(author, http.MethodPost, "/v1/agent-templates/fraud-explainer/releases", map[string]any{
		"spec": map[string]any{
			"instructions": reviewedSystem, "provider": "scripted", "model": "risk-1",
			"input_schema": map[string]any{
				"type": "object", "required": []string{"amount"},
				"properties": map[string]any{"amount": map[string]any{"type": "number"}},
			},
			"output_schema": map[string]any{
				"type": "object", "required": []string{"risk"},
				"properties": map[string]any{"risk": map[string]any{"type": "string", "enum": []string{"low", "high"}}},
			},
			"tools": []any{}, "data_purposes": []string{"fraud_screening"}, "dependencies": []any{},
			"budget": map[string]any{
				"max_prompt_tokens": 2000, "max_completion_tokens": 200, "max_tool_calls": 0,
				"max_cost_usd": 0.05, "input_cost_per_mtok": 5.0, "output_cost_per_mtok": 25.0,
				"pricing_source": "test-contract", "pricing_version": "1",
			},
			"timeout_ms": 10000, "max_attempts": 1,
			"require_citations": false, "require_human_gate": false, "allow_remote_agent": false,
		},
	})
	created(author, http.MethodPost, "/v1/agent-eval-suites", map[string]any{
		"suite_id": "fraud-bands", "name": "Fraud bands", "required": true, "trials": 2,
		"min_pass_rate": 1.0, "max_variance": 0.0,
		"cases": []map[string]any{
			{
				"case_id": "large", "name": "A large amount is high risk", "trust": "governed",
				"purpose": "fraud_screening", "grader": "json_subset", "severity": "required",
				"input": map[string]any{"amount": 9000}, "expect_json": map[string]any{"risk": "high"},
			},
			{
				"case_id": "small", "name": "A small amount is low risk", "trust": "governed",
				"purpose": "fraud_screening", "grader": "json_subset", "severity": "required",
				"input": map[string]any{"amount": 40}, "expect_json": map[string]any{"risk": "low"},
			},
		},
	})
	campaign := created(evaluator, http.MethodPost,
		"/v1/agent-templates/fraud-explainer/releases/1/campaigns",
		map[string]any{"suite_id": "fraud-bands", "suite_version": 1})
	campaignView, _ := campaign["campaign"].(map[string]any)
	campaignID, _ := campaignView["campaign_id"].(string)
	if campaignID == "" {
		t.Fatalf("no campaign was recorded: %v", campaign)
	}
	review := created(author, http.MethodPost,
		"/v1/agent-templates/fraud-explainer/releases/1/review-request", map[string]any{
			"campaign_ids": []string{campaignID}, "evidence_ids": []string{"evaluation:" + campaignID},
			"reviewers": []string{"rhea"}, "expires_at": "2099-01-01T00:00:00Z",
		})
	created(reviewer, http.MethodPost, "/v1/agent-templates/fraud-explainer/releases/1/review", map[string]any{
		"request_id": review["request_id"], "decision": "approve", "reason": "Both bands classified in every trial.",
	})
	created(reviewer, http.MethodPost, "/v1/agent-deployments", map[string]any{
		"deployment_id": "fraud-staging", "template_id": "fraud-explainer", "release": 1,
		"environment": "staging", "reason": "Reviewed release for staging decisions.",
	})
	created(reviewer, http.MethodPost, "/v1/agent-deployments/fraud-staging/activate", nil)

	// Now the governed version goes live in staging, and a decision there is
	// answered by the reviewed release under its reviewed instructions.
	if status, out := deploy("staging", 2); status != http.StatusCreated {
		t.Fatalf("staging deploy on a deployed release = %d %v", status, out)
	}
	before := model.asked(reviewedSystem)
	status, out = decide("staging", 9000)
	data, _ := out["data"].(map[string]any)
	if status != http.StatusOK || out["status"] != "completed" || data["risk"] != "high" {
		t.Fatalf("governed decision = %d %v, want completed with high risk", status, out)
	}
	if model.asked(reviewedSystem) != before+1 || model.asked(draftSystem) != 1 {
		t.Fatalf("the model was asked %d times as the release and %d as the draft; want one more release call and no draft call",
			model.asked(reviewedSystem)-before, model.asked(draftSystem))
	}
	// A record outside the release's reviewed input contract fails the
	// decision before the model is asked.
	before = model.asked(reviewedSystem)
	status, out = d.do(author, http.MethodPost, "/v1/flows/fraud/staging/decide",
		map[string]any{"data": map[string]any{"amount": "plenty"}})
	if status == http.StatusOK && out["status"] == "completed" {
		t.Fatalf("a decision outside the release's input contract completed: %v", out)
	}
	if model.asked(reviewedSystem) != before {
		t.Fatal("the model was asked with an input outside the release contract")
	}

	// The deployment answers for the decisions it served.
	served := d.want(author, http.MethodGet, "/v1/agent-deployments/fraud-staging/node-runs", nil, http.StatusOK)
	totals, _ := served["totals"].(map[string]any)
	if totals["runs"] != float64(2) || totals["completed"] != float64(1) || totals["failed"] != float64(1) {
		t.Fatalf("deployment totals = %v, want one completed and one failed call", totals)
	}
	if cost, _ := totals["cost_usd"].(float64); cost <= 0 {
		t.Fatalf("the completed call cost nothing: %v", totals)
	}

	// Production has no release, so the same version cannot be requested there.
	status, out = d.do(author, http.MethodPost, "/v1/flows/"+flowID+"/deployment-requests",
		map[string]any{"environment": "production", "version": 2})
	if status != http.StatusBadRequest {
		t.Fatalf("production request without a production release = %d %v, want 400", status, out)
	}
	refusal(t, out, "no release deployed in production")

	// Pausing the release stops the decisions that depend on it; nothing else
	// answers in its place.
	created(reviewer, http.MethodPost, "/v1/agent-deployments/fraud-staging/pause",
		map[string]any{"reason": "Investigating a complaint."})
	before = model.asked(reviewedSystem)
	status, out = decide("staging", 9000)
	if status == http.StatusOK && out["status"] == "completed" {
		t.Fatalf("a decision completed on a paused release: %v", out)
	}
	if model.asked(reviewedSystem) != before || model.asked(draftSystem) != 1 {
		t.Fatal("the model was asked while the release was paused")
	}
	created(reviewer, http.MethodPost, "/v1/agent-deployments/fraud-staging/resume",
		map[string]any{"reason": "Complaint resolved."})
	if status, out := decide("staging", 40); status != http.StatusOK || out["status"] != "completed" {
		t.Fatalf("decision after the release resumed = %d %v", status, out)
	}
}
