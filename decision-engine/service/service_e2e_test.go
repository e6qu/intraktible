// SPDX-License-Identifier: AGPL-3.0-or-later

package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/e6qu/intraktible/decision-engine/analytics"
	"github.com/e6qu/intraktible/decision-engine/assertions"
	"github.com/e6qu/intraktible/decision-engine/command"
	"github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/export"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/decision-engine/history"
	"github.com/e6qu/intraktible/decision-engine/internal/flowtest"
	"github.com/e6qu/intraktible/decision-engine/models"
	"github.com/e6qu/intraktible/decision-engine/monitor"
	"github.com/e6qu/intraktible/decision-engine/notify"
	"github.com/e6qu/intraktible/decision-engine/policy"
	"github.com/e6qu/intraktible/decision-engine/preapproval"
	"github.com/e6qu/intraktible/decision-engine/schedule"
	"github.com/e6qu/intraktible/decision-engine/service"
	"github.com/e6qu/intraktible/decision-engine/shadow"
	modelingdomain "github.com/e6qu/intraktible/modeling/domain"
	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/effect"
	"github.com/e6qu/intraktible/platform/entity"
	"github.com/e6qu/intraktible/platform/erasure"
	"github.com/e6qu/intraktible/platform/httpx"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/privacy"
	"github.com/e6qu/intraktible/platform/testutil"
)

// rawGet does an authed GET and returns the body (export endpoints return
// text/xml, not JSON, so api.Request's JSON decode does not fit).
func rawGet(t *testing.T, api *testutil.API, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, api.Server.URL+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", api.Key)
	resp, err := api.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestImportFlowOverHTTP(t *testing.T) {
	api := startEngine(t)
	api.Request(
		t, http.MethodPost, "/v1/flows/import", map[string]any{},
		http.StatusGone, nil,
	)
}

type fieldSealer struct {
	v      *erasure.Vault
	fields map[string]bool
}

func (f fieldSealer) SealPII(ctx context.Context, id identity.Identity, subject string, doc json.RawMessage) (json.RawMessage, error) {
	return f.v.SealFields(ctx, id, subject, doc, f.fields)
}

func (f fieldSealer) OpenPII(ctx context.Context, id identity.Identity, subject string, doc json.RawMessage) (json.RawMessage, error) {
	return f.v.OpenFields(ctx, id, subject, doc)
}

func TestDecisionRecordErasure(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	vault := erasure.NewVault(st)
	decide := command.NewDecideHandler(log, st,
		command.WithPIISealer(fieldSealer{v: vault, fields: map[string]bool{"ssn": true}}))
	svc := service.New(command.NewHandler(log), decide, preapproval.NewHandler(log), st)
	svc.UseEraser(vault)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	api := testutil.StartAPI(t, log, st, "test-key", id, svc.Routes, flows.Projector{}, history.Projector{})

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "kyc", "name": "KYC"}, http.StatusCreated, &created)
	// The flow reads only the non-PII "score"; "ssn" rides along in the input.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{
					"assignments": []map[string]any{{"target": "decision", "expr": `score > 0 ? "OK":"NO"`}},
				}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"decision"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	var dec struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
		Seq        uint64 `json:"seq"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodPost, "/v1/flows/kyc/sandbox/decide", map[string]any{
			"entity_type": "customer", "entity_id": "ada",
			"data": map[string]any{"score": 1, "ssn": "123-45-6789"},
		}, http.StatusOK, &dec)
		return dec.Status == "completed"
	}) {
		t.Fatal("decide never completed")
	}
	if dec.Seq == 0 {
		t.Fatal("recorded decide response has no final event sequence")
	}

	// The recorded decision input has the SSN sealed at rest. Poll: the history
	// projection applies the decision event asynchronously off the bus, so a read
	// immediately after the decide HTTP response can race it (flaky under -race).
	var rec history.Record
	if !testutil.Eventually(t, func() bool {
		var rerr error
		rec, _, rerr = history.Read(context.Background(), st, id, dec.DecisionID)
		return rerr == nil && strings.Contains(string(rec.Data), "$intraktible_erased")
	}) {
		t.Fatalf("decision SSN not sealed at rest: %s", rec.Data)
	}
	if strings.Contains(string(rec.Data), "123-45-6789") {
		t.Fatalf("raw SSN present in recorded decision: %s", rec.Data)
	}

	readSSN := func() string {
		var got struct {
			Data map[string]any `json:"data"`
		}
		api.Request(t, http.MethodGet, "/v1/decisions/"+dec.DecisionID, nil, http.StatusOK, &got)
		s, _ := got.Data["ssn"].(string)
		return s
	}
	// An authorized read unseals it; the non-PII score is untouched.
	if got := readSSN(); got != "123-45-6789" {
		t.Fatalf("unsealed decision ssn = %q", got)
	}

	// Erasing the subject shreds the recorded decision PII.
	if err := vault.Erase(context.Background(), id, "customer/ada"); err != nil {
		t.Fatal(err)
	}
	if got := readSSN(); got != "[erased]" {
		t.Fatalf("decision ssn after erasure = %q, want [erased]", got)
	}
}

// PII that flows through a NODE output (not just the final input/output) is sealed
// at rest and erasable too — otherwise the node trace would defeat crypto-shred.
func TestNodeTraceErasure(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	vault := erasure.NewVault(st)
	decide := command.NewDecideHandler(log, st,
		command.WithPIISealer(fieldSealer{v: vault, fields: map[string]bool{"ssn": true}}))
	svc := service.New(command.NewHandler(log), decide, preapproval.NewHandler(log), st)
	svc.UseEraser(vault)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	api := testutil.StartAPI(t, log, st, "test-key", id, svc.Routes, flows.Projector{}, history.Projector{})

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "trace", "name": "Trace"}, http.StatusCreated, &created)
	// An assignment node echoes the PII "ssn" into its output, so the node-trace
	// output carries PII that must be sealed.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "ssn", "expr": "ssn"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"ssn"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	var dec struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
	}
	if !testutil.Eventually(t, func() bool {
		dec = struct {
			DecisionID string `json:"decision_id"`
			Status     string `json:"status"`
		}{}
		api.Request(t, http.MethodPost, "/v1/flows/trace/sandbox/decide", map[string]any{
			"entity_type": "customer", "entity_id": "ada", "data": map[string]any{"ssn": "123-45-6789"},
		}, http.StatusOK, &dec)
		return dec.Status == "completed"
	}) {
		t.Fatal("decide never completed")
	}

	// The 'a' node's recorded output has the SSN sealed at rest.
	var rec history.Record
	if !testutil.Eventually(t, func() bool {
		rec = history.Record{}
		var rerr error
		rec, _, rerr = history.Read(context.Background(), st, id, dec.DecisionID)
		if rerr != nil {
			return false
		}
		for _, node := range rec.Nodes {
			if node.NodeID == "a" && len(node.Output) > 0 {
				return true
			}
		}
		return false
	}) {
		t.Fatal("assignment node output never projected")
	}
	var aOut string
	for _, n := range rec.Nodes {
		if n.NodeID == "a" {
			aOut = string(n.Output)
		}
	}
	if aOut == "" || strings.Contains(aOut, "123-45-6789") || !strings.Contains(aOut, "$intraktible_erased") {
		t.Fatalf("node 'a' output not sealed at rest: %s", aOut)
	}

	nodeSSN := func() string {
		var got struct {
			Nodes []struct {
				NodeID string         `json:"node_id"`
				Output map[string]any `json:"output"`
			} `json:"nodes"`
		}
		api.Request(t, http.MethodGet, "/v1/decisions/"+dec.DecisionID, nil, http.StatusOK, &got)
		for _, n := range got.Nodes {
			if n.NodeID == "a" {
				s, _ := n.Output["ssn"].(string)
				return s
			}
		}
		return ""
	}
	if got := nodeSSN(); got != "123-45-6789" {
		t.Fatalf("authorized read should unseal the node-trace ssn, got %q", got)
	}
	if err := vault.Erase(context.Background(), id, "customer/ada"); err != nil {
		t.Fatal(err)
	}
	if got := nodeSSN(); got != "[erased]" {
		t.Fatalf("node-trace ssn after erasure = %q, want [erased]", got)
	}
}

func TestWhatifOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "whatif", "name": "What If"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{
					"assignments": []map[string]any{{"target": "decision", "expr": `score > 5 ? "A":"B"`}},
				}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"decision"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	var rep struct {
		Field       string `json:"field"`
		Transitions int    `json:"transitions"`
		Points      []struct {
			Value   float64        `json:"value"`
			Output  map[string]any `json:"output"`
			Changed bool           `json:"changed"`
		} `json:"points"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/whatif", map[string]any{
		"base": map[string]any{}, "field": "score", "values": []any{1, 3, 7, 9},
	}, http.StatusOK, &rep)
	if rep.Field != "score" || len(rep.Points) != 4 || rep.Transitions != 1 {
		t.Fatalf("whatif report = %+v", rep)
	}
	if rep.Points[0].Output["decision"] != "B" || rep.Points[3].Output["decision"] != "A" {
		t.Fatalf("whatif outcomes = %+v", rep.Points)
	}

	// A missing field is a 400.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/whatif",
		map[string]any{"values": []any{1}}, http.StatusBadRequest, nil)
}

func TestShadowEvaluationOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "shadowflow", "name": "Shadow"}, http.StatusCreated, &created)

	publish := func(decision string) {
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
			"graph": map[string]any{
				"nodes": []map[string]any{
					{"id": "in", "type": "input"},
					{"id": "a", "type": "assignment", "config": map[string]any{
						"assignments": []map[string]any{{"target": "decision", "expr": "'" + decision + "'"}},
					}},
					{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"decision"}}},
				},
				"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
			},
		}, http.StatusCreated, nil)
	}
	publish("A") // v1
	publish("B") // v2 — diverges
	publish("A") // v3 — agrees with v1

	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/shadow",
		map[string]any{"environment": "sandbox", "version": 2}, http.StatusOK, nil)

	// Wait until v1 is the live champion (the deploy projection caught up), so the
	// shadow (v2) actually runs alongside it rather than v2 being the latest.
	decide := func() string {
		var dec struct {
			Status string         `json:"status"`
			Data   map[string]any `json:"data"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/shadowflow/sandbox/decide",
			map[string]any{"data": map[string]any{}}, http.StatusOK, &dec)
		if dec.Status != "completed" {
			return ""
		}
		s, _ := dec.Data["decision"].(string)
		return s
	}
	if !testutil.Eventually(t, func() bool { return decide() == "A" }) {
		t.Fatal("v1 never became the live champion")
	}

	type envShadow struct {
		ShadowVersion int    `json:"shadow_version"`
		LiveVersion   int    `json:"live_version"`
		MatchBasis    string `json:"match_basis"`
		Total         int    `json:"total"`
		Matched       int    `json:"matched"`
		Diverged      int    `json:"diverged"`
		Samples       []struct {
			DecisionID    string   `json:"decision_id"`
			ChangedFields []string `json:"changed_fields"`
		} `json:"samples"`
	}
	readReport := func() (map[string]int, envShadow) {
		var got struct {
			Shadows map[string]int       `json:"shadows"`
			Report  map[string]envShadow `json:"report"`
		}
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/shadow", nil, http.StatusOK, &got)
		return got.Shadows, got.Report["sandbox"]
	}

	// The shadow (v2 → "B") diverges from the live champion (v1 → "A").
	if !testutil.Eventually(t, func() bool {
		shadows, env := readReport()
		return shadows["sandbox"] == 2 &&
			env.LiveVersion == 1 &&
			env.ShadowVersion == 2 &&
			env.MatchBasis == "output" &&
			env.Diverged >= 1 &&
			env.Matched == 0 &&
			len(env.Samples) >= 1 &&
			env.Samples[0].DecisionID != "" &&
			len(env.Samples[0].ChangedFields) == 1 &&
			env.Samples[0].ChangedFields[0] == "decision"
	}) {
		_, env := readReport()
		t.Fatalf("expected divergence under shadow v2, got %+v", env)
	}

	// Switching the shadow to v3 (which agrees with v1) resets the comparison and
	// records matches instead.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/shadow",
		map[string]any{"environment": "sandbox", "version": 3}, http.StatusOK, nil)
	if !testutil.Eventually(t, func() bool {
		decide()
		_, env := readReport()
		return env.ShadowVersion == 3 && env.Matched >= 1 && env.Diverged == 0
	}) {
		_, env := readReport()
		t.Fatalf("expected matches under shadow v3, got %+v", env)
	}

	// Clearing the shadow removes the assignment.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/shadow",
		map[string]any{"environment": "sandbox", "version": 0}, http.StatusOK, nil)
	if !testutil.Eventually(t, func() bool {
		shadows, _ := readReport()
		return shadows["sandbox"] == 0
	}) {
		t.Fatal("clearing the shadow did not remove the assignment")
	}
}

func TestImportBundleOverHTTP(t *testing.T) {
	api := startEngine(t)
	api.Request(
		t, http.MethodPost, "/v1/flows/import-bundle", map[string]any{},
		http.StatusGone, nil,
	)
}

func TestExportFlowOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "exp", "name": "Exp Flow"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "s", "type": "split", "name": "score", "config": map[string]any{"condition": "true"}},
				{"id": "out", "type": "output"},
				{"id": "decline", "type": "output"},
			},
			"edges": []map[string]any{
				{"from": "in", "to": "s"},
				{"from": "s", "to": "out", "branch": "yes"},
				{"from": "s", "to": "decline", "branch": "no"},
			},
		},
	}, http.StatusCreated, nil)

	// Mermaid flowchart (waits for the async flow projection to catch up).
	var mermaid string
	if !testutil.Eventually(t, func() bool {
		code, body := rawGet(t, api, "/v1/flows/"+created.FlowID+"/export?format=mermaid")
		mermaid = body
		return code == http.StatusOK && strings.Contains(body, "s{") // the split node rendered
	}) {
		t.Fatalf("mermaid export never reflected the published graph:\n%s", mermaid)
	}
	if !strings.Contains(mermaid, "flowchart TD") || !strings.Contains(mermaid, "s -->|yes| out") {
		t.Fatalf("mermaid flowchart incomplete:\n%s", mermaid)
	}

	// BPMN with diagram interchange.
	code, bpmn := rawGet(t, api, "/v1/flows/"+created.FlowID+"/export?format=bpmn")
	if code != http.StatusOK || !strings.Contains(bpmn, "<bpmn:definitions") || !strings.Contains(bpmn, "<bpmndi:BPMNDiagram") {
		t.Fatalf("bpmn export incomplete (status %d):\n%s", code, bpmn)
	}

	// Graphviz DOT.
	code, dot := rawGet(t, api, "/v1/flows/"+created.FlowID+"/export?format=dot")
	if code != http.StatusOK || !strings.Contains(dot, "digraph flow {") || !strings.Contains(dot, `"s" -> "out" [label="yes"];`) {
		t.Fatalf("dot export incomplete (status %d):\n%s", code, dot)
	}

	// Round-trippable JSON (the graph re-imports into POST .../versions).
	code, raw := rawGet(t, api, "/v1/flows/"+created.FlowID+"/export?format=json")
	if code != http.StatusOK {
		t.Fatalf("json export status %d:\n%s", code, raw)
	}
	var fx export.FlowExport
	if err := json.Unmarshal([]byte(raw), &fx); err != nil {
		t.Fatalf("json export not valid: %v\n%s", err, raw)
	}
	if fx.Slug == "" || len(fx.Graph.Nodes) == 0 {
		t.Fatalf("json export missing slug/graph:\n%s", raw)
	}

	// Unknown format → 400.
	if code, _ := rawGet(t, api, "/v1/flows/"+created.FlowID+"/export?format=svg"); code != http.StatusBadRequest {
		t.Fatalf("unknown format → %d, want 400", code)
	}
}

func TestExportDecisionTraceOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "trace", "name": "Trace"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "d", "expr": "'OK'"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"d"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	// Decide (retries until the flow projection is live), capturing the decision id.
	var dec struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
	}
	if !testutil.Eventually(t, func() bool {
		dec = struct {
			DecisionID string `json:"decision_id"`
			Status     string `json:"status"`
		}{}
		api.Request(t, http.MethodPost, "/v1/flows/trace/sandbox/decide", map[string]any{"data": map[string]any{}}, http.StatusOK, &dec)
		return dec.Status == "completed" && dec.DecisionID != ""
	}) {
		t.Fatal("decide never completed")
	}

	// The decision run exports as a Mermaid sequence diagram with its node trace.
	// Poll until the FULL trace is projected: the history projection applies the
	// node-evaluated events before the terminal DecisionCompleted, so waiting only
	// for the node line can observe a partial trace missing "completed" (flaky).
	var trace string
	if !testutil.Eventually(t, func() bool {
		code, body := rawGet(t, api, "/v1/decisions/"+dec.DecisionID+"/export")
		trace = body
		return code == http.StatusOK &&
			strings.Contains(body, "Note over E: a (assignment)") &&
			strings.Contains(body, "E-->>C: completed")
	}) {
		t.Fatalf("decision trace export incomplete:\n%s", trace)
	}
	if !strings.Contains(trace, "sequenceDiagram") {
		t.Fatalf("sequence diagram incomplete:\n%s", trace)
	}

	// The run also exports as a Graphviz DOT path...
	code, dot := rawGet(t, api, "/v1/decisions/"+dec.DecisionID+"/export?format=dot")
	if code != http.StatusOK || !strings.Contains(dot, "digraph run {") || !strings.Contains(dot, `"a" [label="a (assignment)"`) {
		t.Fatalf("run DOT export incomplete (status %d):\n%s", code, dot)
	}
	// ...and as the full decision record JSON.
	code, raw := rawGet(t, api, "/v1/decisions/"+dec.DecisionID+"/export?format=json")
	if code != http.StatusOK {
		t.Fatalf("run JSON export status %d:\n%s", code, raw)
	}
	var rec history.Record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatalf("run JSON not valid: %v\n%s", err, raw)
	}
	if rec.DecisionID != dec.DecisionID || rec.Status != "completed" {
		t.Fatalf("run JSON mismatch: %+v", rec)
	}
	// Unknown format → 400.
	if code, _ := rawGet(t, api, "/v1/decisions/"+dec.DecisionID+"/export?format=svg"); code != http.StatusBadRequest {
		t.Fatalf("unknown run format → %d, want 400", code)
	}
}

func TestDecideBatchOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "batch", "name": "Batch"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "d", "expr": "'OK'"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"d"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
		"input_schema": map[string]any{"type": "object", "required": []string{"x"}},
	}, http.StatusCreated, nil)

	// Batch over three rows: two valid, one missing the required field → rejected.
	type result struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
	}
	var resp struct {
		Total, Completed, Failed, Rejected int
		Results                            []result `json:"results"`
	}
	if !testutil.Eventually(t, func() bool {
		resp = struct {
			Total, Completed, Failed, Rejected int
			Results                            []result `json:"results"`
		}{}
		api.Request(t, http.MethodPost, "/v1/flows/batch/sandbox/decide/batch", map[string]any{
			"dataset": []map[string]any{{"x": 1}, {"x": 2}, {}},
		}, http.StatusOK, &resp)
		return resp.Total == 3 && resp.Completed == 2
	}) {
		t.Fatalf("batch never completed two rows: %+v", resp)
	}
	if resp.Rejected != 1 {
		t.Fatalf("expected 1 rejected (missing required field), got %+v", resp)
	}
	for _, r := range resp.Results[:2] {
		if r.Status != "completed" || r.DecisionID == "" {
			t.Fatalf("completed rows must carry a decision id: %+v", r)
		}
	}

	// The completed rows were recorded as real decisions in history.
	var hist struct {
		Decisions []json.RawMessage `json:"decisions"`
	}
	api.Request(t, http.MethodGet, "/v1/decisions", nil, http.StatusOK, &hist)
	if len(hist.Decisions) < 2 {
		t.Fatalf("batch decisions not recorded in history: %d", len(hist.Decisions))
	}

	// An empty dataset is a 400.
	api.Request(t, http.MethodPost, "/v1/flows/batch/sandbox/decide/batch", map[string]any{"dataset": []any{}}, http.StatusBadRequest, nil)
}

type fakeCompleter struct{ graph string }

func (fakeCompleter) Complete(_ context.Context, _, prompt string) (string, error) {
	return "FAKE-COMPLETION for: " + prompt, nil
}

func (f fakeCompleter) CompleteJSON(_ context.Context, _, _ string, _ json.RawMessage) (json.RawMessage, error) {
	if f.graph == "" {
		return json.RawMessage(`{}`), nil // an unusable graph (no input/output) → 422
	}
	return json.RawMessage(f.graph), nil
}

func TestCopilotGenerate(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	svc := service.New(command.NewHandler(log), command.NewDecideHandler(log, st), preapproval.NewHandler(log), st)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "author"}

	// A completer returning a valid graph → 200 with an applyable graph.
	good := fakeCompleter{graph: `{"nodes":[{"id":"in","type":"input"},{"id":"out","type":"output","config":{"fields":["x"]}}],"edges":[{"from":"in","to":"out"}]}`}
	svc.UseCopilot(good)
	api := testutil.StartAPI(t, log, st, "test-key", id, svc.Routes, flows.Projector{})
	var gen struct {
		Graph struct {
			Nodes []map[string]any `json:"nodes"`
		} `json:"graph"`
	}
	api.Request(t, http.MethodPost, "/v1/copilot/generate", map[string]any{"prompt": "approve everyone"}, http.StatusOK, &gen)
	if len(gen.Graph.Nodes) != 2 {
		t.Fatalf("generated graph nodes = %d, want 2", len(gen.Graph.Nodes))
	}

	// A completer returning an unusable graph → 422 (validated server-side, never applied).
	log2, st2 := testutil.NewLogStore(t)
	svc2 := service.New(command.NewHandler(log2), command.NewDecideHandler(log2, st2), preapproval.NewHandler(log2), st2)
	svc2.UseCopilot(fakeCompleter{})
	api2 := testutil.StartAPI(t, log2, st2, "test-key", id, svc2.Routes, flows.Projector{})
	api2.Request(t, http.MethodPost, "/v1/copilot/generate", map[string]any{"prompt": "x"}, http.StatusUnprocessableEntity, nil)
}

func TestCopilotOverHTTP(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	svc := service.New(command.NewHandler(log), command.NewDecideHandler(log, st), preapproval.NewHandler(log), st)
	svc.UseCopilot(fakeCompleter{})
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "author"}
	api := testutil.StartAPI(t, log, st, "test-key", id, svc.Routes, flows.Projector{}, history.Projector{})

	var explain struct {
		Text string `json:"text"`
	}
	api.Request(t, http.MethodPost, "/v1/copilot/explain", map[string]any{
		"graph": map[string]any{"nodes": []any{map[string]any{"id": "in", "type": "input"}}, "edges": []any{}},
	}, http.StatusOK, &explain)
	if !strings.Contains(explain.Text, "FAKE-COMPLETION") {
		t.Fatalf("explain text = %q", explain.Text)
	}

	var suggest struct {
		Text string `json:"text"`
	}
	api.Request(t, http.MethodPost, "/v1/copilot/suggest", map[string]any{"prompt": "approve when fico >= 700"}, http.StatusOK, &suggest)
	if !strings.Contains(suggest.Text, "FAKE-COMPLETION") {
		t.Fatalf("suggest text = %q", suggest.Text)
	}

	// An empty suggest prompt is a 400.
	api.Request(t, http.MethodPost, "/v1/copilot/suggest", map[string]any{"prompt": ""}, http.StatusBadRequest, nil)
}

func TestCopilotUnconfiguredReturns503(t *testing.T) {
	// startEngine wires no copilot.
	api := startEngine(t)
	api.Request(t, http.MethodPost, "/v1/copilot/suggest", map[string]any{"prompt": "x"}, http.StatusServiceUnavailable, nil)
}

func TestDecideStreamOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "stream", "name": "Stream"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "d", "expr": "'OK'"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"d"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
		"input_schema": map[string]any{"type": "object", "required": []string{"x"}},
	}, http.StatusCreated, nil)

	// Stream three NDJSON rows: two valid, one missing the required field → rejected.
	ndjson := "{\"x\":1}\n{\"x\":2}\n{}\n"
	var body string
	if !testutil.Eventually(t, func() bool {
		req, err := http.NewRequest(http.MethodPost, api.Server.URL+"/v1/flows/stream/sandbox/decide/stream", strings.NewReader(ndjson))
		if err != nil {
			return false
		}
		req.Header.Set("X-Api-Key", api.Key)
		resp, err := api.Server.Client().Do(req)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		b, _ := io.ReadAll(resp.Body)
		body = string(b)
		return strings.Count(body, `"status":"completed"`) == 2
	}) {
		t.Fatalf("stream never completed two rows:\n%s", body)
	}
	if !strings.Contains(body, `"status":"rejected"`) {
		t.Fatalf("expected one rejected row (missing required field):\n%s", body)
	}
	// One NDJSON result line per input row.
	if lines := strings.Split(strings.TrimSpace(body), "\n"); len(lines) != 3 {
		t.Fatalf("expected 3 NDJSON result lines, got %d:\n%s", len(lines), body)
	}
}

func TestDecideAppliesPolicyOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "scored", "name": "Scored"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "score", "expr": "score"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"score"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	// A policy bound to the flow: high score auto-approves, else refer.
	var pol struct {
		PolicyID string `json:"policy_id"`
	}
	api.Request(t, http.MethodPost, "/v1/policies", map[string]any{"name": "scored-stp", "flow_slug": "scored"}, http.StatusCreated, &pol)
	api.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/versions", map[string]any{
		"spec": map[string]any{
			"rules":   []map[string]any{{"when": "score >= 0.85", "disposition": "approve", "code": "P-AUTO"}},
			"default": "refer",
		},
	}, http.StatusCreated, nil)

	type decideResp struct {
		DecisionID  string `json:"decision_id"`
		Status      string `json:"status"`
		Disposition string `json:"disposition"`
	}
	// Decide a high score → the policy auto-approves (retry while both the flow and
	// policy projections catch up).
	var dec decideResp
	if !testutil.Eventually(t, func() bool {
		dec = decideResp{}
		api.Request(t, http.MethodPost, "/v1/flows/scored/sandbox/decide", map[string]any{"data": map[string]any{"score": 0.9}}, http.StatusOK, &dec)
		return dec.Status == "completed" && dec.Disposition == string(policy.Approve)
	}) {
		t.Fatalf("policy never auto-approved: %+v", dec)
	}

	// The disposition is recorded first-class on the decision record (poll: the
	// history projection applies the decision event asynchronously, so the record
	// can 404 or read stale immediately after the decide response).
	var rec history.Record
	if !testutil.Eventually(t, func() bool {
		rec = history.Record{}
		if api.RequestStatus(t, http.MethodGet, "/v1/decisions/"+dec.DecisionID, nil, &rec) != http.StatusOK {
			return false
		}
		return rec.Disposition == string(policy.Approve) && rec.PolicyID == pol.PolicyID && rec.PolicyVersion == 1
	}) {
		t.Fatalf("decision record missing policy disposition: %+v", rec)
	}

	// A low score refers (the residual that needs a human).
	var low decideResp
	api.Request(t, http.MethodPost, "/v1/flows/scored/sandbox/decide", map[string]any{"data": map[string]any{"score": 0.2}}, http.StatusOK, &low)
	if low.Disposition != string(policy.Refer) {
		t.Fatalf("low score should refer, got %q", low.Disposition)
	}

	// The dispositions roll up into analytics (the automation-rate breakdown).
	type metrics struct {
		ByDisposition map[string]int `json:"by_disposition"`
	}
	var m metrics
	if !testutil.Eventually(t, func() bool {
		m = metrics{}
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/metrics", nil, http.StatusOK, &m)
		return m.ByDisposition["approve"] >= 1 && m.ByDisposition["refer"] >= 1
	}) {
		t.Fatalf("disposition breakdown not in metrics: %+v", m)
	}
}

func TestPolicyEvaluationFailureFailsDecision(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{
		"slug": "policy-failure", "name": "Policy failure",
	}, http.StatusCreated, &created)
	api.Request(
		t,
		http.MethodPost,
		"/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("APPROVE")},
		http.StatusCreated,
		nil,
	)
	var pol struct {
		PolicyID string `json:"policy_id"`
	}
	api.Request(t, http.MethodPost, "/v1/policies", map[string]any{
		"name": "requires-score", "flow_slug": "policy-failure",
	}, http.StatusCreated, &pol)
	api.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/versions", map[string]any{
		"spec": map[string]any{
			"rules": []map[string]any{{
				"when": "score >= 0.8", "disposition": "approve",
			}},
			"default": "decline",
		},
	}, http.StatusCreated, nil)

	var result struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
		Error      string `json:"error"`
	}
	if !testutil.Eventually(t, func() bool {
		result = struct {
			DecisionID string `json:"decision_id"`
			Status     string `json:"status"`
			Error      string `json:"error"`
		}{}
		api.Request(t, http.MethodPost, "/v1/flows/policy-failure/sandbox/decide",
			map[string]any{"data": map[string]any{}}, http.StatusOK, &result)
		return result.Status == "failed" && strings.Contains(result.Error, "score")
	}) {
		t.Fatalf("policy evaluation did not fail the decision: %+v", result)
	}
	var record history.Record
	if !testutil.Eventually(t, func() bool {
		record = history.Record{}
		code := api.RequestStatus(
			t,
			http.MethodGet,
			"/v1/decisions/"+result.DecisionID,
			nil,
			&record,
		)
		return code == http.StatusOK && record.Status == "failed"
	}) {
		t.Fatalf("failed policy decision was not projected: %+v", record)
	}
	if record.Disposition != "" || !strings.Contains(record.Error, "score") {
		t.Fatalf("policy failure was converted into a disposition: %+v", record)
	}
}

func TestPolicyFourEyesControlsGovernedServingOverHTTP(t *testing.T) {
	api := startEngine(t)
	makerID := identity.Identity{Org: api.Identity.Org, Workspace: api.Identity.Workspace, Actor: "policy-maker"}
	checkerID := identity.Identity{Org: api.Identity.Org, Workspace: api.Identity.Workspace, Actor: "policy-checker"}
	maker := api.AddKey("policy-maker-key", auth.APIKey{
		ID: "policy-maker", Identity: makerID, Scope: auth.ScopeAll, Role: auth.RoleApprover,
	})
	checker := api.AddKey("policy-checker-key", auth.APIKey{
		ID: "policy-checker", Identity: checkerID, Scope: auth.ScopeAll, Role: auth.RoleApprover,
	})

	var created struct {
		FlowID string `json:"flow_id"`
	}
	maker.Request(t, http.MethodPost, "/v1/flows",
		map[string]any{"slug": "governed-policy", "name": "Governed Policy"},
		http.StatusCreated, &created)
	maker.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"score"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "out"}},
		},
	}, http.StatusCreated, nil)
	checker.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "staging", "version": 1}, http.StatusCreated, nil)

	var pol struct {
		PolicyID string `json:"policy_id"`
	}
	maker.Request(t, http.MethodPost, "/v1/policies",
		map[string]any{"name": "governed bands", "flow_slug": "governed-policy"},
		http.StatusCreated, &pol)
	publish := func(disposition string) {
		t.Helper()
		maker.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/versions", map[string]any{
			"spec": map[string]any{
				"rules": []map[string]any{{
					"when": "score >= 0", "disposition": disposition,
				}},
				"default": disposition,
			},
		}, http.StatusCreated, nil)
	}
	requestApproval := func() string {
		t.Helper()
		var out struct {
			RequestID string `json:"request_id"`
		}
		maker.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/approval-request",
			nil, http.StatusOK, &out)
		return out.RequestID
	}
	decide := func(client *testutil.API, env string) string {
		t.Helper()
		var out struct {
			Status      string `json:"status"`
			Disposition string `json:"disposition"`
		}
		client.Request(t, http.MethodPost, "/v1/flows/governed-policy/"+env+"/decide",
			map[string]any{"data": map[string]any{"score": 1}}, http.StatusOK, &out)
		if out.Status != "completed" {
			t.Fatalf("%s decision did not complete: %+v", env, out)
		}
		return out.Disposition
	}

	publish("approve")
	if !testutil.Eventually(t, func() bool {
		return maker.RequestStatus(t, http.MethodPost, "/v1/flows/governed-policy/staging/decide",
			map[string]any{"data": map[string]any{"score": 1}}, nil) == http.StatusBadRequest
	}) {
		t.Fatal("published policy without an approved version must reject governed decisions with 400")
	}
	req1 := requestApproval()
	maker.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/approve",
		map[string]any{"request_id": req1, "reason": "self"}, http.StatusBadRequest, nil)
	checker.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/approve",
		map[string]any{"request_id": req1, "reason": "v1 bands reviewed"}, http.StatusOK, nil)
	if got := decide(checker, "staging"); got != "approve" {
		t.Fatalf("approved v1 staging disposition = %q, want approve", got)
	}

	publish("decline")
	if got := decide(maker, "sandbox"); got != "decline" {
		t.Fatalf("sandbox did not follow published v2: %q", got)
	}
	if got := decide(checker, "staging"); got != "approve" {
		t.Fatalf("unapproved v2 changed staging: %q", got)
	}
	var preview struct {
		Status      string `json:"status"`
		Disposition string `json:"disposition"`
	}
	checker.Request(t, http.MethodPost, "/v1/flows/governed-policy/staging/decide",
		map[string]any{"data": map[string]any{"score": 1}, "preview": true},
		http.StatusOK, &preview)
	if preview.Status != "completed" || preview.Disposition != "approve" {
		t.Fatalf("unapproved v2 changed governed preview: %+v", preview)
	}

	req2 := requestApproval()
	checker.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/approve",
		map[string]any{"request_id": req2, "reason": "v2 impact accepted"}, http.StatusOK, nil)
	if got := decide(checker, "staging"); got != "decline" {
		t.Fatalf("approved v2 did not become staging serving policy: %q", got)
	}
}

func TestPreApprovalOverHTTP(t *testing.T) {
	api := startEngine(t)
	var granted struct {
		PreApprovalID string `json:"preapproval_id"`
	}
	api.Request(t, http.MethodPost, "/v1/preapprovals", map[string]any{
		"entity_type": "applicant", "entity_id": "acme", "disposition": "approve",
		"terms": map[string]any{"limit": 15000}, "valid_days": 90, "policy_id": "p1",
	}, http.StatusCreated, &granted)
	if granted.PreApprovalID == "" {
		t.Fatal("grant returned no id")
	}

	// It is readable by entity (retry while the projection catches up).
	type view struct {
		Disposition string `json:"disposition"`
		Status      string `json:"status"`
	}
	var v view
	if !testutil.Eventually(t, func() bool {
		v = view{}
		api.Request(t, http.MethodGet, "/v1/preapprovals/applicant/acme", nil, http.StatusOK, &v)
		return v.Status == "active" && v.Disposition == "approve"
	}) {
		t.Fatalf("pre-approval not active: %+v", v)
	}

	// Revoking flips it to revoked.
	api.Request(t, http.MethodPost, "/v1/preapprovals/applicant/acme/revoke", map[string]any{"reason": "fraud"}, http.StatusOK, nil)
	if !testutil.Eventually(t, func() bool {
		v = view{}
		api.Request(t, http.MethodGet, "/v1/preapprovals/applicant/acme", nil, http.StatusOK, &v)
		return v.Status == "revoked"
	}) {
		t.Fatalf("pre-approval not revoked: %+v", v)
	}
}

func TestDecideHonorsPreApprovalOverHTTP(t *testing.T) {
	api := startEngine(t)
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "honored", "name": "Honored"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{{"id": "in", "type": "input"}, {"id": "out", "type": "output"}},
			"edges": []map[string]any{{"from": "in", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	// Pre-approve the entity with an offer.
	api.Request(t, http.MethodPost, "/v1/preapprovals", map[string]any{
		"entity_type": "applicant", "entity_id": "acme", "disposition": "approve",
		"terms": map[string]any{"limit": 5000}, "valid_days": 30,
	}, http.StatusCreated, nil)

	// Deciding for that entity is served instantly from the pre-approval: approved,
	// with the stored terms as the output, and no flow run.
	type decResp struct {
		DecisionID        string         `json:"decision_id"`
		Status            string         `json:"status"`
		Disposition       string         `json:"disposition"`
		DispositionReason string         `json:"disposition_reason"`
		PreApprovalID     string         `json:"preapproval_id"`
		Data              map[string]any `json:"data"`
	}
	var d decResp
	if !testutil.Eventually(t, func() bool {
		d = decResp{}
		api.Request(t, http.MethodPost, "/v1/flows/honored/sandbox/decide", map[string]any{
			"data": map[string]any{}, "entity_type": "applicant", "entity_id": "acme",
		}, http.StatusOK, &d)
		return d.Status == "completed" && d.Disposition == "approve"
	}) {
		t.Fatalf("pre-approval never honored: %+v", d)
	}
	if d.Data["limit"] != float64(5000) {
		t.Fatalf("honored decision should carry the pre-approval terms: %+v", d.Data)
	}
	// The response itself names the evidence — a caller (and the builder verdict
	// card) can tell the flow never ran without fetching the record.
	if d.PreApprovalID == "" || d.DispositionReason != "pre-approval honored" {
		t.Fatalf("honored response should link the grant: %+v", d)
	}

	// The decision record links the pre-approval and has no node trace (flow
	// skipped). Poll: the history projection applies asynchronously.
	var rec history.Record
	if !testutil.Eventually(t, func() bool {
		rec = history.Record{}
		if api.RequestStatus(t, http.MethodGet, "/v1/decisions/"+d.DecisionID, nil, &rec) != http.StatusOK {
			return false
		}
		return rec.PreApprovalID != "" && len(rec.Nodes) == 0
	}) {
		t.Fatalf("expected a honored record with no node trace: %+v", rec)
	}
}

// TestPreApprovalBoundToFlowNotHonoredElsewhere proves a grant carrying a flow
// binding short-circuits only that flow: an unrelated flow deciding the same
// entity must run its graph, not serve the stored terms.
func TestPreApprovalBoundToFlowNotHonoredElsewhere(t *testing.T) {
	api := startEngine(t)
	passthrough := map[string]any{
		"nodes": []map[string]any{{"id": "in", "type": "input"}, {"id": "out", "type": "output"}},
		"edges": []map[string]any{{"from": "in", "to": "out"}},
	}
	for _, slug := range []string{"credit", "fraud"} {
		var flow struct {
			FlowID string `json:"flow_id"`
		}
		api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": slug, "name": slug}, http.StatusCreated, &flow)
		api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions",
			map[string]any{"graph": passthrough}, http.StatusCreated, nil)
	}
	api.Request(t, http.MethodPost, "/v1/preapprovals", map[string]any{
		"entity_type": "applicant", "entity_id": "acme", "disposition": "approve",
		"terms": map[string]any{"limit": 5000}, "valid_days": 30, "flow_slug": "credit",
	}, http.StatusCreated, nil)

	type decResp struct {
		Status      string         `json:"status"`
		Disposition string         `json:"disposition"`
		Data        map[string]any `json:"data"`
	}
	// The bound flow is honored (instant approve with the stored terms).
	var honored decResp
	if !testutil.Eventually(t, func() bool {
		honored = decResp{}
		api.Request(t, http.MethodPost, "/v1/flows/credit/sandbox/decide", map[string]any{
			"data": map[string]any{}, "entity_type": "applicant", "entity_id": "acme",
		}, http.StatusOK, &honored)
		return honored.Status == "completed" && honored.Disposition == "approve"
	}) {
		t.Fatalf("bound flow never honored the grant: %+v", honored)
	}
	// The unrelated flow runs its graph: no approve disposition, no stored terms.
	var other decResp
	api.Request(t, http.MethodPost, "/v1/flows/fraud/sandbox/decide", map[string]any{
		"data": map[string]any{}, "entity_type": "applicant", "entity_id": "acme",
	}, http.StatusOK, &other)
	if other.Disposition == "approve" || other.Data["limit"] != nil {
		t.Fatalf("cross-flow decide must not honor a bound grant: %+v", other)
	}
}

func TestPreApproveBatchOverHTTP(t *testing.T) {
	api := startEngine(t)
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "bulk", "name": "Bulk"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "score", "expr": "score"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"score"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	// Bind a policy: score >= 0.8 -> approve, else refer.
	var pol struct {
		PolicyID string `json:"policy_id"`
	}
	api.Request(t, http.MethodPost, "/v1/policies", map[string]any{"name": "stp", "flow_slug": "bulk"}, http.StatusCreated, &pol)
	api.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/versions", map[string]any{
		"spec": map[string]any{"rules": []map[string]any{{"when": "score >= 0.8", "disposition": "approve"}}, "default": "refer"},
	}, http.StatusCreated, nil)

	// Promote a population: two approve (score>=0.8), one refer, one missing id.
	type result struct {
		Index         int    `json:"index"`
		EntityID      string `json:"entity_id"`
		Status        string `json:"status"`
		Disposition   string `json:"disposition"`
		Granted       bool   `json:"granted"`
		PreApprovalID string `json:"preapproval_id"`
		Reason        string `json:"reason"`
	}
	var resp struct {
		Total    int      `json:"total"`
		Granted  int      `json:"granted"`
		Skipped  int      `json:"skipped"`
		Rejected int      `json:"rejected"`
		Results  []result `json:"results"`
	}
	dataset := []map[string]any{
		{"applicant_id": "a1", "score": 0.95},
		{"applicant_id": "a2", "score": 0.5},
		{"applicant_id": "a3", "score": 0.85},
		{"score": 0.99}, // no applicant_id -> rejected
	}
	if !testutil.Eventually(t, func() bool {
		resp.Granted, resp.Skipped, resp.Rejected = 0, 0, 0
		api.Request(t, http.MethodPost, "/v1/flows/bulk/sandbox/preapprove/batch", map[string]any{
			"dataset": dataset, "entity_type": "applicant", "entity_key": "applicant_id", "valid_days": 30,
		}, http.StatusOK, &resp)
		return resp.Granted == 2 // wait until the policy projection resolves
	}) {
		t.Fatalf("expected 2 grants once the policy resolves: %+v", resp)
	}
	if resp.Total != 4 || resp.Skipped != 1 || resp.Rejected != 1 {
		t.Fatalf("unexpected batch tally: %+v", resp)
	}

	// The approved entities are now honored instantly at decide — terms carry the score.
	var d struct {
		Status      string         `json:"status"`
		Disposition string         `json:"disposition"`
		Data        map[string]any `json:"data"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/bulk/sandbox/decide", map[string]any{
		"data": map[string]any{}, "entity_type": "applicant", "entity_id": "a1",
	}, http.StatusOK, &d)
	if d.Status != "completed" || d.Disposition != "approve" || d.Data["score"] != 0.95 {
		t.Fatalf("expected a1 honored from the batch grant: %+v", d)
	}
}

func TestMonitorsOverHTTP(t *testing.T) {
	api := startEngine(t)
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "watched", "name": "Watched"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{{"id": "in", "type": "input"}, {"id": "out", "type": "output"}},
			"edges": []map[string]any{{"from": "in", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	// Define a volume monitor: fire when more than 2 decisions have run.
	var def struct {
		MonitorID string `json:"monitor_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/monitors", map[string]any{
		"metric": "volume", "op": "gt", "threshold": 2, "description": "traffic",
	}, http.StatusCreated, &def)

	type status struct {
		Actual     float64 `json:"actual"`
		Computable bool    `json:"computable"`
		Firing     bool    `json:"firing"`
	}
	type mon struct {
		MonitorID string `json:"monitor_id"`
		Metric    string `json:"metric"`
		Status    status `json:"status"`
	}
	var listed struct {
		Monitors []mon `json:"monitors"`
	}

	// With no decisions yet, the rule is computable (volume 0) but not firing.
	api.Request(t, http.MethodGet, "/v1/flows/"+flow.FlowID+"/monitors", nil, http.StatusOK, &listed)
	if len(listed.Monitors) != 1 || listed.Monitors[0].Status.Firing {
		t.Fatalf("expected one non-firing monitor before traffic: %+v", listed.Monitors)
	}

	// Run three decisions; the volume monitor then fires (3 > 2).
	for range 3 {
		api.Request(t, http.MethodPost, "/v1/flows/watched/sandbox/decide", map[string]any{"data": map[string]any{}}, http.StatusOK, nil)
	}
	if !testutil.Eventually(t, func() bool {
		listed.Monitors = nil
		api.Request(t, http.MethodGet, "/v1/flows/"+flow.FlowID+"/monitors", nil, http.StatusOK, &listed)
		return len(listed.Monitors) == 1 && listed.Monitors[0].Status.Firing
	}) {
		t.Fatalf("volume monitor never fired: %+v", listed.Monitors)
	}
	if listed.Monitors[0].Status.Actual != 3 {
		t.Fatalf("expected actual volume 3: %+v", listed.Monitors[0].Status)
	}

	// Deleting it removes it from the list.
	api.Request(t, http.MethodDelete, "/v1/flows/"+flow.FlowID+"/monitors/"+def.MonitorID, nil, http.StatusOK, nil)
	if !testutil.Eventually(t, func() bool {
		listed.Monitors = nil
		api.Request(t, http.MethodGet, "/v1/flows/"+flow.FlowID+"/monitors", nil, http.StatusOK, &listed)
		return len(listed.Monitors) == 0
	}) {
		t.Fatalf("monitor not deleted: %+v", listed.Monitors)
	}
}

func TestMonitorCheckDeliversToWebhookOverHTTP(t *testing.T) {
	api := startEngine(t)

	// A webhook target that records the payload it receives.
	var mu sync.Mutex
	var received []map[string]any
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p map[string]any
		_ = json.Unmarshal(b, &p)
		mu.Lock()
		received = append(received, p)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()

	api.Request(t, http.MethodPost, "/v1/webhooks", map[string]any{"url": hook.URL, "note": "ops"}, http.StatusCreated, nil)

	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "alerted", "name": "Alerted"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{{"id": "in", "type": "input"}, {"id": "out", "type": "output"}},
			"edges": []map[string]any{{"from": "in", "to": "out"}},
		},
	}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/monitors", map[string]any{
		"metric": "volume", "op": "gt", "threshold": 0, "description": "any traffic",
	}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/alerted/sandbox/decide", map[string]any{"data": map[string]any{}}, http.StatusOK, nil)

	// Checking the flow fires the monitor and delivers it to the webhook.
	type delivery struct {
		OK     bool `json:"ok"`
		Status int  `json:"status"`
	}
	var checkResp struct {
		Fired      []map[string]any `json:"fired"`
		Deliveries []delivery       `json:"deliveries"`
	}
	if !testutil.Eventually(t, func() bool {
		checkResp.Fired, checkResp.Deliveries = nil, nil
		api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/monitors/check", nil, http.StatusOK, &checkResp)
		return len(checkResp.Fired) == 1 && len(checkResp.Deliveries) == 1 && checkResp.Deliveries[0].OK
	}) {
		t.Fatalf("monitor check never delivered: %+v", checkResp)
	}

	mu.Lock()
	gotPayload := len(received) > 0 && received[0]["flow_id"] == flow.FlowID
	mu.Unlock()
	if !gotPayload {
		t.Fatalf("webhook did not receive the firing payload: %+v", received)
	}

	// The delivery is recorded on the webhook's read model.
	type webhook struct {
		DeliveryCount int  `json:"delivery_count"`
		LastOK        bool `json:"last_ok"`
	}
	var listed struct {
		Webhooks []webhook `json:"webhooks"`
	}
	if !testutil.Eventually(t, func() bool {
		listed.Webhooks = nil
		api.Request(t, http.MethodGet, "/v1/webhooks", nil, http.StatusOK, &listed)
		return len(listed.Webhooks) == 1 && listed.Webhooks[0].DeliveryCount >= 1 && listed.Webhooks[0].LastOK
	}) {
		t.Fatalf("delivery not recorded on the webhook: %+v", listed.Webhooks)
	}
}

func TestPrivacyMaskingOverHTTP(t *testing.T) {
	api := startEngine(t)
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "pii", "name": "PII"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{
					{"target": "ssn", "expr": "ssn"}, {"target": "amount", "expr": "amount"},
				}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"ssn", "amount"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	// Classify "ssn" as sensitive.
	api.Request(t, http.MethodPut, "/v1/privacy", map[string]any{"fields": []string{"SSN"}}, http.StatusOK, nil)

	var dec struct {
		DecisionID string `json:"decision_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/pii/sandbox/decide",
		map[string]any{"data": map[string]any{"ssn": "123-45-6789", "amount": 100}}, http.StatusOK, &dec)

	// The decision detail masks ssn but leaves amount intact, in both input and output.
	var rec struct {
		Data   map[string]any `json:"data"`
		Output map[string]any `json:"output"`
		Status string         `json:"status"`
	}
	if !testutil.Eventually(t, func() bool {
		rec = struct {
			Data   map[string]any `json:"data"`
			Output map[string]any `json:"output"`
			Status string         `json:"status"`
		}{}
		api.Request(t, http.MethodGet, "/v1/decisions/"+dec.DecisionID, nil, http.StatusOK, &rec)
		return rec.Status == "completed"
	}) {
		t.Fatalf("decision never recorded: %+v", rec)
	}
	if rec.Data["ssn"] != "[redacted]" || rec.Data["amount"] != float64(100) {
		t.Fatalf("input masking wrong: %+v", rec.Data)
	}
	if rec.Output["ssn"] != "[redacted]" || rec.Output["amount"] != float64(100) {
		t.Fatalf("output masking wrong: %+v", rec.Output)
	}

	// The JSON export is masked too.
	_, body := rawGet(t, api, "/v1/decisions/"+dec.DecisionID+"/export?format=json")
	if !strings.Contains(body, "[redacted]") || strings.Contains(body, "123-45-6789") {
		t.Fatalf("export not masked: %s", body)
	}
}

func TestDistributionDriftOverHTTP(t *testing.T) {
	api := startEngine(t)
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "drifty", "name": "Drifty"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "score", "expr": "score"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"score"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)
	// Policy: score >= 0.5 approve, else refer.
	var pol struct {
		PolicyID string `json:"policy_id"`
	}
	api.Request(t, http.MethodPost, "/v1/policies", map[string]any{"name": "d", "flow_slug": "drifty"}, http.StatusCreated, &pol)
	api.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/versions", map[string]any{
		"spec": map[string]any{"rules": []map[string]any{{"when": "score >= 0.5", "disposition": "approve"}}, "default": "refer"},
	}, http.StatusCreated, nil)

	decide := func(score float64) {
		api.Request(t, http.MethodPost, "/v1/flows/drifty/sandbox/decide",
			map[string]any{"data": map[string]any{"score": score}}, http.StatusOK, nil)
	}
	// Baseline mix: one approve, one refer → 50/50.
	decide(0.9)
	decide(0.1)
	type metrics struct {
		ByDisposition map[string]int `json:"by_disposition"`
	}
	var m metrics
	if !testutil.Eventually(t, func() bool {
		m = metrics{}
		api.Request(t, http.MethodGet, "/v1/flows/"+flow.FlowID+"/metrics", nil, http.StatusOK, &m)
		return m.ByDisposition["approve"] == 1 && m.ByDisposition["refer"] == 1
	}) {
		t.Fatalf("baseline metrics never settled: %+v", m.ByDisposition)
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/baseline", nil, http.StatusCreated, nil)

	// Shift the mix hard toward approve: eight more approvals → 9 approve / 1 refer.
	for range 8 {
		decide(0.9)
	}
	type drift struct {
		HasBaseline bool    `json:"has_baseline"`
		MaxDrift    float64 `json:"max_drift"`
	}
	var d drift
	if !testutil.Eventually(t, func() bool {
		d = drift{}
		api.Request(t, http.MethodGet, "/v1/flows/"+flow.FlowID+"/drift", nil, http.StatusOK, &d)
		return d.HasBaseline && d.MaxDrift > 0.35 // approve 0.5 -> 0.9 ≈ 0.4
	}) {
		t.Fatalf("drift never registered the shift: %+v", d)
	}

	// A distribution_drift monitor fires on that shift.
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/monitors",
		map[string]any{"metric": "distribution_drift", "op": "gt", "threshold": 0.2}, http.StatusCreated, nil)
	var listed struct {
		Monitors []struct {
			Status struct {
				Firing bool `json:"firing"`
			} `json:"status"`
		} `json:"monitors"`
	}
	if !testutil.Eventually(t, func() bool {
		listed.Monitors = nil
		api.Request(t, http.MethodGet, "/v1/flows/"+flow.FlowID+"/monitors", nil, http.StatusOK, &listed)
		return len(listed.Monitors) == 1 && listed.Monitors[0].Status.Firing
	}) {
		t.Fatalf("distribution_drift monitor never fired: %+v", listed.Monitors)
	}
}

func TestPolicyBacktestOverHTTP(t *testing.T) {
	api := startEngine(t)
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "btscore", "name": "BTScore"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{"assignments": []map[string]any{{"target": "score", "expr": "score"}}}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"score"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	var pol struct {
		PolicyID string `json:"policy_id"`
	}
	api.Request(t, http.MethodPost, "/v1/policies", map[string]any{"name": "bt", "flow_slug": "btscore"}, http.StatusCreated, &pol)
	// Published v1: strict cutoff 0.85.
	api.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/versions", map[string]any{
		"spec": map[string]any{"rules": []map[string]any{{"when": "score >= 0.85", "disposition": "approve"}}, "default": "refer"},
	}, http.StatusCreated, nil)

	// Backtest a looser draft (cutoff 0.4) against the published v1; the 0.5 row flips.
	type dist struct{ Approve, Decline, Refer, Failed int }
	var rep struct {
		Summary struct {
			Total     int
			Evaluated dist
			Compare   *dist
			Flipped   int
		} `json:"summary"`
	}
	if !testutil.Eventually(t, func() bool {
		rep.Summary.Compare = nil
		api.Request(t, http.MethodPost, "/v1/policies/"+pol.PolicyID+"/backtest", map[string]any{
			"spec":            map[string]any{"rules": []map[string]any{{"when": "score >= 0.4", "disposition": "approve"}}, "default": "refer"},
			"compare_version": 1,
			"dataset":         []map[string]any{{"score": 0.9}, {"score": 0.5}},
		}, http.StatusOK, &rep)
		return rep.Summary.Total == 2 && rep.Summary.Evaluated.Approve == 2
	}) {
		t.Fatalf("policy backtest never resolved the flow+policy: %+v", rep.Summary)
	}
	if rep.Summary.Compare == nil || rep.Summary.Compare.Approve != 1 || rep.Summary.Flipped != 1 {
		t.Fatalf("unexpected backtest diff: %+v", rep.Summary)
	}
}

// TestDecideEnvironmentScopeEnforced proves a managed key scoped to one environment
// is rejected (403) on another, while it still passes the scope gate for its own.
func TestDecideEnvironmentScopeEnforced(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	svc := service.New(command.NewHandler(log), command.NewDecideHandler(log, st), preapproval.NewHandler(log), st)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "author"}
	api := testutil.StartAPIScoped(t, log, st, "sandbox-key", auth.Sandbox, id, svc.Routes,
		flows.Projector{}, history.Projector{})

	// A sandbox-scoped key may not decide against production.
	api.Request(t, http.MethodPost, "/v1/flows/x/production/decide",
		map[string]any{"data": map[string]any{}}, http.StatusForbidden, nil)
	// Against sandbox the scope gate passes — the failure is the unknown flow
	// (404 by the decide error taxonomy), not a 403 scope rejection.
	api.Request(t, http.MethodPost, "/v1/flows/x/sandbox/decide",
		map[string]any{"data": map[string]any{}}, http.StatusNotFound, nil)
}

// A key scoped to staging decides in staging and nowhere else.
func TestAStagingScopedKeyCallsOnlyStaging(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	svc := service.New(command.NewHandler(log), command.NewDecideHandler(log, st), preapproval.NewHandler(log), st)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "author"}
	api := testutil.StartAPIScoped(t, log, st, "staging-key", auth.Staging, id, svc.Routes,
		flows.Projector{}, history.Projector{})

	for _, environment := range []string{"sandbox", "production"} {
		api.Request(t, http.MethodPost, "/v1/flows/x/"+environment+"/decide",
			map[string]any{"data": map[string]any{}}, http.StatusForbidden, nil)
	}
	// In staging the scope gate passes: the refusal is the unknown flow.
	api.Request(t, http.MethodPost, "/v1/flows/x/staging/decide",
		map[string]any{"data": map[string]any{}}, http.StatusNotFound, nil)
}

// TestWriteEnvironmentScopeEnforced proves the change-control write paths (deploy,
// rollback, schedule, promote, deployment-request) honor the caller's environment
// scope, not just the per-flow grant + role. A sandbox-scoped admin key cannot push
// a version live to production through any of them, but may act on sandbox.
func TestWriteEnvironmentScopeEnforced(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	svc := service.New(command.NewHandler(log), command.NewDecideHandler(log, st), preapproval.NewHandler(log), st)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "author"}
	api := testutil.StartAPIScoped(t, log, st, "sandbox-key", auth.Sandbox, id, svc.Routes,
		flows.Projector{}, history.Projector{})

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "scoped", "name": "Scoped"}, http.StatusCreated, &created)
	publish := func() {
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
			"graph": map[string]any{
				"nodes": []map[string]any{
					{"id": "in", "type": "input"},
					{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"x"}}},
				},
				"edges": []map[string]any{{"from": "in", "to": "out"}},
			},
		}, http.StatusCreated, nil)
	}
	publish()
	publish()

	fid := created.FlowID
	// Every write targeting production is a 403 (scope), regardless of admin role.
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/deployments",
		map[string]any{"environment": "production", "version": 1}, http.StatusForbidden, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/deployments/rollback",
		map[string]any{"environment": "production"}, http.StatusForbidden, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/deployments/schedule",
		map[string]any{"environment": "production", "version": 1, "at": "2999-01-01T00:00:00Z"}, http.StatusForbidden, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/deployment-requests",
		map[string]any{"environment": "production", "version": 1}, http.StatusForbidden, nil)
	// Promote requires BOTH endpoints in scope: sandbox->production is blocked
	// (target out of scope) and production->sandbox is blocked (source out of scope).
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/promote",
		map[string]any{"from": "sandbox", "to": "production"}, http.StatusForbidden, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/promote",
		map[string]any{"from": "production", "to": "sandbox"}, http.StatusForbidden, nil)

	// The same writes against sandbox pass the scope gate and succeed.
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/deployments/schedule",
		map[string]any{"environment": "sandbox", "version": 1, "at": "2999-01-01T00:00:00Z"}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+fid+"/deployment-requests",
		map[string]any{"environment": "sandbox", "version": 2}, http.StatusCreated, nil)
}

// TestApproveRejectEnvironmentScopeEnforced proves the checker side of
// maker-checker carries the environment scope too: approving (or rejecting) a
// production deployment request is the write that makes production live, so a
// sandbox-scoped key must be refused even with an admin role and four-eyes met.
func TestApproveRejectEnvironmentScopeEnforced(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "scoped", "name": "Scoped"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("v1")}, http.StatusCreated, nil)
	var req struct {
		RequestID string `json:"request_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployment-requests",
		map[string]any{"environment": "production", "version": 1}, http.StatusCreated, &req)

	// A different actor (four-eyes satisfied) whose key is sandbox-scoped: 403.
	sandboxed := api.AddKey("sandbox-checker", auth.APIKey{
		ID: "sbx", Identity: identity.Identity{Org: api.Identity.Org, Workspace: api.Identity.Workspace, Actor: "checker"},
		Scope: auth.Sandbox, Role: auth.RoleAdmin,
	})
	sandboxed.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployment-requests/"+req.RequestID+"/approve",
		map[string]any{}, http.StatusForbidden, nil)
	sandboxed.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployment-requests/"+req.RequestID+"/reject",
		map[string]any{}, http.StatusForbidden, nil)

	// The same actor with an unrestricted key approves fine — only scope blocked it.
	checker := api.AddKey("all-checker", auth.APIKey{
		ID: "chk", Identity: identity.Identity{Org: api.Identity.Org, Workspace: api.Identity.Workspace, Actor: "checker"},
		Scope: auth.ScopeAll, Role: auth.RoleAdmin,
	})
	checker.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployment-requests/"+req.RequestID+"/approve",
		map[string]any{}, http.StatusOK, nil)
}

// TestResumeEnvironmentScopeEnforced proves resuming a suspended decision is
// gated by the caller's environment scope: it completes a real decision in the
// decision's environment, exactly like the decide path.
func TestResumeEnvironmentScopeEnforced(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "htask", "name": "HumanTask"}, http.StatusCreated, &created)
	graph := map[string]any{
		"nodes": []map[string]any{
			{"id": "in", "type": "input"},
			{"id": "review", "type": "manual_review", "config": map[string]any{
				"company_name": "'Acme'", "case_type": "'aml'", "suspend": true,
			}},
			{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"decision"}}},
		},
		"edges": []map[string]any{{"from": "in", "to": "review"}, {"from": "review", "to": "out"}},
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": graph}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "staging", "version": 1}, http.StatusCreated, nil)

	var dec struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
		Seq        uint64 `json:"seq"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodPost, "/v1/flows/htask/staging/decide",
			map[string]any{"data": map[string]any{}}, http.StatusOK, &dec)
		return dec.Status == "suspended"
	}) {
		t.Fatalf("decide never suspended: %+v", dec)
	}
	if dec.Seq == 0 {
		t.Fatal("suspended decide response has no final event sequence")
	}

	// A sandbox-scoped reviewer cannot complete a staging decision.
	sandboxed := api.AddKey("sandbox-reviewer", auth.APIKey{
		ID: "sbx", Identity: identity.Identity{Org: api.Identity.Org, Workspace: api.Identity.Workspace, Actor: "reviewer"},
		Scope: auth.Sandbox, Role: auth.RoleAdmin,
	})
	if !testutil.Eventually(t, func() bool {
		return sandboxed.RequestStatus(t, http.MethodPost, "/v1/decisions/"+dec.DecisionID+"/resume",
			map[string]any{"outcome": map[string]any{"decision": "approve"}}, nil) == http.StatusForbidden
	}) {
		t.Fatal("sandbox-scoped resume of a staging decision must be 403")
	}
	// The unrestricted key resumes fine.
	var resumed struct {
		Seq uint64 `json:"seq"`
	}
	api.Request(t, http.MethodPost, "/v1/decisions/"+dec.DecisionID+"/resume",
		map[string]any{"outcome": map[string]any{"decision": "approve"}}, http.StatusOK, &resumed)
	if resumed.Seq <= dec.Seq {
		t.Fatalf("resume final seq = %d, want later than suspension seq %d", resumed.Seq, dec.Seq)
	}
}

// TestFlowOpenAPIEndpoint proves the per-flow generated contract carries the flow's
// decide endpoints and embeds its published input schema.
func TestFlowOpenAPIEndpoint(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "scoring", "name": "Scoring"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"fico"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "out"}},
		},
		"input_schema": map[string]any{
			"type": "object", "required": []string{"fico"},
			"properties": map[string]any{"fico": map[string]any{"type": "integer"}},
		},
	}, http.StatusCreated, nil)

	var doc map[string]any
	api.Request(t, http.MethodGet, "/v1/flows/scoring/openapi.json", nil, http.StatusOK, &doc)
	if doc["openapi"] != "3.1.0" {
		t.Fatalf("openapi version = %v, want 3.1.0", doc["openapi"])
	}
	paths, _ := doc["paths"].(map[string]any)
	if _, ok := paths["/v1/flows/scoring/{env}/decide"]; !ok {
		t.Fatalf("generated contract missing the flow's decide path; got %v", paths)
	}
	// The published input schema must be embedded as the request data schema.
	raw, _ := json.Marshal(doc)
	if !strings.Contains(string(raw), `"fico"`) {
		t.Fatalf("input schema not embedded in the per-flow contract:\n%s", raw)
	}
}

// TestFlowSLOOverHTTP drives the SLO surface end to end: with no objectives
// configured GET returns a null SLO and no attainment; once set, GET reports the
// objectives and live attainment computed from the flow's decisions.
func TestFlowSLOOverHTTP(t *testing.T) {
	api := startEngine(t)

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "sloflow", "name": "SLO"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "a", "type": "assignment", "config": map[string]any{
					"assignments": []map[string]any{{"target": "ok", "expr": "true"}},
				}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"ok"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	// No SLO configured yet: null objectives, no attainment block.
	var none struct {
		SLO        *map[string]any `json:"slo"`
		Attainment *map[string]any `json:"attainment"`
	}
	if !testutil.Eventually(t, func() bool {
		var res struct {
			Status string `json:"status"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/sloflow/sandbox/decide",
			map[string]any{"data": map[string]any{}}, http.StatusOK, &res)
		return res.Status == "completed"
	}) {
		t.Fatal("flow never decided")
	}
	api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/slo", nil, http.StatusOK, &none)
	if none.SLO != nil || none.Attainment != nil {
		t.Fatalf("expected no SLO/attainment, got %+v / %+v", none.SLO, none.Attainment)
	}

	// Set objectives and read them back with live attainment.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/slo",
		map[string]any{"success_target": 0.95, "latency_target_ms": 5000}, http.StatusOK, nil)

	var got struct {
		SLO struct {
			SuccessTarget   float64 `json:"success_target"`
			LatencyTargetMS int64   `json:"latency_target_ms"`
		} `json:"slo"`
		Attainment struct {
			Decisions   int     `json:"decisions"`
			SuccessRate float64 `json:"success_rate"`
			SuccessMet  bool    `json:"success_met"`
			LatencyMet  bool    `json:"latency_met"`
		} `json:"attainment"`
	}
	// The metrics projection is async; poll until the completed decision is counted.
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/slo", nil, http.StatusOK, &got)
		return got.Attainment.Decisions >= 1
	}) {
		t.Fatalf("attainment never reflected the decision: %+v", got)
	}
	if got.SLO.SuccessTarget != 0.95 || got.SLO.LatencyTargetMS != 5000 {
		t.Fatalf("slo round-trip = %+v", got.SLO)
	}
	if got.Attainment.SuccessRate != 1 || !got.Attainment.SuccessMet || !got.Attainment.LatencyMet {
		t.Fatalf("a single clean decision should meet both objectives: %+v", got.Attainment)
	}

	// An out-of-range success target is rejected.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/slo",
		map[string]any{"success_target": 1.5}, http.StatusBadRequest, nil)

	// A rolling window round-trips and its attainment reports the window it covers.
	// Today's clean decision falls in a 7-day window, so the window still meets target.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/slo",
		map[string]any{"success_target": 0.95, "window_days": 7}, http.StatusOK, nil)
	var windowed struct {
		SLO struct {
			WindowDays int `json:"window_days"`
		} `json:"slo"`
		Attainment struct {
			WindowDays int  `json:"window_days"`
			Decisions  int  `json:"decisions"`
			SuccessMet bool `json:"success_met"`
		} `json:"attainment"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/slo", nil, http.StatusOK, &windowed)
		return windowed.Attainment.Decisions >= 1
	}) {
		t.Fatalf("windowed attainment never reflected the decision: %+v", windowed)
	}
	if windowed.SLO.WindowDays != 7 || windowed.Attainment.WindowDays != 7 {
		t.Fatalf("window_days should round-trip and be reported: %+v", windowed)
	}
	if !windowed.Attainment.SuccessMet {
		t.Fatalf("today's clean decision should meet the 7-day window: %+v", windowed.Attainment)
	}

	// An out-of-range window is rejected at publish.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/slo",
		map[string]any{"success_target": 0.95, "window_days": 100000}, http.StatusBadRequest, nil)
}

// liveVersionOf reads the version currently live in an environment.
func liveVersionOf(t *testing.T, api *testutil.API, flowID, env string) int {
	t.Helper()
	var fv struct {
		Deployments map[string]struct {
			Version int `json:"version"`
		} `json:"deployments"`
	}
	api.Request(t, http.MethodGet, "/v1/flows/"+flowID, nil, http.StatusOK, &fv)
	return fv.Deployments[env].Version
}

// TestRollbackOverHTTP deploys two versions then rolls back to the prior one.
func TestRollbackOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "rb", "name": "Rollback"}, http.StatusCreated, &created)
	publish := func(field string) {
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
			"graph": map[string]any{
				"nodes": []map[string]any{
					{"id": "in", "type": "input"},
					{"id": "a", "type": "assignment", "config": map[string]any{
						"assignments": []map[string]any{{"target": field, "expr": "1"}},
					}},
					{"id": "out", "type": "output", "config": map[string]any{"fields": []string{field}}},
				},
				"edges": []map[string]any{{"from": "in", "to": "a"}, {"from": "a", "to": "out"}},
			},
		}, http.StatusCreated, nil)
	}
	publish("v1") // version 1
	publish("v2") // version 2 (distinct content → distinct etag)

	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments", map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments", map[string]any{"environment": "sandbox", "version": 2}, http.StatusCreated, nil)
	if !testutil.Eventually(t, func() bool { return liveVersionOf(t, api, created.FlowID, "sandbox") == 2 }) {
		t.Fatal("v2 never went live")
	}

	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments/rollback", map[string]any{"environment": "sandbox"}, http.StatusOK, nil)
	if !testutil.Eventually(t, func() bool { return liveVersionOf(t, api, created.FlowID, "sandbox") == 1 }) {
		t.Fatalf("rollback did not revert to v1 (got %d)", liveVersionOf(t, api, created.FlowID, "sandbox"))
	}

	// A fresh flow with no deploy history can't roll back.
	var none struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "nohist", "name": "No History"}, http.StatusCreated, &none)
	api.Request(t, http.MethodPost, "/v1/flows/"+none.FlowID+"/deployments/rollback", map[string]any{"environment": "sandbox"}, http.StatusBadRequest, nil)
}

// TestScheduleDeployOverHTTP drives the scheduled-deploy API surface (schedule,
// list, cancel); activation/revert timing is covered by the scheduler unit test.
func TestScheduleDeployOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "sched", "name": "Scheduled"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{"graph": flowtest.LinearGraph()}, http.StatusCreated, nil)

	var sched struct {
		ScheduleID string `json:"schedule_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments/schedule", map[string]any{
		"environment": "sandbox", "version": 1,
		"at":    "2030-01-01T00:00:00Z",
		"until": "2030-01-02T00:00:00Z",
	}, http.StatusCreated, &sched)
	if sched.ScheduleID == "" {
		t.Fatal("no schedule id returned")
	}
	// Scheduling an unpublished version is a bad request.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments/schedule", map[string]any{
		"environment": "sandbox", "version": 99, "at": "2030-01-01T00:00:00Z",
	}, http.StatusBadRequest, nil)
	// Production cannot use the direct schedule path: it must enter the same
	// maker-checker queue as an immediate production deployment.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments/schedule", map[string]any{
		"environment": "production", "version": 1, "at": "2030-01-01T00:00:00Z",
	}, http.StatusBadRequest, nil)

	var list struct {
		Schedules []struct {
			ScheduleID string `json:"schedule_id"`
			Status     string `json:"status"`
		} `json:"schedules"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/deployments/schedules", nil, http.StatusOK, &list)
		return len(list.Schedules) == 1 && list.Schedules[0].Status == "pending"
	}) {
		t.Fatalf("schedule never listed as pending: %+v", list.Schedules)
	}

	api.Request(t, http.MethodDelete, "/v1/flows/"+created.FlowID+"/deployments/schedules/"+sched.ScheduleID, nil, http.StatusOK, nil)
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/deployments/schedules", nil, http.StatusOK, &list)
		return len(list.Schedules) == 1 && list.Schedules[0].Status == "canceled"
	}) {
		t.Fatalf("schedule not canceled: %+v", list.Schedules)
	}
}

func TestScheduledProductionDeploymentOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{
		"slug": "scheduled-production", "name": "Scheduled production",
	}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.LinearGraph()}, http.StatusCreated, nil)

	var req struct {
		RequestID string `json:"request_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployment-requests", map[string]any{
		"environment": "production", "version": 1,
		"at": "2030-01-01T00:00:00Z", "until": "2030-01-02T00:00:00Z",
	}, http.StatusCreated, &req)
	if req.RequestID == "" {
		t.Fatal("scheduled production request returned no id")
	}

	checker := api.AddKey("scheduled-checker", auth.APIKey{
		ID: "scheduled-checker",
		Identity: identity.Identity{
			Org: api.Identity.Org, Workspace: api.Identity.Workspace, Actor: "scheduled-checker",
		},
		Scope: auth.ScopeAll, Role: auth.RoleAdmin,
	})
	checker.Request(t, http.MethodPost,
		"/v1/flows/"+created.FlowID+"/deployment-requests/"+req.RequestID+"/approve",
		map[string]any{"reason": "approved maintenance window"}, http.StatusOK, nil)

	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		if len(fv.DeploymentRequests) != 1 {
			return false
		}
		r := fv.DeploymentRequests[0]
		_, deployedEarly := fv.Deployments["production"]
		return !deployedEarly && r.Status == flows.RequestApproved && r.ScheduleID != "" &&
			r.At != nil && r.Until != nil
	}) {
		t.Fatal("approved production window was not retained as a future schedule request")
	}

	if !testutil.Eventually(t, func() bool {
		var list struct {
			Schedules []schedule.View `json:"schedules"`
		}
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/deployments/schedules",
			nil, http.StatusOK, &list)
		return len(list.Schedules) == 1 && list.Schedules[0].Status == schedule.StatusPending &&
			list.Schedules[0].Environment == "production"
	}) {
		t.Fatal("approved production schedule was not listed")
	}
}

// TestFlowDescriptionOverHTTP covers the flow-details surface: create carries an
// optional description into the read model, and PATCH /v1/flows/{id} updates
// name/description with partial-update semantics.
func TestFlowDescriptionOverHTTP(t *testing.T) {
	api := startEngine(t)

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{
		"slug": "descd", "name": "Described", "description": "Screens wires for AML risk.",
	}, http.StatusCreated, &created)

	type flowView struct {
		FlowID      string `json:"flow_id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	var got flowView
	if !testutil.Eventually(t, func() bool {
		if api.RequestStatus(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, &got) != http.StatusOK {
			return false
		}
		return got.Description == "Screens wires for AML risk."
	}) {
		t.Fatalf("created description never projected: %+v", got)
	}

	// PATCH the description only: the name must survive.
	var upd struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	api.Request(t, http.MethodPatch, "/v1/flows/"+created.FlowID,
		map[string]any{"description": "Screens wires for AML risk, with structuring heuristics."}, http.StatusOK, &upd)
	if upd.Name != "Described" || upd.Description != "Screens wires for AML risk, with structuring heuristics." {
		t.Fatalf("patch resolved to %+v", upd)
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &got)
		return got.Description == "Screens wires for AML risk, with structuring heuristics." && got.Name == "Described"
	}) {
		t.Fatalf("patched description never projected: %+v", got)
	}

	// PATCH the name too, and check the list surface carries both fields.
	api.Request(t, http.MethodPatch, "/v1/flows/"+created.FlowID,
		map[string]any{"name": "Described v2"}, http.StatusOK, nil)
	var list struct {
		Flows []flowView `json:"flows"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodGet, "/v1/flows", nil, http.StatusOK, &list)
		for _, f := range list.Flows {
			if f.FlowID == created.FlowID {
				return f.Name == "Described v2" && f.Description == "Screens wires for AML risk, with structuring heuristics."
			}
		}
		return false
	}) {
		t.Fatalf("renamed flow never listed: %+v", list.Flows)
	}

	// An empty patch and an unknown flow are loud 400s.
	api.Request(t, http.MethodPatch, "/v1/flows/"+created.FlowID, map[string]any{}, http.StatusBadRequest, nil)
	api.Request(t, http.MethodPatch, "/v1/flows/nope", map[string]any{"name": "X"}, http.StatusBadRequest, nil)
}

// TestDecideErrorTaxonomy proves the decide endpoint maps cause to status: an
// unknown flow is 404, an invalid environment is 400 (not all-400 as before).
func TestDecideErrorTaxonomy(t *testing.T) {
	api := startEngine(t)
	api.Request(t, http.MethodPost, "/v1/flows/nope/sandbox/decide",
		map[string]any{"data": map[string]any{}}, http.StatusNotFound, nil)
	api.Request(t, http.MethodPost, "/v1/flows/nope/banana/decide",
		map[string]any{"data": map[string]any{}}, http.StatusBadRequest, nil)
}

func startEngine(t *testing.T, opts ...command.DecideOption) *testutil.API {
	t.Helper()
	log, st := testutil.NewLogStore(t)
	paCmd := preapproval.NewHandler(log)
	// Always wire the model provider (+ its registry projector below) so Predict nodes
	// resolve; a flow without a Predict node is unaffected.
	opts = append([]command.DecideOption{command.WithModels(models.Provider{Store: st})}, opts...)
	svc := service.New(command.NewHandler(log), command.NewDecideHandler(log, st, opts...), paCmd, st)
	pol := policy.New(policy.NewHandler(log), st)
	pa := preapproval.New(paCmd, st)
	hooks := notify.New(notify.NewHandler(log), notify.NewDispatcher(log, st, http.DefaultClient), st)
	// Tests deliver to httptest (loopback), so use a plain client (no egress guard).
	mon := monitor.New(monitor.NewHandler(log), st, notify.NewNotifier(log, st, http.DefaultClient))
	priv := privacy.New(privacy.NewHandler(log), st)
	asserts := assertions.New(assertions.NewHandler(log), st)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "author"}
	routes := func(mux *http.ServeMux) {
		svc.Routes(mux)
		pol.Routes(mux)
		pa.Routes(mux)
		hooks.Routes(mux)
		mon.Routes(mux)
		priv.Routes(mux)
		asserts.Routes(mux)
	}
	return testutil.StartAPI(t, log, st, "test-key", id, routes,
		flows.Projector{}, history.Projector{}, analytics.Projector{}, policy.Projector{}, preapproval.Projector{}, monitor.Projector{}, notify.Projector{}, privacy.Projector{}, assertions.Projector{}, shadow.Projector{}, schedule.Projector{}, models.Projector{}, models.DriftProjector{})
}

// stubFeatures is a fixed feature source for the decide HTTP test.
type stubFeatures map[string]float64

func (s stubFeatures) Features(_ context.Context, _ identity.Identity, _ entity.Ref) (map[string]float64, error) {
	return s, nil
}

func TestDecideValidatesInputSchema(t *testing.T) {
	api := startEngine(t)

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "scored", "name": "Scored"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": flowtest.LinearGraph(),
		"input_schema": map[string]any{
			"type":       "object",
			"required":   []string{"customer"},
			"properties": map[string]any{"customer": map[string]any{"type": "string"}},
		},
	}, http.StatusCreated, nil)

	// Valid input runs once the version is visible.
	if !testutil.Eventually(t, func() bool {
		var res struct {
			Status string `json:"status"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/scored/sandbox/decide",
			map[string]any{"data": map[string]any{"customer": "acme"}}, http.StatusOK, &res)
		return res.Status == "completed"
	}) {
		t.Fatal("valid input never decided")
	}

	// Missing the required field is a bad request (not a recorded decision).
	api.Request(t, http.MethodPost, "/v1/flows/scored/sandbox/decide",
		map[string]any{"data": map[string]any{}}, http.StatusBadRequest, nil)
	// Wrong type is also rejected.
	api.Request(t, http.MethodPost, "/v1/flows/scored/sandbox/decide",
		map[string]any{"data": map[string]any{"customer": 42}}, http.StatusBadRequest, nil)
}

func TestDecideWithEntityFeaturesOverHTTP(t *testing.T) {
	api := startEngine(t, command.WithFeatures(stubFeatures{"txn_count_24h": 5}))

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "risk", "name": "Risk"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.FeatureGraph()}, http.StatusCreated, nil)

	// The flow registry read model is eventually consistent; retry the decide
	// until the published version is visible, then assert the feature drove it.
	if !testutil.Eventually(t, func() bool {
		var res struct {
			Status string         `json:"status"`
			Data   map[string]any `json:"data"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/risk/sandbox/decide",
			map[string]any{"entity_type": "customer", "entity_id": "c1"}, http.StatusOK, &res)
		return res.Status == "completed" && res.Data["tier"] == "high"
	}) {
		t.Fatal("decide never reflected the injected feature (tier=high)")
	}
}

// stubConnector is a fixed connector source for the decide HTTP test.
type stubConnector map[string]string

func (s stubConnector) Fetch(_ context.Context, _ identity.Identity, connector string, _ json.RawMessage) (json.RawMessage, error) {
	r, ok := s[connector]
	if !ok {
		return nil, fmt.Errorf("no stub for connector %q", connector)
	}
	return json.RawMessage(r), nil
}

func (stubConnector) EffectDelivery(context.Context, identity.Identity, string) (effect.Delivery, error) {
	return effect.ReplaySafe, nil
}

func TestDecideWithConnectorOverHTTP(t *testing.T) {
	api := startEngine(t, command.WithConnectors(stubConnector{"bureau": `{"score":80}`}))

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "screen", "name": "Screen"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConnectGraph()}, http.StatusCreated, nil)

	if !testutil.Eventually(t, func() bool {
		var res struct {
			Status string         `json:"status"`
			Data   map[string]any `json:"data"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/screen/sandbox/decide", map[string]any{}, http.StatusOK, &res)
		return res.Status == "completed" && res.Data["tier"] == "high"
	}) {
		t.Fatal("decide never reflected the connector response (tier=high)")
	}
}

// stubAgent is a fixed agent source for the decide HTTP test.
type stubAgent string

func (s stubAgent) RunAgent(_ context.Context, _ identity.Identity, _, _ string, _ int) (json.RawMessage, error) {
	return json.RawMessage(s), nil
}

func (stubAgent) EffectDelivery(context.Context, identity.Identity, string) (effect.Delivery, error) {
	return effect.ReplaySafe, nil
}

func TestDecideWithAINodeOverHTTP(t *testing.T) {
	api := startEngine(t, command.WithAgents(stubAgent(`{"score":80}`)))

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]any{"slug": "assess", "name": "Assess"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.AIGraph()}, http.StatusCreated, nil)

	if !testutil.Eventually(t, func() bool {
		var res struct {
			Status string         `json:"status"`
			Data   map[string]any `json:"data"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/assess/sandbox/decide", map[string]any{}, http.StatusOK, &res)
		return res.Status == "completed" && res.Data["tier"] == "high"
	}) {
		t.Fatal("decide never reflected the AI node output (tier=high)")
	}
}

func TestEngineAPIEndToEnd(t *testing.T) {
	api := startEngine(t)

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "onboarding", "name": "Onboarding"}, http.StatusCreated, &created)
	if created.FlowID == "" {
		t.Fatal("create did not return a flow id")
	}

	var published struct {
		Version int    `json:"version"`
		Etag    string `json:"etag"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.LinearGraph()}, http.StatusCreated, &published)
	if published.Version != 1 || published.Etag == "" {
		t.Fatalf("publish returned %+v", published)
	}

	// Read model is async; poll the GET endpoint until the version appears.
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		return fv.Latest == 1 && len(fv.Versions) == 1 && fv.Slug == "onboarding"
	}) {
		t.Fatal("GET flow never reflected the published version")
	}

	var list struct {
		Flows []flows.FlowView `json:"flows"`
	}
	api.Request(t, http.MethodGet, "/v1/flows", nil, http.StatusOK, &list)
	if len(list.Flows) != 1 {
		t.Fatalf("list returned %d flows, want 1", len(list.Flows))
	}
}

func TestEngineAPIValidationErrors(t *testing.T) {
	api := startEngine(t)

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "dup", "name": "A"}, http.StatusCreated, &created)

	// Duplicate slug -> 400.
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "dup", "name": "B"}, http.StatusBadRequest, nil)

	// Invalid (cyclic) graph -> 400.
	cyclic := flowtest.LinearGraph()
	cyclic.Edges = append(cyclic.Edges, events.Edge{From: "out", To: "r"})
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": cyclic}, http.StatusBadRequest, nil)

	// Publishing to an unknown flow -> 400.
	api.Request(t, http.MethodPost, "/v1/flows/ghost/versions",
		map[string]any{"graph": flowtest.LinearGraph()}, http.StatusBadRequest, nil)

	// Unknown flow GET -> 404.
	api.Request(t, http.MethodGet, "/v1/flows/ghost", nil, http.StatusNotFound, nil)
}

func TestDecideAPIEndToEnd(t *testing.T) {
	api := startEngine(t)

	// Publish an executable flow over HTTP.
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "scoring", "name": "Scoring"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.DecisionGraph()}, http.StatusCreated, nil)

	// decide reads the (async) flow registry projection; wait for it to catch up
	// via the GET endpoint (which is always 200) before deciding.
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		return fv.Latest == 1
	}) {
		t.Fatal("flow registry projection never caught up")
	}

	var decision struct {
		DecisionID string         `json:"decision_id"`
		Status     string         `json:"status"`
		Data       map[string]any `json:"data"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/scoring/sandbox/decide",
		map[string]any{"data": map[string]any{"fico": 680, "bonus": 40}}, http.StatusOK, &decision)
	if decision.Status != "completed" || decision.Data["decision"] != "APPROVE" {
		t.Fatalf("decide result: %+v", decision)
	}

	// The decision shows up in history with its full node trace.
	if !testutil.Eventually(t, func() bool {
		var rec history.Record
		api.Request(t, http.MethodGet, "/v1/decisions/"+decision.DecisionID, nil, http.StatusOK, &rec)
		return rec.Status == "completed" && len(rec.TimeOrdered) == 5
	}) {
		t.Fatal("decision history never reflected the run")
	}
	var list struct {
		Decisions []history.Record `json:"decisions"`
	}
	api.Request(t, http.MethodGet, "/v1/decisions", nil, http.StatusOK, &list)
	if len(list.Decisions) == 0 {
		t.Fatal("decision list is empty")
	}

	// The decision is counted in the analytics metrics (async projection).
	if !testutil.Eventually(t, func() bool {
		var m analytics.FlowMetrics
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/metrics", nil, http.StatusOK, &m)
		return m.Total >= 1 && m.Completed >= 1 && m.ByVariant["champion"].Completed >= 1
	}) {
		t.Fatal("metrics never reflected the decision")
	}

	// Invalid environment -> 400 (sandbox/staging/production are the valid ones).
	api.Request(t, http.MethodPost, "/v1/flows/scoring/qa/decide",
		map[string]any{"data": map[string]any{}}, http.StatusBadRequest, nil)
}

func TestDeployAPIPinsVersion(t *testing.T) {
	api := startEngine(t)

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "router", "name": "Router"}, http.StatusCreated, &created)
	// Publish v1 and v2 (each outputs a marker).
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("v1")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("v2")}, http.StatusCreated, nil)

	// Pin sandbox to v1 (a direct deploy, allowed for non-production environments).
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		dep, ok := fv.Deployments["sandbox"]
		return ok && dep.Version == 1
	}) {
		t.Fatal("deployment never reached the registry projection")
	}

	// Decide sandbox -> the pinned v1, not the latest v2.
	var decision struct {
		Status string         `json:"status"`
		Data   map[string]any `json:"data"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/router/sandbox/decide",
		map[string]any{"data": map[string]any{}}, http.StatusOK, &decision)
	if decision.Status != "completed" || decision.Data["decision"] != "v1" {
		t.Fatalf("pinned decide: %+v", decision)
	}

	// Deploying an unpublished version is rejected.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 9}, http.StatusBadRequest, nil)
}

func TestPromoteOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "promo", "name": "Promo"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("v1")}, http.StatusCreated, nil)

	// Pin sandbox to v1.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		return fv.Deployments["sandbox"].Version == 1
	}) {
		t.Fatal("sandbox deploy never landed")
	}

	// Promote sandbox -> staging: a non-production target deploys directly.
	var promo struct {
		Promoted bool `json:"promoted"`
		Version  int  `json:"version"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging"}, http.StatusCreated, &promo)
	if !promo.Promoted || promo.Version != 1 {
		t.Fatalf("staging promote should deploy directly: %+v", promo)
	}
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		return fv.Deployments["staging"].Version == 1
	}) {
		t.Fatal("staging deployment never landed")
	}

	// Promote staging -> production: opens a maker-checker request, not a direct deploy.
	var prod struct {
		Promoted  bool   `json:"promoted"`
		Pending   bool   `json:"pending"`
		RequestID string `json:"request_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "staging", "to": "production"}, http.StatusCreated, &prod)
	if prod.Promoted || !prod.Pending || prod.RequestID == "" {
		t.Fatalf("production promote should open a pending request: %+v", prod)
	}
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		// Production is not deployed yet (awaits a second approver); the request is pending.
		_, deployed := fv.Deployments["production"]
		return !deployed && len(fv.DeploymentRequests) == 1 && fv.DeploymentRequests[0].Status == "pending"
	}) {
		t.Fatal("production promote did not open a pending request")
	}

	// Promoting from an env with nothing deployed is rejected.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "production", "to": "sandbox"}, http.StatusBadRequest, nil)
}

func TestAssertionsAndPromoteGateOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "asserted", "name": "Asserted"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("approve")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)

	// Define two cases: one matches the constant output, one does not.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/assertions", map[string]any{
		"cases": []map[string]any{
			{"name": "ok", "input": map[string]any{}, "expect": map[string]any{"decision": "approve"}},
			{"name": "bad", "input": map[string]any{}, "expect": map[string]any{"decision": "decline"}},
		},
	}, http.StatusOK, nil)

	type runReport struct {
		Total, Passed, Failed int
	}
	var rep runReport
	if !testutil.Eventually(t, func() bool {
		rep = runReport{}
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/assertions/run", nil, http.StatusOK, &rep)
		return rep.Total == 2
	}) {
		t.Fatalf("assertions never ran against the published version: %+v", rep)
	}
	if rep.Passed != 1 || rep.Failed != 1 {
		t.Fatalf("expected 1 pass / 1 fail: %+v", rep)
	}

	// A failing assertion blocks promotion (409); force overrides.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging"}, http.StatusConflict, nil)

	// Fix the cases so all pass; wait for the projection, then the gate lets it through.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/assertions", map[string]any{
		"cases": []map[string]any{
			{"name": "ok", "input": map[string]any{}, "expect": map[string]any{"decision": "approve"}},
		},
	}, http.StatusOK, nil)
	if !testutil.Eventually(t, func() bool {
		rep = runReport{}
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/assertions/run", nil, http.StatusOK, &rep)
		return rep.Total == 1 && rep.Failed == 0
	}) {
		t.Fatalf("assertions never went green: %+v", rep)
	}
	var promo struct {
		Promoted bool `json:"promoted"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging"}, http.StatusCreated, &promo)
	if !promo.Promoted {
		t.Fatalf("promote should succeed once assertions pass: %+v", promo)
	}
}

// TestProductionPromotionIsProposableWhileUnhealthy: promoting a fix to production
// must not be blocked by the state the fix addresses. Raising a deployment request —
// via /promote or directly — never runs the health gate (a firing monitor on the
// live version is exactly what a fix targets), so the request is always accepted and
// production is governed by the four-eyes approval, not an automated propose-time
// gate.
func TestProductionPromotionIsProposableWhileUnhealthy(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "gates", "name": "Gates"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("approve")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "staging", "version": 1}, http.StatusCreated, nil)

	// A monitor fires on the live flow.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/monitors",
		map[string]any{"metric": "volume", "op": "gt", "threshold": 0}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/gates/staging/decide",
		map[string]any{"data": map[string]any{}}, http.StatusOK, nil)

	// Both routes to a production request still succeed while the monitor fires.
	var direct struct {
		RequestID string `json:"request_id"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployment-requests",
			map[string]any{"environment": "production", "version": 1}, http.StatusCreated, &direct)
		return direct.RequestID != ""
	}) {
		t.Fatal("a direct production request must be proposable while a monitor fires")
	}
	var promo struct {
		Pending   bool   `json:"pending"`
		RequestID string `json:"request_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "staging", "to": "production"}, http.StatusCreated, &promo)
	if !promo.Pending || promo.RequestID == "" {
		t.Fatalf("a production promote must raise a pending request even while unhealthy: %+v", promo)
	}

	// A different user approves — four-eyes is the production control, and it is not
	// blocked by the firing monitor.
	checker := api.AddKey("gate-checker", auth.APIKey{
		ID: "gchk", Identity: identity.Identity{Org: api.Identity.Org, Workspace: api.Identity.Workspace, Actor: "checker"},
		Scope: auth.ScopeAll, Role: auth.RoleAdmin,
	})
	if !testutil.Eventually(t, func() bool {
		return checker.RequestStatus(t, http.MethodPost,
			"/v1/flows/"+created.FlowID+"/deployment-requests/"+direct.RequestID+"/approve", map[string]any{}, nil) == http.StatusOK
	}) {
		t.Fatal("four-eyes approval must ship the fix despite the firing monitor")
	}
}

// TestProductionCannotBeDirectlyDeployedOrForced: production is never a direct
// deploy — it must go through maker-checker — and a forced /promote to production
// still only raises a review request (production pins AllowForce=false), so force
// cannot shortcut four-eyes.
func TestProductionCannotBeDirectlyDeployedOrForced(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "forced", "name": "Forced"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("approve")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "staging", "version": 1}, http.StatusCreated, nil)

	// A direct deploy to production is refused outright.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "production", "version": 1}, http.StatusBadRequest, nil)

	// A forced promote to production still only raises a pending request — force
	// cannot turn it into a direct deploy.
	var prod struct {
		Promoted  bool   `json:"promoted"`
		Pending   bool   `json:"pending"`
		RequestID string `json:"request_id"`
	}
	if !testutil.Eventually(t, func() bool {
		return api.RequestStatus(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
			map[string]any{"from": "staging", "to": "production", "force": true}, &prod) == http.StatusCreated
	}) {
		t.Fatal("a production promote should return created")
	}
	if prod.Promoted || !prod.Pending || prod.RequestID == "" {
		t.Fatalf("force must not turn a production promote into a direct deploy: %+v", prod)
	}
}

func TestPromoteGateOnFiringMonitorOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "gated", "name": "Gated"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("v1")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)
	// A monitor that fires on any traffic, then traffic to trip it.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/monitors",
		map[string]any{"metric": "volume", "op": "gt", "threshold": 0}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/gated/sandbox/decide",
		map[string]any{"data": map[string]any{}}, http.StatusOK, nil)

	// Once the monitor is firing, an un-forced promote is blocked (409).
	type listed struct {
		Monitors []struct {
			Status struct {
				Firing bool `json:"firing"`
			} `json:"status"`
		} `json:"monitors"`
	}
	var ls listed
	if !testutil.Eventually(t, func() bool {
		ls.Monitors = nil
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/monitors", nil, http.StatusOK, &ls)
		return len(ls.Monitors) == 1 && ls.Monitors[0].Status.Firing
	}) {
		t.Fatalf("monitor never fired: %+v", ls.Monitors)
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging"}, http.StatusConflict, nil)

	// Forcing the promote overrides the gate.
	var promo struct {
		Promoted bool `json:"promoted"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging", "force": true}, http.StatusCreated, &promo)
	if !promo.Promoted {
		t.Fatalf("forced promote should deploy: %+v", promo)
	}
}

func TestPromotionPolicyOverHTTP(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "stage-policy", "name": "Stage Policy"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("approve")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)

	// Failing assertions would normally block sandbox -> staging.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/assertions", map[string]any{
		"cases": []map[string]any{{"name": "bad", "input": map[string]any{}, "expect": map[string]any{"decision": "decline"}}},
	}, http.StatusOK, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging"}, http.StatusConflict, nil)

	// Configure staging: skip assertions, but require review.
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/promotion-policy", map[string]any{
		"policy": map[string]any{
			"staging": map[string]any{"require_assertions": false, "require_review": true},
		},
	}, http.StatusOK, nil)
	var got struct {
		Policy map[string]events.PromotionStagePolicy `json:"policy"`
	}
	api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/promotion-policy", nil, http.StatusOK, &got)
	if !got.Policy["staging"].RequireReview || got.Policy["staging"].RequireAssertions {
		t.Fatalf("promotion policy did not apply: %+v", got.Policy["staging"])
	}

	var promo struct {
		Promoted  bool   `json:"promoted"`
		Pending   bool   `json:"pending"`
		RequestID string `json:"request_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging"}, http.StatusCreated, &promo)
	if promo.Promoted || !promo.Pending || promo.RequestID == "" {
		t.Fatalf("staging policy should open a request: %+v", promo)
	}
}

func TestPromoteUsesPolicyEventAheadOfProjection(t *testing.T) {
	ctx := context.Background()
	log, st := testutil.NewLogStore(t)
	cmd := command.NewHandler(log)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "author"}

	flowID, _, err := cmd.CreateFlow(ctx, id, domain.CreateFlow{Slug: "policy-race", Name: "Policy race"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := cmd.PublishVersion(ctx, id, domain.PublishVersion{
		FlowID: flowID,
		Graph:  flowtest.ConstGraph("approve"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Deploy(ctx, id, domain.DeployVersion{
		FlowID: flowID, Environment: "sandbox", Version: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// Materialize only the state before the policy write. This deterministically
	// models the browser issuing promote before the asynchronous projector catches
	// up with the preceding policy response.
	evs, err := log.Read(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	projector := flows.Projector{}
	for _, e := range evs {
		if err := projector.Apply(ctx, e, st); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cmd.SetPromotionPolicy(ctx, id, domain.SetPromotionPolicy{
		FlowID: flowID,
		Policy: map[string]events.PromotionStagePolicy{
			"staging": {RequireReview: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	svc := service.New(cmd, nil, nil, st)
	mux := http.NewServeMux()
	svc.Routes(mux)
	keys := auth.NewKeyring()
	keys.Add("test-key", auth.APIKey{
		ID: "test", Identity: id, Scope: auth.ScopeAll, Role: auth.RoleAdmin,
	})
	handler := httpx.Chain(mux, httpx.Authenticate(keys, auth.NewSessions()), httpx.Authorize)
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/flows/"+flowID+"/promote",
		strings.NewReader(`{"from":"sandbox","to":"staging"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", "test-key")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("promote status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	var got struct {
		Promoted bool   `json:"promoted"`
		Pending  bool   `json:"pending"`
		Request  string `json:"request_id"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Promoted || !got.Pending || got.Request == "" {
		t.Fatalf("promote ignored unprojected review policy: %+v", got)
	}
}

func TestPromotionPolicyCanDisableForce(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "noforce", "name": "No Force"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("approve")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/assertions", map[string]any{
		"cases": []map[string]any{{"name": "bad", "input": map[string]any{}, "expect": map[string]any{"decision": "decline"}}},
	}, http.StatusOK, nil)
	api.Request(t, http.MethodPut, "/v1/flows/"+created.FlowID+"/promotion-policy", map[string]any{
		"policy": map[string]any{
			"staging": map[string]any{"allow_force": false},
		},
	}, http.StatusOK, nil)

	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/promote",
		map[string]any{"from": "sandbox", "to": "staging", "force": true}, http.StatusConflict, nil)
}

func TestBacktestComparesVersions(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "bt", "name": "BT"}, http.StatusCreated, &created)
	// v1 outputs "A", v2 outputs "B" (the constant marker differs per version).
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("A")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("B")}, http.StatusCreated, nil)

	// Backtest v1 (baseline) vs v2 (candidate) over two inputs: every record changes.
	var rep struct {
		Summary struct {
			Total              int  `json:"total"`
			Changed            int  `json:"changed"`
			BaselineCompleted  int  `json:"baseline_completed"`
			CandidateCompleted int  `json:"candidate_completed"`
			Compare            bool `json:"compare"`
		} `json:"summary"`
		Records []struct {
			Changed   bool `json:"changed"`
			Candidate struct {
				Output map[string]any `json:"output"`
			} `json:"candidate"`
		} `json:"records"`
	}
	if !testutil.Eventually(t, func() bool {
		rep.Summary.Total = 0
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/backtest", map[string]any{
			"version": 1, "compare_version": 2, "dataset": []map[string]any{{}, {}},
		}, http.StatusOK, &rep)
		return rep.Summary.Total == 2 && rep.Summary.CandidateCompleted == 2
	}) {
		t.Fatalf("backtest never reflected both versions: %+v", rep.Summary)
	}
	if !rep.Summary.Compare || rep.Summary.Changed != 2 || rep.Summary.BaselineCompleted != 2 {
		t.Fatalf("summary = %+v", rep.Summary)
	}
	// Only changed records are returned (both here), and the candidate output is "B".
	if len(rep.Records) != 2 || !rep.Records[0].Changed || rep.Records[0].Candidate.Output["decision"] != "B" {
		t.Fatalf("records = %+v", rep.Records)
	}

	// An empty dataset is rejected.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/backtest",
		map[string]any{"version": 1, "dataset": []map[string]any{}}, http.StatusBadRequest, nil)
}

// TestBacktestFromRecorded proves the "backtest against recorded decisions" claim is
// real: with from_recorded the dataset is sourced from the flow's actual recorded
// decision inputs in the event-sourced history, not a caller-supplied array.
func TestBacktestFromRecorded(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "btrec", "name": "BTRec"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("A")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)

	// Record decisions (distinct inputs) once the deploy is live; these become the
	// backtest dataset.
	if !testutil.Eventually(t, func() bool {
		var dec struct {
			Status string `json:"status"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/btrec/sandbox/decide",
			map[string]any{"data": map[string]any{"x": 0}}, http.StatusOK, &dec)
		return dec.Status == "completed"
	}) {
		t.Fatal("decide never completed")
	}
	api.Request(t, http.MethodPost, "/v1/flows/btrec/sandbox/decide",
		map[string]any{"data": map[string]any{"x": 1}}, http.StatusOK, nil)
	api.Request(t, http.MethodPost, "/v1/flows/btrec/sandbox/decide",
		map[string]any{"data": map[string]any{"x": 2}}, http.StatusOK, nil)

	// from_recorded sources the dataset from those recorded decisions (no dataset given).
	var rep struct {
		Summary struct {
			Total             int `json:"total"`
			BaselineCompleted int `json:"baseline_completed"`
		} `json:"summary"`
	}
	if !testutil.Eventually(t, func() bool {
		rep.Summary.Total = 0
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/backtest",
			map[string]any{"version": 1, "from_recorded": true, "environment": "sandbox"},
			http.StatusOK, &rep)
		return rep.Summary.Total >= 3
	}) {
		t.Fatalf("from_recorded never reflected the recorded decisions: %+v", rep.Summary)
	}
	if rep.Summary.BaselineCompleted != rep.Summary.Total {
		t.Fatalf("every recorded input should replay to completion: %+v", rep.Summary)
	}

	// A flow with no recorded decisions → from_recorded is a clean 400, not a crash.
	var empty struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "btrec-empty", "name": "Empty"}, http.StatusCreated, &empty)
	api.Request(t, http.MethodPost, "/v1/flows/"+empty.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("A")}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+empty.FlowID+"/backtest",
		map[string]any{"version": 1, "from_recorded": true}, http.StatusBadRequest, nil)
}

// TestSuspendResumeDecisionAPI proves durable human-task orchestration over HTTP: a flow
// with a suspending manual_review node pauses the decision, and POST .../resume injects
// the reviewer's outcome so the same decision runs on to completion.
func TestSuspendResumeDecisionAPI(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "htask", "name": "HumanTask"}, http.StatusCreated, &created)
	graph := map[string]any{
		"nodes": []map[string]any{
			{"id": "in", "type": "input"},
			{"id": "review", "type": "manual_review", "config": map[string]any{
				"company_name": "'Acme'", "case_type": "'underwriting'", "sla_days": 3,
				"suspend": true, "output_key": "review",
			}},
			{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"decision", "review"}}},
		},
		"edges": []map[string]any{{"from": "in", "to": "review"}, {"from": "review", "to": "out"}},
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": graph}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated, nil)

	var dec struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodPost, "/v1/flows/htask/sandbox/decide",
			map[string]any{"data": map[string]any{"applicant": "a1"}}, http.StatusOK, &dec)
		return dec.Status == "suspended"
	}) {
		t.Fatalf("decide never suspended: %+v", dec)
	}

	var rec struct {
		Status      string `json:"status"`
		SuspendNode string `json:"suspend_node"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodGet, "/v1/decisions/"+dec.DecisionID, nil, http.StatusOK, &rec)
		return rec.Status == "suspended"
	}) {
		t.Fatalf("decision not recorded suspended: %+v", rec)
	}
	if rec.SuspendNode != "review" {
		t.Fatalf("suspend node = %q, want review", rec.SuspendNode)
	}

	var res struct {
		Status string `json:"status"`
	}
	api.Request(t, http.MethodPost, "/v1/decisions/"+dec.DecisionID+"/resume",
		map[string]any{"outcome": map[string]any{"decision": "approve"}}, http.StatusOK, &res)
	if res.Status != "completed" {
		t.Fatalf("resume status = %q, want completed", res.Status)
	}
	if !testutil.Eventually(t, func() bool {
		rec.Status = ""
		api.Request(t, http.MethodGet, "/v1/decisions/"+dec.DecisionID, nil, http.StatusOK, &rec)
		return rec.Status == "completed"
	}) {
		t.Fatalf("decision not completed after resume: %+v", rec)
	}

	// Resuming an already-completed decision is a clean 400, not a crash.
	api.Request(t, http.MethodPost, "/v1/decisions/"+dec.DecisionID+"/resume",
		map[string]any{"outcome": map[string]any{}}, http.StatusBadRequest, nil)
}

func TestMakerCheckerDeploymentAPI(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "gov", "name": "Gov"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("v1")}, http.StatusCreated, nil)

	// A direct production deploy is refused — it must go through maker-checker.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "production", "version": 1}, http.StatusBadRequest, nil)

	// Propose a production deployment (the maker).
	var req struct {
		RequestID string `json:"request_id"`
		Status    string `json:"status"`
	}
	if !testutil.Eventually(t, func() bool {
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployment-requests",
			map[string]any{"environment": "production", "version": 1}, http.StatusCreated, &req)
		return req.RequestID != "" && req.Status == "pending"
	}) {
		t.Fatal("deployment request was not created")
	}

	// Four-eyes: the same caller (the proposer) cannot approve their own request.
	api.Request(t, http.MethodPost,
		"/v1/flows/"+created.FlowID+"/deployment-requests/"+req.RequestID+"/approve", nil, http.StatusBadRequest, nil)

	// The request is visible as pending on the flow (the audit/approval surface).
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		return len(fv.DeploymentRequests) == 1 && fv.DeploymentRequests[0].Status == "pending"
	}) {
		t.Fatal("pending deployment request not surfaced on the flow")
	}
}

func TestEngineAPIRequiresAuth(t *testing.T) {
	api := startEngine(t)
	resp, err := http.Get(api.Server.URL + "/v1/flows")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request -> %d, want 401", resp.StatusCode)
	}
}

// TestAnonymousMeReturns401 is the regression for issue #173: the /v1/me
// endpoint must return 401 JSON (not 200 HTML) for anonymous requests, because
// it is mounted inside the authenticated /v1/ chain.
func TestAnonymousMeReturns401(t *testing.T) {
	api := startEngine(t)
	resp, err := http.Get(api.Server.URL + "/v1/me")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous /v1/me -> %d, want 401 (issue #173)", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("anonymous /v1/me Content-Type = %q, want application/json (not HTML)", ct)
	}
}

func TestDecideRecordsReasonCodes(t *testing.T) {
	api := startEngine(t)

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "adverse", "name": "Adverse"}, http.StatusCreated, &created)
	graph := map[string]any{
		"nodes": []map[string]any{
			{"id": "in", "type": "input"},
			{"id": "r", "type": "reason", "config": map[string]any{"reasons": []map[string]any{
				{"when": "fico < 600", "code": "R01", "description": "Insufficient credit score"},
				{"when": "income < 30000", "code": "R02", "description": "Insufficient income"},
			}}},
			{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"decision"}}},
		},
		"edges": []map[string]any{{"from": "in", "to": "r"}, {"from": "r", "to": "out"}},
	}
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": graph}, http.StatusCreated, nil)
	if !testutil.Eventually(t, func() bool {
		var fv flows.FlowView
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &fv)
		return fv.Latest == 1
	}) {
		t.Fatal("flow registry projection never caught up")
	}

	var decision struct {
		DecisionID string `json:"decision_id"`
		Status     string `json:"status"`
	}
	api.Request(t, http.MethodPost, "/v1/flows/adverse/sandbox/decide",
		map[string]any{"data": map[string]any{"fico": 500, "income": 50000}}, http.StatusOK, &decision)
	if decision.Status != "completed" {
		t.Fatalf("decide status=%s", decision.Status)
	}

	// Only fico<600 matched, and the reason codes are lifted to the first-class
	// field on the decision record (the adverse-action explanation).
	if !testutil.Eventually(t, func() bool {
		var rec history.Record
		api.Request(t, http.MethodGet, "/v1/decisions/"+decision.DecisionID, nil, http.StatusOK, &rec)
		return len(rec.ReasonCodes) == 1 && rec.ReasonCodes[0].Code == "R01"
	}) {
		t.Fatal("reason codes never recorded on the decision")
	}
}

// TestDecideUnknownProviderRefIsBadRequest pins the decide error taxonomy for a
// flow that references a connector nobody defined: fixable flow configuration is
// a 400, not a 500 (the builder's test panel shows the message as the user's
// mistake, and ops dashboards don't page for it).
type unknownRefStub struct{}

func (unknownRefStub) Error() string        { return "context-layer: unknown connector \"ghost\"" }
func (unknownRefStub) BadProviderRef() bool { return true }

type stubConnectorProvider struct{}

func (stubConnectorProvider) Fetch(context.Context, identity.Identity, string, json.RawMessage) (json.RawMessage, error) {
	return nil, unknownRefStub{}
}

func (stubConnectorProvider) EffectDelivery(context.Context, identity.Identity, string) (effect.Delivery, error) {
	return "", unknownRefStub{}
}

func TestDecideUnknownProviderRefIsBadRequest(t *testing.T) {
	api := startEngine(t, command.WithConnectors(stubConnectorProvider{}))
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]string{"slug": "misref", "name": "MisRef"}, http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "c", "type": "connect", "config": map[string]any{"connector": "ghost", "output": "bureau"}},
				{"id": "out", "type": "output"},
			},
			"edges": []map[string]any{{"from": "in", "to": "c"}, {"from": "c", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	if !testutil.Eventually(t, func() bool {
		return api.RequestStatus(t, http.MethodPost, "/v1/flows/misref/sandbox/decide",
			map[string]any{"data": map[string]any{}}, nil) == http.StatusBadRequest
	}) {
		t.Fatal("decide against an undefined connector must be a 400, not a 500")
	}
	api.Request(t, http.MethodPost, "/v1/flows/misref/sandbox/decide",
		map[string]any{"data": map[string]any{}, "preview": true},
		http.StatusBadRequest, nil)
}

// TestTrainModelOverHTTP fits a logistic model from a posted dataset, then serves it
// in a decision — the trained model is an ordinary Predict-node model.
func TestTrainModelOverHTTP(t *testing.T) {
	api := startEngine(t)

	// A separable dataset: label is driven by `signal`, `noise` is irrelevant.
	var dataset []map[string]any
	for i := 0; i < 120; i++ {
		signal := float64(i%60) / 6 // 0..~9.8
		label := 0
		if signal >= 5 {
			label = 1
		}
		dataset = append(dataset, map[string]any{
			"features": map[string]any{"signal": signal, "noise": float64((i * 7) % 30)},
			"label":    label,
		})
	}

	var trained struct {
		Name   string `json:"name"`
		Report struct {
			CVAUC      float64 `json:"cv_auc"`
			Rows       int     `json:"rows"`
			Importance []struct {
				Feature    string  `json:"feature"`
				Importance float64 `json:"importance"`
			} `json:"importance"`
		} `json:"report"`
	}
	api.Request(t, http.MethodPost, "/v1/models/train", map[string]any{
		"name": "risk", "dataset": dataset, "options": map[string]any{"iterations": 600, "folds": 5},
	}, http.StatusCreated, &trained)
	if trained.Report.Rows != 120 || trained.Report.CVAUC < 0.9 {
		t.Fatalf("training report weak: %+v", trained.Report)
	}
	if len(trained.Report.Importance) == 0 || trained.Report.Importance[0].Feature != "signal" {
		t.Fatalf("importance should rank signal first: %+v", trained.Report.Importance)
	}

	// The trained model is now defined and servable in a Predict node.
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]string{"slug": "riskflow", "name": "Risk"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "p", "type": "predict", "config": map[string]any{"model": "risk", "output": "risk"}},
				{"id": "a", "type": "assignment", "config": map[string]any{
					"assignments": []map[string]any{{"target": "prob", "expr": "predict.risk.probability"}},
				}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"prob"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "p"}, {"from": "p", "to": "a"}, {"from": "a", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	if !testutil.Eventually(t, func() bool {
		var res struct {
			Status string         `json:"status"`
			Data   map[string]any `json:"data"`
		}
		api.Request(t, http.MethodPost, "/v1/flows/riskflow/sandbox/decide",
			map[string]any{"data": map[string]any{"signal": 9.0, "noise": 3.0}}, http.StatusOK, &res)
		prob, ok := res.Data["prob"].(float64)
		return res.Status == "completed" && ok && prob > 0.5
	}) {
		t.Fatal("the trained model never served a high-signal probability > 0.5")
	}

	// An unusable dataset (one class) is a 400.
	api.Request(t, http.MethodPost, "/v1/models/train", map[string]any{
		"name": "bad", "dataset": []map[string]any{{"features": map[string]any{"x": 1}, "label": 1}},
	}, http.StatusBadRequest, nil)
}

func TestModelApprovalRequiresIndependentValidationOverHTTP(t *testing.T) {
	api := startEngine(t)
	maker := api.AddKey("maker-key", auth.APIKey{
		ID: "maker", Identity: identity.Identity{Org: "demo", Workspace: "main", Actor: "maker"}, Role: auth.RoleEditor,
	})
	validator := api.AddKey("validator-key", auth.APIKey{
		ID: "validator", Identity: identity.Identity{Org: "demo", Workspace: "main", Actor: "validator"}, Role: auth.RoleApprover,
	})
	// A model posted by hand never reaches an approval.
	maker.Request(t, http.MethodPost, "/v1/models", map[string]any{
		"name": "by-hand",
		"spec": map[string]any{"kind": "logistic", "intercept": -3, "coefficients": map[string]any{"fico": 0.005}},
	}, http.StatusCreated, nil)
	var refused struct {
		Error string `json:"error"`
	}
	maker.Request(t, http.MethodPost, "/v1/models/by-hand/approval-request", nil, http.StatusBadRequest, &refused)
	if !strings.Contains(refused.Error, "defined by hand") {
		t.Fatalf("refusal = %q", refused.Error)
	}

	// The governed one was read from a registered artifact, which the modeling
	// registry has since validated and promoted.
	makerID := identity.Identity{Org: "demo", Workspace: "main", Actor: "maker"}
	validatorID := identity.Identity{Org: "demo", Workspace: "main", Actor: "validator"}
	api.Append(t, flowtest.ArtifactModel(makerID, "risk-governed", "risk-governed-1",
		json.RawMessage(`{"kind":"logistic","intercept":-3,"coefficients":{"fico":0.005}}`)))
	api.Append(t, flowtest.ArtifactPromoted(validatorID, "risk-governed-1", modelingdomain.ArtifactValidated))
	api.Append(t, flowtest.ArtifactPromoted(validatorID, "risk-governed-1", modelingdomain.ArtifactProduction))
	var requested struct {
		RequestID string `json:"request_id"`
	}
	maker.Request(t, http.MethodPost, "/v1/models/risk-governed/approval-request", nil, http.StatusOK, &requested)

	validation := map[string]any{
		"dataset": "holdout-2026q2", "metrics": map[string]any{"auc": 0.82},
		"notes": "Independent holdout review met the documented threshold.", "passed": true,
		"artifact_id": "risk-governed-1",
	}
	// Model authors do not have the validator role, and approval is not a route
	// around missing evidence.
	maker.Request(t, http.MethodPost, "/v1/models/risk-governed/validation", validation, http.StatusForbidden, nil)
	validator.Request(t, http.MethodPost, "/v1/models/risk-governed/approve", map[string]any{
		"request_id": requested.RequestID, "reason": "ready",
	}, http.StatusBadRequest, nil)
	// Caller-supplied validator identity is not part of the contract.
	spoofed := maps.Clone(validation)
	spoofed["validator"] = "maker"
	validator.Request(t, http.MethodPost, "/v1/models/risk-governed/validation", spoofed, http.StatusBadRequest, nil)
	validator.Request(t, http.MethodPost, "/v1/models/risk-governed/validation", validation, http.StatusOK, nil)

	var got models.ModelView
	validator.Request(t, http.MethodGet, "/v1/models/risk-governed", nil, http.StatusOK, &got)
	if len(got.Validations) != 1 || got.Validations[0].Validator != "validator" ||
		got.Validations[0].RecordedBy != "validator" {
		t.Fatalf("validation identity was not derived from the caller: %+v", got.Validations)
	}
	validator.Request(t, http.MethodPost, "/v1/models/risk-governed/approve", map[string]any{
		"request_id": requested.RequestID, "reason": "Independent evidence meets the acceptance threshold.",
	}, http.StatusOK, nil)
	validator.Request(t, http.MethodGet, "/v1/models/risk-governed", nil, http.StatusOK, &got)
	if !got.Approved() {
		t.Fatalf("validated model was not approved: %+v", got)
	}
}

// TestModelPerformanceAndCovariateDrift exercises GAPS #6 end to end: a model's
// predictions fold input-feature stats (covariate drift), and recorded actuals
// reconcile into live performance.
func TestModelPerformanceAndCovariateDrift(t *testing.T) {
	api := startEngine(t)

	// A logistic model over one feature (so predictions carry a probability + fico).
	api.Request(t, http.MethodPost, "/v1/models", map[string]any{
		"name": "risk",
		"spec": map[string]any{"kind": "logistic", "intercept": -7, "coefficients": map[string]any{"fico": 0.01}},
	}, http.StatusCreated, nil)

	var flow struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows", map[string]string{"slug": "riskf", "name": "RiskF"}, http.StatusCreated, &flow)
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "p", "type": "predict", "config": map[string]any{"model": "risk", "output": "r"}},
				{"id": "out", "type": "output"},
			},
			"edges": []map[string]any{{"from": "in", "to": "p"}, {"from": "p", "to": "out"}},
		},
	}, http.StatusCreated, nil)

	decide := func(fico int) string {
		var decisionID string
		testutil.Eventually(t, func() bool {
			var res struct {
				Status     string `json:"status"`
				DecisionID string `json:"decision_id"`
			}
			api.Request(t, http.MethodPost, "/v1/flows/riskf/sandbox/decide",
				map[string]any{"data": map[string]any{"fico": fico}}, http.StatusOK, &res)
			decisionID = res.DecisionID
			return res.Status == "completed"
		})
		return decisionID
	}
	// Thirty applicants from 600 to 832; the drift projector folds the fico values
	// it saw.
	for i := 0; i < 30; i++ {
		decide(600 + 8*i)
	}

	// Capture the covariate baseline, then decide over a SHIFTED fico population.
	if !testutil.Eventually(t, func() bool {
		var d struct {
			Features []struct {
				Feature string `json:"feature"`
			} `json:"features"`
			Count int `json:"count"`
		}
		api.Request(t, http.MethodGet, "/v1/models/risk/drift", nil, http.StatusOK, &d)
		return d.Count >= 30
	}) {
		t.Fatal("drift never reflected the predictions")
	}
	api.Request(t, http.MethodPost, "/v1/models/risk/baseline", nil, http.StatusOK, nil)
	for i := 0; i < 30; i++ { // a lower-fico population
		decide(420 + 3*i)
	}
	// The report measures fico against the baseline's own groups. Every applicant
	// since falls in the lowest, so over all time that group holds the thirty of
	// them and whatever it held of the baseline. The index is past 0.25, and past
	// what thirty against sixty would show by chance.
	if !testutil.Eventually(t, func() bool {
		var d struct {
			HasInputBaseline bool `json:"has_input_baseline"`
			Features         []struct {
				Feature       string   `json:"feature"`
				PSI           *float64 `json:"psi"`
				PSINoise      *float64 `json:"psi_noise"`
				Count         int      `json:"count"`
				BaselineCount int      `json:"baseline_count"`
				MeanShift     float64  `json:"mean_shift"`
				Drifting      bool     `json:"drifting"`
				Bins          []struct {
					Share float64 `json:"share"`
				} `json:"bins"`
			} `json:"features"`
		}
		api.Request(t, http.MethodGet, "/v1/models/risk/drift", nil, http.StatusOK, &d)
		for _, f := range d.Features {
			if f.Feature == "fico" && d.HasInputBaseline && f.Drifting && f.PSI != nil && *f.PSI > 0.25 &&
				f.PSINoise != nil && *f.PSI > *f.PSINoise &&
				f.Count == 60 && f.BaselineCount == 30 && f.MeanShift > 1 && f.Bins[0].Share > 0.5 {
				return true
			}
		}
		return false
	}) {
		t.Fatal("the drift report never showed the fico shift")
	}

	// Record actuals from immutable prediction lineage and read reconciled
	// performance. The API accepts only the realized label; probability is recovered
	// from each decision's Predict-node event.
	actualDecisionIDs := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		fico, label := 900, 1.0 // confident-positive predictions that came true
		if i%2 == 0 {
			fico, label = 300, 0.0 // confident-negative that came true
		}
		decisionID := decide(fico)
		actualDecisionIDs = append(actualDecisionIDs, decisionID)
		api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
			map[string]any{"decision_id": decisionID, "label": label}, http.StatusAccepted, nil)
	}
	if !testutil.Eventually(t, func() bool {
		var perf struct {
			Count int     `json:"count"`
			AUC   float64 `json:"auc"`
		}
		api.Request(t, http.MethodGet, "/v1/models/risk/performance", nil, http.StatusOK, &perf)
		return perf.Count == 20 && perf.AUC > 0.9
	}) {
		t.Fatal("performance never reconciled the recorded actuals")
	}

	// A non-binary label is rejected.
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": actualDecisionIDs[0], "label": 2}, http.StatusBadRequest, nil)
	// The probability is engine-owned, and one observation cannot be counted twice.
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": actualDecisionIDs[0], "probability": 0.99, "label": 0},
		http.StatusBadRequest, nil)
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": actualDecisionIDs[0], "label": 0},
		http.StatusConflict, nil)
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": "not-a-decision", "label": 1},
		http.StatusBadRequest, nil)

	// Redefining the model starts a clean monitoring/performance cohort. Delayed
	// labels from v1 cannot be blended into v2; a fresh v2 decision reconciles.
	api.Request(t, http.MethodPost, "/v1/models", map[string]any{
		"name": "risk",
		"spec": map[string]any{"kind": "logistic", "intercept": -6, "coefficients": map[string]any{"fico": 0.01}},
	}, http.StatusCreated, nil)
	if !testutil.Eventually(t, func() bool {
		var d struct {
			ModelVersion int `json:"model_version"`
			Count        int `json:"count"`
		}
		api.Request(t, http.MethodGet, "/v1/models/risk/drift", nil, http.StatusOK, &d)
		return d.ModelVersion == 2 && d.Count == 0
	}) {
		t.Fatal("model redefine did not start a clean v2 drift cohort")
	}
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": actualDecisionIDs[1], "label": 1},
		http.StatusBadRequest, nil)
	v2DecisionID := decide(900)
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": v2DecisionID, "label": 1},
		http.StatusAccepted, nil)
	if !testutil.Eventually(t, func() bool {
		var perf struct {
			ModelVersion int `json:"model_version"`
			Count        int `json:"count"`
		}
		api.Request(t, http.MethodGet, "/v1/models/risk/performance", nil, http.StatusOK, &perf)
		return perf.ModelVersion == 2 && perf.Count == 1
	}) {
		t.Fatal("v2 performance did not reconcile only the fresh v2 actual")
	}

	// A flow may invoke the same model more than once. The API refuses to guess;
	// node_id selects the exact recorded observation, and each node may be reconciled
	// once independently.
	api.Request(t, http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "p1", "type": "predict", "config": map[string]any{"model": "risk", "output": "first"}},
				{"id": "p2", "type": "predict", "config": map[string]any{"model": "risk", "output": "second"}},
				{"id": "out", "type": "output"},
			},
			"edges": []map[string]any{
				{"from": "in", "to": "p1"}, {"from": "p1", "to": "p2"}, {"from": "p2", "to": "out"},
			},
		},
	}, http.StatusCreated, nil)
	multiDecisionID := decide(900)
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": multiDecisionID, "label": 1},
		http.StatusBadRequest, nil)
	api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
		map[string]any{"decision_id": multiDecisionID, "node_id": "missing", "label": 1},
		http.StatusBadRequest, nil)
	for _, nodeID := range []string{"p1", "p2"} {
		api.Request(t, http.MethodPost, "/v1/models/risk/outcomes",
			map[string]any{"decision_id": multiDecisionID, "node_id": nodeID, "label": 1},
			http.StatusAccepted, nil)
	}
}

// The champion/challenger journey (docs/JOURNEYS.md) has two halves: routing traffic
// to a challenger, and reading the experiment's evidence afterwards. Routing is
// covered at the command layer with a deterministic roll (decision-engine/
// deploy_test.go). The reading half was not covered anywhere — and the
// ?variant= filter that "compare arms" depends on had no test at all, at any layer.
//
// A filter that silently returned everything would not look broken. It would look
// like an experiment whose arms perform identically, which is a conclusion someone
// would act on.
func TestDecisionsVariantFilterSeparatesArms(t *testing.T) {
	// roll < challenger_pct routes to the challenger; alternating the draw either
	// side of the threshold makes each arm's share exact instead of probabilistic.
	var draw int
	api := startEngine(t, command.WithRoll(func() int { return draw }))

	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]any{"slug": "ab", "name": "AB"}, http.StatusCreated, &created)
	for _, out := range []string{"champion-output", "challenger-output"} {
		api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
			map[string]any{"graph": flowtest.ConstGraph(out)}, http.StatusCreated, nil)
	}
	// A deployment request no longer takes a split.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "staging", "version": 1, "challenger_version": 2, "challenger_pct": 50},
		http.StatusBadRequest, nil)
	// Nor a time: a direct deployment is immediate, and one that names a time is
	// refused rather than applied now. Timed deployments are scheduled or requested.
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/deployments",
		map[string]any{"environment": "staging", "version": 1, "at": "2999-01-01T00:00:00Z"},
		http.StatusBadRequest, nil)
	var undeployed flows.FlowView
	api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID, nil, http.StatusOK, &undeployed)
	if _, live := undeployed.Deployments["staging"]; live {
		t.Fatal("a refused deployment went live")
	}
	// v1 champion, v2 challenger at 50%, deployed before that.
	api.Append(t, flowtest.LegacySplit(api.Identity, created.FlowID, "staging", 1, 2, 50))

	const perArm = 3
	for i := 0; i < perArm*2; i++ {
		draw = 90 // above the 50% threshold -> champion
		if i%2 == 0 {
			draw = 10 // below it -> challenger
		}
		api.Request(t, http.MethodPost, "/v1/flows/ab/staging/decide",
			map[string]any{"data": map[string]any{}}, http.StatusOK, nil)
	}

	decisionsWithVariant := func(variant string) []history.Record {
		t.Helper()
		var list struct {
			Decisions []history.Record `json:"decisions"`
		}
		api.Request(t, http.MethodGet, "/v1/decisions?variant="+variant, nil, http.StatusOK, &list)
		return list.Decisions
	}

	if !testutil.Eventually(t, func() bool {
		return len(decisionsWithVariant("champion")) == perArm &&
			len(decisionsWithVariant("challenger")) == perArm
	}) {
		t.Fatalf("variant filter did not separate the arms: champion=%d challenger=%d, want %d each",
			len(decisionsWithVariant("champion")), len(decisionsWithVariant("challenger")), perArm)
	}

	// The filter must actually filter — every returned row carries the variant asked
	// for. A filter that ignored the parameter would return all six and still match a
	// count-only assertion if the arms happened to be equal.
	for _, variant := range []string{"champion", "challenger"} {
		for _, rec := range decisionsWithVariant(variant) {
			if rec.Variant != variant {
				t.Fatalf("?variant=%s returned a %q decision", variant, rec.Variant)
			}
		}
	}

	// And the metrics break the experiment down per arm, which is what makes it
	// readable as evidence rather than a single blended number.
	if !testutil.Eventually(t, func() bool {
		var m analytics.FlowMetrics
		api.Request(t, http.MethodGet, "/v1/flows/"+created.FlowID+"/metrics", nil, http.StatusOK, &m)
		return m.ByVariant["champion"].Completed == perArm && m.ByVariant["challenger"].Completed == perArm
	}) {
		t.Fatal("flow metrics never broke the decisions down per variant")
	}
}

// A malformed time bound used to be dropped, so a caller who mistyped a date got the
// UNFILTERED set back — an answer shaped like data rather than like an error. The
// audit surface already refused these; the decisions list now agrees with it.
func TestDecisionsRefusesMalformedTimeBounds(t *testing.T) {
	api := startEngine(t)

	for _, q := range []string{
		"since=yesterday",
		"until=2026-13-45",
		"start_time=not-a-time",
		"end_time=1750000000", // a unix timestamp is not RFC3339
		"limit=many",
		"limit=201",
		"offset=-1",
		"metadata%5B%5D=value",
		"metadata%5Bchannel=value",
	} {
		t.Run(q, func(t *testing.T) {
			api.Request(t, http.MethodGet, "/v1/decisions?"+q, nil, http.StatusBadRequest, nil)
		})
	}

	// A well-formed bound still works, and an absent one still means "no bound".
	api.Request(t, http.MethodGet, "/v1/decisions?since=2026-01-01T00:00:00Z", nil, http.StatusOK, nil)
	api.Request(t, http.MethodGet, "/v1/decisions", nil, http.StatusOK, nil)
}

func TestDecisionsFilterTopLevelScalarMetadata(t *testing.T) {
	api := startEngine(t)
	var created struct {
		FlowID string `json:"flow_id"`
	}
	api.Request(t, http.MethodPost, "/v1/flows",
		map[string]any{"slug": "metadata-search", "name": "Metadata Search"},
		http.StatusCreated, &created)
	api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("ok")}, http.StatusCreated, nil)

	api.Request(t, http.MethodPost, "/v1/flows/metadata-search/sandbox/decide",
		map[string]any{
			"data": map[string]any{},
			"metadata": map[string]any{
				"channel": "branch", "priority": 2, "reviewed": true,
				"nested": map[string]any{"region": "eu"},
			},
		}, http.StatusOK, nil)

	var page struct {
		Decisions []history.Record `json:"decisions"`
	}
	if !testutil.Eventually(t, func() bool {
		page.Decisions = nil
		api.Request(t, http.MethodGet,
			"/v1/decisions?metadata%5Bchannel%5D=branch&metadata%5Bpriority%5D=2&metadata%5Breviewed%5D=true",
			nil, http.StatusOK, &page)
		return len(page.Decisions) == 1
	}) {
		t.Fatal("scalar metadata filter never found the recorded decision")
	}
	var summary history.ExecutionSummary
	api.Request(t, http.MethodGet, "/v1/decisions/summary", nil, http.StatusOK, &summary)
	if summary.Total != 1 || summary.Completed != 1 {
		t.Fatalf("decision execution summary = %+v", summary)
	}
	api.Request(t, http.MethodGet,
		"/v1/decisions?metadata%5Bnested%5D=%7B%22region%22%3A%22eu%22%7D",
		nil, http.StatusOK, &page)
	if len(page.Decisions) != 0 {
		t.Fatalf("nested metadata must not be presented as indexed: %+v", page.Decisions)
	}
}
