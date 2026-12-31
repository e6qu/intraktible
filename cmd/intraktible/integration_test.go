// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/e6qu/intraktible/agent-manager/agents"
	agentcmd "github.com/e6qu/intraktible/agent-manager/command"
	agentdomain "github.com/e6qu/intraktible/agent-manager/domain"
	contextcmd "github.com/e6qu/intraktible/context-layer/command"
	"github.com/e6qu/intraktible/context-layer/connectors"
	contextdomain "github.com/e6qu/intraktible/context-layer/domain"
	"github.com/e6qu/intraktible/context-layer/entities"
	"github.com/e6qu/intraktible/context-layer/features"
	enginecmd "github.com/e6qu/intraktible/decision-engine/command"
	enginedomain "github.com/e6qu/intraktible/decision-engine/domain"
	engineevents "github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/platform/ai"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
	providersdomain "github.com/e6qu/intraktible/providers/domain"
	providersgateway "github.com/e6qu/intraktible/providers/gateway"
	providersprojection "github.com/e6qu/intraktible/providers/projection"
)

// TestFeaturesDriveDecision wires the real Context Layer feature provider into the
// decision engine — the cross-component path the composition root assembles — and
// proves a flow's Rule reads features computed from recorded context events.
func TestFeaturesDriveDecision(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	st := store.NewMemory()

	// Context Layer: define a feature and record three transactions for the entity.
	cc := contextcmd.NewHandler(log)
	if _, err := cc.DefineFeature(ctx, id, contextdomain.DefineFeature{
		Name: "txn_count_24h", EntityType: "customer", EventName: "transaction", Aggregation: "count", WindowHours: 24,
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := cc.RecordEvent(ctx, id, contextdomain.RecordEvent{
			EntityType: "customer", EntityID: "c1", EventName: "transaction",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Decision Engine: publish the feature-driven flow.
	ec := enginecmd.NewHandler(log)
	flowID, _, err := ec.CreateFlow(ctx, id, enginedomain.CreateFlow{Slug: "risk", Name: "Risk"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ec.PublishVersion(ctx, id, enginedomain.PublishVersion{FlowID: flowID, Graph: featureGraph()}); err != nil {
		t.Fatal(err)
	}

	// Rebuild the read models both components read at decide time.
	if err := projection.New(log, st, flows.Projector{}, entities.Projector{}, features.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}

	// The composition-root wiring: the engine's feature provider IS the Context
	// Layer's adapter over the shared store.
	dh := enginecmd.NewDecideHandler(log, st, enginecmd.WithFeatures(features.Provider{Store: st}))
	res, err := dh.Decide(ctx, id, "risk", "sandbox", nil, enginecmd.EntityRef{Type: "customer", ID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	// 3 transactions >= 3 -> high tier, driven entirely by the computed feature.
	if res.Status != enginedomain.StatusCompleted || res.Output["tier"] != "high" {
		out, _ := json.Marshal(res)
		t.Fatalf("feature did not drive the decision: %s", out)
	}
}

// TestConnectorDrivesDecision wires the real Context Layer connector provider into
// the decision engine and proves a flow's Connect node fetches from a defined
// connector, with the response injected into the flow.
func TestConnectorDrivesDecision(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	st := store.NewMemory()

	cc := contextcmd.NewHandler(log)
	if _, err := cc.DefineConnector(ctx, id, contextdomain.DefineConnector{Name: "bureau", Type: "mock_bureau"}); err != nil {
		t.Fatal(err)
	}

	ec := enginecmd.NewHandler(log)
	flowID, _, err := ec.CreateFlow(ctx, id, enginedomain.CreateFlow{Slug: "screen", Name: "Screen"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ec.PublishVersion(ctx, id, enginedomain.PublishVersion{FlowID: flowID, Graph: connectGraph()}); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, flows.Projector{}, connectors.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}

	_, gateway := providersgateway.Wire(log, st, connectors.Provider{Store: st}, func() time.Time { return time.Now().UTC() })
	dh := enginecmd.NewDecideHandler(log, st, enginecmd.WithConnectors(gateway.Decisions()))
	res, err := dh.Decide(ctx, id, "screen", "sandbox", map[string]any{"subject": "Acme Corp"}, enginecmd.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != enginedomain.StatusCompleted {
		t.Fatalf("status=%s err=%s", res.Status, res.Error)
	}
	conn, ok := res.Output["connect"].(map[string]any)
	if !ok {
		t.Fatalf("no connect data in output: %+v", res.Output)
	}
	bureau, ok := conn["bureau"].(map[string]any)
	if !ok || bureau["risk_score"] == nil {
		t.Fatalf("bureau response not injected: %+v", conn)
	}
}

// connectGraph: input -> connect(bureau) -> output(whole context, incl. connect.*).
func connectGraph() engineevents.Graph {
	return engineevents.Graph{
		Nodes: []engineevents.Node{
			{ID: "in", Type: engineevents.NodeInput},
			{ID: "c", Type: engineevents.NodeConnect, Config: json.RawMessage(`{"connector":"bureau","output":"bureau"}`)},
			{ID: "out", Type: engineevents.NodeOutput},
		},
		Edges: []engineevents.Edge{{From: "in", To: "c"}, {From: "c", To: "out"}},
	}
}

// TestAgentDrivesDecision wires the real Agent Manager provider into the decision
// engine and proves a flow's AI node runs a defined agent, with its output
// injected into the flow.
func TestAgentDrivesDecision(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	st := store.NewMemory()

	reg := ai.NewRegistry()
	reg.Register(ai.Stub{})

	ac := agentcmd.NewHandler(log, st, reg)
	if _, err := ac.DefineAgent(ctx, id, agentdomain.DefineAgent{Name: "assess", System: "assess risk"}); err != nil {
		t.Fatal(err)
	}

	ec := enginecmd.NewHandler(log)
	flowID, _, err := ec.CreateFlow(ctx, id, enginedomain.CreateFlow{Slug: "assess", Name: "Assess"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ec.PublishVersion(ctx, id, enginedomain.PublishVersion{FlowID: flowID, Graph: aiGraph()}); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, flows.Projector{}, agents.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}

	dh := enginecmd.NewDecideHandler(log, st, enginecmd.WithAgents(agents.Provider{Store: st, Registry: reg}))
	res, err := dh.Decide(ctx, id, "assess", "sandbox", map[string]any{"q": "why flagged?"}, enginecmd.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != enginedomain.StatusCompleted {
		t.Fatalf("status=%s err=%s", res.Status, res.Error)
	}
	aiOut, ok := res.Output["ai"].(map[string]any)
	if !ok {
		t.Fatalf("no ai data in output: %+v", res.Output)
	}
	assess, ok := aiOut["assess"].(map[string]any)
	if !ok || assess["text"] == nil {
		t.Fatalf("agent output not injected: %+v", aiOut)
	}
}

// aiGraph: input -> ai(assess) -> output(whole context, incl. ai.*).
func aiGraph() engineevents.Graph {
	return engineevents.Graph{
		Nodes: []engineevents.Node{
			{ID: "in", Type: engineevents.NodeInput},
			{ID: "a", Type: engineevents.NodeAI, Config: json.RawMessage(`{"agent":"assess","output":"assess"}`)},
			{ID: "out", Type: engineevents.NodeOutput},
		},
		Edges: []engineevents.Edge{{From: "in", To: "a"}, {From: "a", To: "out"}},
	}
}

// featureGraph is a minimal Rule-driven flow reading an injected feature:
// input -> rule(when features.txn_count_24h >= 3 then tier='high') -> output(tier).
func featureGraph() engineevents.Graph {
	rule := json.RawMessage(`{"rules":[{"when":"features.txn_count_24h >= 3","then":[{"target":"tier","expr":"'high'"}]}]}`)
	return engineevents.Graph{
		Nodes: []engineevents.Node{
			{ID: "in", Type: engineevents.NodeInput},
			{ID: "r", Type: engineevents.NodeRule, Config: rule},
			{ID: "out", Type: engineevents.NodeOutput, Config: json.RawMessage(`{"fields":["tier"]}`)},
		},
		Edges: []engineevents.Edge{{From: "in", To: "r"}, {From: "r", To: "out"}},
	}
}

// TestAProviderGovernsAProductionDecisionsConnectNode runs a production flow
// whose Connect node names a provider, against a real HTTP endpoint. The
// decision is served through the provider's production binding; pausing the
// provider fails the decision's Connect node; a failing endpoint fails it too;
// and the provider's health shows each of them.
func TestAProviderGovernsAProductionDecisionsConnectNode(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	maker := identity.Identity{Org: "demo", Workspace: "main", Actor: "maker"}
	checker := identity.Identity{Org: "demo", Workspace: "main", Actor: "checker"}
	st := store.NewMemory()

	var failing atomic.Bool
	bureauAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"risk_score":712}`))
	}))
	defer bureauAPI.Close()

	runtime := projection.New(log, st, flows.Projector{}, connectors.Projector{}, providersprojection.Projector{})
	if err := runtime.Start(ctx); err != nil {
		t.Fatal(err)
	}
	// settle waits until the read models reflect everything appended so far.
	settle := func() {
		t.Helper()
		head := log.Head()
		if !testutil.Eventually(t, func() bool { return runtime.Applied() >= head }) {
			t.Fatalf("the projection did not reach seq %d", head)
		}
	}

	cc := contextcmd.NewHandler(log)
	config := json.RawMessage(`{"url":"` + bureauAPI.URL + `","method":"POST"}`)
	if _, err := cc.DefineConnector(ctx, maker, contextdomain.DefineConnector{Name: "bureau-prod", Type: "http", Config: config}); err != nil {
		t.Fatal(err)
	}
	settle()

	conn := connectors.Provider{Store: st, Egress: connectors.EgressPolicy{AllowPrivate: true}}
	providers, gateway := providersgateway.Wire(log, st, conn, func() time.Time { return time.Now().UTC() })
	if _, _, err := providers.Install(ctx, maker, "bureau", providersdomain.Manifest{
		ConnectorType: "http", Description: "Credit bureau", Fixture: json.RawMessage(`{}`),
		Conformance: providersdomain.Conformance{
			Schema:         json.RawMessage(`{"type":"object","required":["risk_score"]}`),
			TimeoutSeconds: 5,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := providers.Bind(ctx, maker, "bureau", 1, providersdomain.EnvProduction, "bureau-prod"); err != nil {
		t.Fatal(err)
	}
	settle()
	if evidence, _, err := gateway.Conformance(ctx, maker, "bureau", 1, providersdomain.EnvProduction); err != nil || !evidence.Passed {
		t.Fatalf("conformance: %+v, %v", evidence, err)
	}
	if _, err := providers.Approve(ctx, checker, "bureau", 1, "req-1", "reviewed"); err != nil {
		t.Fatal(err)
	}
	if _, err := providers.Deploy(ctx, maker, "bureau", 1, providersdomain.EnvProduction); err != nil {
		t.Fatal(err)
	}

	ec := enginecmd.NewHandler(log)
	flowID, _, err := ec.CreateFlow(ctx, maker, enginedomain.CreateFlow{Slug: "screen", Name: "Screen"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ec.PublishVersion(ctx, maker, enginedomain.PublishVersion{FlowID: flowID, Graph: connectGraph()}); err != nil {
		t.Fatal(err)
	}
	requestID, _, err := ec.RequestDeployment(ctx, maker, enginedomain.DeployVersion{FlowID: flowID, Environment: "production", Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ec.ApproveDeployment(ctx, checker, flowID, requestID, "reviewed"); err != nil {
		t.Fatal(err)
	}
	settle()

	dh := enginecmd.NewDecideHandler(log, st, enginecmd.WithConnectors(gateway.Decisions()))
	decide := func() enginecmd.DecideResult {
		t.Helper()
		settle()
		res, err := dh.Decide(ctx, maker, "screen", "production", map[string]any{"subject": "Acme Corp"}, enginecmd.EntityRef{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	health := func() providersprojection.HealthView {
		t.Helper()
		settle()
		all, err := providersprojection.ListHealth(ctx, st, maker)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range all {
			if h.Name == "bureau" && h.Environment == providersdomain.EnvProduction {
				return h
			}
		}
		return providersprojection.HealthView{}
	}

	served := decide()
	if served.Status != enginedomain.StatusCompleted {
		t.Fatalf("status=%s err=%s", served.Status, served.Error)
	}
	if got := served.Output["connect"].(map[string]any)["bureau"].(map[string]any)["risk_score"]; got != float64(712) {
		t.Fatalf("the production binding's response did not reach the flow: %v", served.Output)
	}

	if _, err := providers.Pause(ctx, checker, "bureau", 1, providersdomain.EnvProduction, "upstream incident"); err != nil {
		t.Fatal(err)
	}
	paused := decide()
	if paused.Status != enginedomain.StatusFailed || !strings.Contains(paused.Error, "is paused in production") {
		t.Fatalf("a decision through a paused provider: status=%s err=%q, want the Connect node failed by the pause", paused.Status, paused.Error)
	}
	if h := health(); h.Served != 1 || h.Refused != 1 || h.Failures["paused"] != 1 {
		t.Fatalf("health after the pause = %+v, want one served and one paused refusal", h)
	}

	if _, err := providers.Resume(ctx, checker, "bureau", 1, providersdomain.EnvProduction); err != nil {
		t.Fatal(err)
	}
	failing.Store(true)
	broken := decide()
	if broken.Status != enginedomain.StatusFailed {
		t.Fatalf("a decision against a failing endpoint: status=%s, want failed", broken.Status)
	}
	h := health()
	if h.Fetches != 3 || h.Served != 1 || h.Refused != 1 || h.Failed != 1 || h.Failures["unavailable"] != 1 {
		t.Fatalf("health after the endpoint failed = %+v, want the failure counted", h)
	}
	if h.LastFailure == "" || !strings.Contains(h.LastDetail, "status 502") {
		t.Fatalf("health does not say what failed last: %+v", h)
	}

	// A production flow cannot reach a connector no provider has bound.
	if _, err := cc.DefineConnector(ctx, maker, contextdomain.DefineConnector{Name: "scratch", Type: "mock_bureau"}); err != nil {
		t.Fatal(err)
	}
	unbound := connectGraph()
	unbound.Nodes[1].Config = json.RawMessage(`{"connector":"scratch","output":"bureau"}`)
	if _, _, _, err := ec.PublishVersion(ctx, maker, enginedomain.PublishVersion{FlowID: flowID, Graph: unbound}); err != nil {
		t.Fatal(err)
	}
	requestID, _, err = ec.RequestDeployment(ctx, maker, enginedomain.DeployVersion{FlowID: flowID, Environment: "production", Version: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ec.ApproveDeployment(ctx, checker, flowID, requestID, "reviewed"); err != nil {
		t.Fatal(err)
	}
	refused := decide()
	if refused.Status != enginedomain.StatusFailed || !strings.Contains(refused.Error, "serves the sandbox only") {
		t.Fatalf("a production decision on an unbound connector: status=%s err=%q", refused.Status, refused.Error)
	}
}
