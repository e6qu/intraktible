// SPDX-License-Identifier: AGPL-3.0-or-later

package decisionengine_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/decision-engine/command"
	"github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/decision-engine/internal/flowtest"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
)

// stubAgent is a fixed agent source returning canned JSON, proving the decide
// shell resolves a yielded AI effect without depending on the Agent Manager.
type stubAgent string

func (s stubAgent) RunAgent(_ context.Context, _ identity.Identity, _, _ string, _ int) (json.RawMessage, error) {
	return json.RawMessage(s), nil
}

type recordingAgent struct {
	versions []int
}

func (s *recordingAgent) RunAgent(_ context.Context, _ identity.Identity, _, _ string, version int) (json.RawMessage, error) {
	s.versions = append(s.versions, version)
	return json.RawMessage(`{"score":80}`), nil
}

func TestDecidePreResolvesAINode(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "caller"}
	st := store.NewMemory()
	publishFlow(t, ctx, log, st, id, "assess", "Assess", flowtest.AIGraph())

	// score 80 >= 50 -> high.
	dh := command.NewDecideHandler(log, st, command.WithAgents(stubAgent(`{"score":80}`)))
	res, err := dh.Decide(ctx, id, "assess", "sandbox", nil, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.StatusCompleted || res.Output["tier"] != "high" {
		t.Fatalf("want high, got %+v (%s)", res.Output, res.Error)
	}
}

func TestDecideAINodeWithoutProviderFailsLoudly(t *testing.T) {
	decideFailsWithoutProvider(t, "assess", flowtest.AIGraph())
}

// A flow that went live outside the sandbox before its AI nodes had to name
// governed agents keeps serving, under the rule it was deployed with: the
// registry agent must be pinned to a version.
func TestAFlowDeployedWithARegistryAgentKeepsServingItsPinnedVersion(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "caller"}
	st := store.NewMemory()
	h := command.NewHandler(log)
	flowID, _, err := h.CreateFlow(ctx, id, domain.CreateFlow{Slug: "assess", Name: "Assess"})
	if err != nil {
		t.Fatal(err)
	}
	for _, graph := range []events.Graph{flowtest.AIGraph(), flowtest.PinnedAIGraph()} {
		if _, _, _, err := h.PublishVersion(ctx, id, domain.PublishVersion{FlowID: flowID, Graph: graph}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := log.Append(ctx, flowtest.LegacyDeployment(id, flowID, "staging", 1)); err != nil {
		t.Fatal(err)
	}
	if err := projection.New(log, st, flows.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}

	agent := &recordingAgent{}
	dh := command.NewDecideHandler(log, st, command.WithAgents(agent))
	if _, err := dh.Decide(ctx, id, "assess", "staging", nil, command.EntityRef{}); !errors.Is(err, command.ErrBadRequest) {
		t.Fatalf("unversioned AI node outside the sandbox = %v, want bad request", err)
	}
	if _, err := dh.Preview(ctx, id, "assess", "staging", nil, command.EntityRef{}); !errors.Is(err, command.ErrBadRequest) {
		t.Fatalf("unversioned preview outside the sandbox = %v, want bad request", err)
	}
	if len(agent.versions) != 0 {
		t.Fatalf("provider was called before the version rule passed: %v", agent.versions)
	}

	if _, err := log.Append(ctx, flowtest.LegacyDeployment(id, flowID, "staging", 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := projection.New(log, st, flows.Projector{}).RebuildTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	res, err := dh.Decide(ctx, id, "assess", "staging", nil, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.StatusCompleted || len(agent.versions) != 1 || agent.versions[0] != 1 {
		t.Fatalf("result=%+v agent versions=%v, want completed with pinned v1", res, agent.versions)
	}

	// Staging can still be rolled back to the version that served it before.
	if _, err := h.Rollback(ctx, id, flowID, "staging"); err != nil {
		t.Fatalf("rollback to a version that was live: %v", err)
	}
}

// releases is a fixed governed-agent source: which release of a template serves
// each environment, and what it answers.
type releases struct {
	deployed map[string]int // "template/environment" -> release
	reply    string
	err      error
	calls    []domain.AgentCall
}

func (r *releases) DeployedRelease(_ context.Context, _ identity.Identity, template, environment string) (int, error) {
	release, ok := r.deployed[template+"/"+environment]
	if !ok {
		return 0, unknownRelease(template + " has no release deployed in " + environment)
	}
	return release, nil
}

func (r *releases) RunRelease(_ context.Context, _ identity.Identity, call domain.AgentCall) (json.RawMessage, error) {
	r.calls = append(r.calls, call)
	if r.err != nil {
		return nil, r.err
	}
	return json.RawMessage(r.reply), nil
}

type unknownRelease string

func (e unknownRelease) Error() string      { return string(e) }
func (unknownRelease) BadProviderRef() bool { return true }

func TestAnAINodeGoesLiveOnlyOnAGovernedRelease(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "maker"}
	checker := identity.Identity{Org: "demo", Workspace: "main", Actor: "checker"}
	st := store.NewMemory()
	governed := &releases{deployed: map[string]int{}, reply: `{"score":80}`}
	h := command.NewHandler(log).WithAgentReleases(governed)
	flowID, _, err := h.CreateFlow(ctx, id, domain.CreateFlow{Slug: "assess", Name: "Assess"})
	if err != nil {
		t.Fatal(err)
	}
	// v1 runs a pinned registry agent; v2 names a governed template.
	for _, graph := range []events.Graph{flowtest.PinnedAIGraph(), flowtest.GovernedAIGraph()} {
		if _, _, _, err := h.PublishVersion(ctx, id, domain.PublishVersion{FlowID: flowID, Graph: graph}); err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Hour)

	// Every way a version takes traffic outside the sandbox refuses the
	// registry agent, pinned or not.
	refusals := map[string]func(version int) error{
		"deploy to staging": func(version int) error {
			_, err := h.Deploy(ctx, id, domain.DeployVersion{FlowID: flowID, Environment: "staging", Version: version})
			return err
		},
		"request a production deployment": func(version int) error {
			_, _, err := h.RequestDeployment(ctx, id, domain.DeployVersion{FlowID: flowID, Environment: "production", Version: version})
			return err
		},
		"schedule a staging deployment": func(version int) error {
			_, _, err := h.ScheduleDeploy(ctx, id, flowID, "staging", version, later, nil)
			return err
		},
		"shadow in production": func(version int) error {
			_, err := h.SetShadow(ctx, id, domain.SetShadow{FlowID: flowID, Environment: "production", Version: version})
			return err
		},
	}
	for name, attempt := range refusals {
		if err := attempt(1); !errors.Is(err, command.ErrUngovernedAgent) || !strings.Contains(err.Error(), "drafting registry") {
			t.Fatalf("%s with a registry agent = %v, want the ungoverned-agent refusal", name, err)
		}
		// The governed version is refused too while its template has no release there.
		if err := attempt(2); !errors.Is(err, command.ErrUngovernedAgent) || !strings.Contains(err.Error(), "no release deployed") {
			t.Fatalf("%s with an undeployed template = %v, want the ungoverned-agent refusal", name, err)
		}
	}
	// The sandbox is where a registry agent is drafted.
	if _, err := h.Deploy(ctx, id, domain.DeployVersion{FlowID: flowID, Environment: "sandbox", Version: 1}); err != nil {
		t.Fatalf("sandbox deploy of a registry agent: %v", err)
	}

	// With release 3 deployed in staging, the governed version goes live there
	// and nowhere else.
	governed.deployed["assess/staging"] = 3
	if _, err := h.Deploy(ctx, id, domain.DeployVersion{FlowID: flowID, Environment: "staging", Version: 2}); err != nil {
		t.Fatalf("deploy with a governed release: %v", err)
	}
	if _, _, err := h.RequestDeployment(ctx, id, domain.DeployVersion{FlowID: flowID, Environment: "production", Version: 2}); !errors.Is(err, command.ErrUngovernedAgent) {
		t.Fatalf("production request without a production release = %v, want refusal", err)
	}

	// A request raised while the release was deployed is checked again when it
	// is approved: the release was withdrawn in between.
	governed.deployed["assess/production"] = 3
	reqID, _, err := h.RequestDeployment(ctx, id, domain.DeployVersion{FlowID: flowID, Environment: "production", Version: 2})
	if err != nil {
		t.Fatal(err)
	}
	delete(governed.deployed, "assess/production")
	if _, err := h.ApproveDeployment(ctx, checker, flowID, reqID, "looks good"); !errors.Is(err, command.ErrUngovernedAgent) {
		t.Fatalf("approval after the release was withdrawn = %v, want refusal", err)
	}

	// Without agent governance running, nothing vouches for the template.
	if _, err := command.NewHandler(log).Deploy(ctx, id, domain.DeployVersion{FlowID: flowID, Environment: "staging", Version: 2}); !errors.Is(err, command.ErrUngovernedAgent) {
		t.Fatalf("deploy without agent governance = %v, want refusal", err)
	}

	// A decision in staging runs release 3 of the template with the node's input.
	if err := projection.New(log, st, flows.Projector{}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	registry := &recordingAgent{}
	dh := command.NewDecideHandler(log, st, command.WithAgents(registry), command.WithGovernedAgents(governed))
	res, err := dh.Decide(ctx, id, "assess", "staging", map[string]any{"amount": 10}, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.StatusCompleted || res.Output["tier"] != "high" {
		t.Fatalf("governed decision = %+v (%s), want the release's answer to pick the high tier", res.Output, res.Error)
	}
	if len(registry.versions) != 0 {
		t.Fatalf("the drafting registry was called for a governed node: %v", registry.versions)
	}
	if len(governed.calls) != 1 {
		t.Fatalf("release calls = %d, want 1", len(governed.calls))
	}
	call := governed.calls[0]
	if call.Template != "assess" || call.Release != 3 || call.Environment != "staging" || call.NodeID != "a" ||
		call.Input["amount"] != 10 {
		t.Fatalf("release call = %+v", call)
	}
	// The decision's own record names the template and the release that ran.
	requested := effectRequests(t, ctx, log, res.DecisionID)
	if len(requested) != 1 || !requested[0].Governed || requested[0].Reference != "assess" || requested[0].ProviderVersion != 3 {
		t.Fatalf("recorded effect = %+v, want governed template assess at release 3", requested)
	}

	// When the release stops serving, the decision fails; it does not fall
	// back to anything else.
	delete(governed.deployed, "assess/staging")
	if _, err := dh.Decide(ctx, id, "assess", "staging", nil, command.EntityRef{}); !errors.Is(err, command.ErrBadRequest) {
		t.Fatalf("decision with no deployed release = %v, want bad request", err)
	}
	governed.deployed["assess/staging"] = 3
	governed.err = errors.New("circuit breaker opened")
	res, err = dh.Decide(ctx, id, "assess", "staging", nil, command.EntityRef{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.StatusFailed || !strings.Contains(res.Error, "circuit breaker opened") {
		t.Fatalf("decision through a refused release = %s %q, want a failed decision naming the refusal", res.Status, res.Error)
	}
	if len(registry.versions) != 0 {
		t.Fatalf("the drafting registry was called after the release refused: %v", registry.versions)
	}
}

func effectRequests(t *testing.T, ctx context.Context, log eventlog.Log, decisionID string) []events.DecisionEffectRequested {
	t.Helper()
	all, err := log.ReadTenantStream(ctx, "demo", "main", events.StreamDecisions, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []events.DecisionEffectRequested
	for _, e := range all {
		if e.Type != events.TypeEffectRequested {
			continue
		}
		var p events.DecisionEffectRequested
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.DecisionID == decisionID {
			out = append(out, p)
		}
	}
	return out
}

func TestAnAINodeNamesExactlyOneThingToRun(t *testing.T) {
	for name, config := range map[string]string{
		"both an agent and a template": `{"agent":"assess","template":"assess","output":"assess"}`,
		"a version on a template":      `{"template":"assess","version":2,"output":"assess"}`,
		"neither":                      `{"output":"assess"}`,
	} {
		g := flowtest.AIGraph()
		for i := range g.Nodes {
			if g.Nodes[i].Type == events.NodeAI {
				g.Nodes[i].Config = json.RawMessage(config)
			}
		}
		if _, err := domain.AISpecs(g); err == nil {
			t.Fatalf("an AI node naming %s was accepted", name)
		}
	}
}
