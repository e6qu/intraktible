// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/e6qu/intraktible/platform/ai"
	"github.com/e6qu/intraktible/server"
)

// bandModel stands in for a model vendor. It answers a risk band for the
// amount it finds in what it is asked, whether it is asked by a registry draft
// (the bare prompt) or by a governed evaluation trial (the prompt inside the
// evaluation envelope). regress makes it answer the wrong band from then on.
type bandModel struct {
	mu      sync.Mutex
	regress bool
}

func (*bandModel) Name() string { return "bands" }

func (m *bandModel) Complete(_ context.Context, request ai.Request) (ai.Response, error) {
	asked := request.Prompt
	var envelope struct {
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal([]byte(request.Prompt), &envelope) == nil && envelope.Prompt != "" {
		asked = envelope.Prompt
	}
	var amount int
	if _, err := fmt.Sscanf(asked, "amount %d", &amount); err != nil {
		return ai.Response{}, fmt.Errorf("band model cannot read %q: %w", request.Prompt, err)
	}
	m.mu.Lock()
	high := (amount >= 5000) != m.regress
	m.mu.Unlock()
	risk := "low"
	if high {
		risk = "high"
	}
	return ai.Response{
		Structured: json.RawMessage(`{"risk":"` + risk + `"}`),
		Usage:      ai.Usage{PromptTokens: 200, CompletionTokens: 10},
	}, nil
}

// A draft's cases are written once. While drafting they are a check that
// records nothing; when the draft is released they become the suite its
// release is evaluated and reviewed on, graded by the same grader.
func TestADraftsCasesBecomeTheSuiteItsReleaseIsReviewedOn(t *testing.T) {
	model := &bandModel{}
	d := boot(t, func(cfg *server.Config) { cfg.AIProvider = model })
	admin := d.organization("acme", "root")
	author := d.member(admin, "acme", "main", "dana", "editor")
	evaluator := d.member(admin, "acme", "main", "omar", "operator")
	reviewer := d.member(admin, "acme", "main", "rhea", "approver")
	post := func(as credential, path string, body any) (int, map[string]any) {
		t.Helper()
		return d.do(as, http.MethodPost, path, body)
	}
	created := func(as credential, method, path string, body any) map[string]any {
		t.Helper()
		status, out := d.do(as, method, path, body)
		if status < 200 || status > 299 {
			t.Fatalf("%s %s = %d %v", method, path, status, out)
		}
		return out
	}

	const system = "Classify the fraud risk of the amount."
	created(author, http.MethodPost, "/v1/agents", map[string]any{
		"name": "fraud-bands", "provider": "bands", "model": "bands-1", "system": system,
		"schema": map[string]any{
			"type": "object", "required": []string{"risk"},
			"properties": map[string]any{"risk": map[string]any{"type": "string"}},
		},
	})
	// A case with nothing to expect is refused while drafting, as a governed
	// suite would refuse it.
	status, out := d.do(evaluator, http.MethodPut, "/v1/agents/fraud-bands/evals", map[string]any{
		"cases": []map[string]any{{"name": "expects nothing", "prompt": "amount 1", "mode": "contains"}},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("a case with no expectation = %d %v, want 400", status, out)
	}
	created(evaluator, http.MethodPut, "/v1/agents/fraud-bands/evals", map[string]any{
		"cases": []map[string]any{
			{"name": "A large amount is high risk", "prompt": "amount 9000", "mode": "json_subset",
				"expect_json": map[string]any{"risk": "high"}},
			{"name": "A small amount is low risk", "prompt": "amount 40", "mode": "json_subset",
				"expect_json": map[string]any{"risk": "low"}},
		},
	})
	check := created(evaluator, http.MethodPost, "/v1/agents/fraud-bands/evals/run", map[string]any{})
	if check["passed"] != float64(2) || check["failed"] != float64(0) {
		t.Fatalf("draft check = %v, want both cases passing", check)
	}

	terms := func(change func(map[string]any)) map[string]any {
		body := map[string]any{
			"version": 1, "task": "Classify the fraud risk of an amount.",
			"input_schema":  map[string]any{"type": "object"},
			"tools":         []any{},
			"data_purposes": []string{"fraud_screening"},
			"budget": map[string]any{
				"max_prompt_tokens": 2000, "max_completion_tokens": 200, "max_tool_calls": 0,
				"max_cost_usd": 0.05, "input_cost_per_mtok": 5.0, "output_cost_per_mtok": 25.0,
				"pricing_source": "test-contract", "pricing_version": "1",
			},
			"timeout_ms": 10000, "max_attempts": 1,
			"suite": map[string]any{
				"purpose": "fraud_screening", "required": true, "trials": 2,
				"min_pass_rate": 1.0, "max_variance": 0.0,
			},
		}
		if change != nil {
			change(body)
		}
		return body
	}
	// What the release runs comes from the draft; a release that could not be
	// made whole is refused before anything is recorded.
	for name, refused := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"no version named":            {func(b map[string]any) { delete(b, "version") }, "name the draft version"},
		"a version that never was":    {func(b map[string]any) { b["version"] = 7 }, "no version 7"},
		"an output schema of its own": {func(b map[string]any) { b["output_schema"] = map[string]any{"type": "object"} }, "the release carries it"},
		"a tool the draft lacks": {func(b map[string]any) {
			b["tools"] = []map[string]any{{"name": "bureau", "mode": "automatic", "purpose": "fraud_screening"}}
		}, "one policy for each of the draft's tools"},
		"cases with no suite terms": {func(b map[string]any) { delete(b, "suite") }, "state the suite terms"},
		"a purpose the release lacks": {func(b map[string]any) {
			b["suite"].(map[string]any)["purpose"] = "marketing"
		}, "not one of the release's data purposes"},
		"no budget": {func(b map[string]any) { delete(b, "budget") }, "budget"},
	} {
		status, out := post(author, "/v1/agents/fraud-bands/release", terms(refused.change))
		if status != http.StatusBadRequest {
			t.Fatalf("release with %s = %d %v, want 400", name, status, out)
		}
		refusal(t, out, refused.want)
	}
	listed := d.want(author, http.MethodGet, "/v1/agent-templates", nil, http.StatusOK)
	if templates, _ := listed["templates"].([]any); len(templates) != 0 {
		t.Fatalf("a refused release left a template behind: %v", listed)
	}
	if status, out := post(evaluator, "/v1/agents/fraud-bands/release", terms(nil)); status != http.StatusForbidden {
		t.Fatalf("release by an operator = %d %v, want 403", status, out)
	}

	released := created(author, http.MethodPost, "/v1/agents/fraud-bands/release", terms(nil))
	if released["template_id"] != "fraud-bands" || released["release"] != float64(1) ||
		released["template_registered"] != true || released["suite_id"] != "fraud-bands-draft-cases" ||
		released["suite_version"] != float64(1) || released["cases"] != float64(2) {
		t.Fatalf("released = %v", released)
	}
	// The release carries the draft version's own configuration and names it.
	versions := d.want(author, http.MethodGet, "/v1/agents/fraud-bands/versions", nil, http.StatusOK)
	drafted, _ := versions["versions"].([]any)
	etag, _ := drafted[0].(map[string]any)["etag"].(string)
	release := d.want(author, http.MethodGet, "/v1/agent-templates/fraud-bands/releases/1", nil, http.StatusOK)
	spec, _ := release["spec"].(map[string]any)
	pins, _ := spec["dependencies"].([]any)
	if release["status"] != "draft" || spec["instructions"] != system || spec["provider"] != "bands" ||
		spec["model"] != "bands-1" || len(pins) != 1 {
		t.Fatalf("release = %v", release)
	}
	pin, _ := pins[0].(map[string]any)
	if pin["kind"] != "registry_agent" || pin["name"] != "fraud-bands" || pin["version"] != "1" ||
		etag == "" || pin["hash"] != etag {
		t.Fatalf("the release does not pin the draft version it carries: %v (etag %q)", pin, etag)
	}

	// The campaign runs the draft's cases against the release and is the
	// evidence its review needs.
	campaign := created(evaluator, http.MethodPost, "/v1/agent-templates/fraud-bands/releases/1/campaigns",
		map[string]any{"suite_id": "fraud-bands-draft-cases", "suite_version": 1})
	campaignView, _ := campaign["campaign"].(map[string]any)
	campaignID, _ := campaignView["campaign_id"].(string)
	review := created(author, http.MethodPost, "/v1/agent-templates/fraud-bands/releases/1/review-request",
		map[string]any{
			"campaign_ids": []string{campaignID}, "evidence_ids": []string{"evaluation:" + campaignID},
			"reviewers": []string{"rhea"}, "expires_at": "2099-01-01T00:00:00Z",
		})
	created(reviewer, http.MethodPost, "/v1/agent-templates/fraud-bands/releases/1/review", map[string]any{
		"request_id": review["request_id"], "decision": "approve", "reason": "Both bands classified in every trial.",
	})
	approved := d.want(author, http.MethodGet, "/v1/agent-templates/fraud-bands/releases/1", nil, http.StatusOK)
	if approved["status"] != "approved" {
		t.Fatalf("release after review = %v, want approved", approved["status"])
	}

	// The model regresses. The draft check and a campaign on the next release
	// fail on the same cases, and the failing campaign cannot carry a review.
	model.mu.Lock()
	model.regress = true
	model.mu.Unlock()
	created(author, http.MethodPost, "/v1/agents", map[string]any{
		"name": "fraud-bands", "provider": "bands", "model": "bands-2", "system": system,
		"schema": map[string]any{
			"type": "object", "required": []string{"risk"},
			"properties": map[string]any{"risk": map[string]any{"type": "string"}},
		},
	})
	check = created(evaluator, http.MethodPost, "/v1/agents/fraud-bands/evals/run", map[string]any{"version": 2})
	if check["passed"] != float64(0) || check["failed"] != float64(2) {
		t.Fatalf("draft check after the regression = %v, want both cases failing", check)
	}
	second := created(author, http.MethodPost, "/v1/agents/fraud-bands/release",
		terms(func(b map[string]any) { b["version"] = 2 }))
	if second["release"] != float64(2) || second["template_registered"] != false ||
		second["suite_version"] != float64(2) {
		t.Fatalf("second release = %v", second)
	}
	failing := created(evaluator, http.MethodPost, "/v1/agent-templates/fraud-bands/releases/2/campaigns",
		map[string]any{"suite_id": "fraud-bands-draft-cases", "suite_version": 2})
	failingView, _ := failing["campaign"].(map[string]any)
	failingID, _ := failingView["campaign_id"].(string)
	status, out = post(author, "/v1/agent-templates/fraud-bands/releases/2/review-request", map[string]any{
		"campaign_ids": []string{failingID}, "evidence_ids": []string{"evaluation:" + failingID},
		"reviewers": []string{"rhea"}, "expires_at": "2099-01-01T00:00:00Z",
	})
	if status >= 200 && status <= 299 {
		t.Fatalf("a release whose cases fail was put up for review: %d %v", status, out)
	}
	refusal(t, out, "blocks release review")
}
