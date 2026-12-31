// SPDX-License-Identifier: AGPL-3.0-or-later

package decisionengine_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/decision-engine/command"
	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/decision-engine/experiments"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/decision-engine/internal/flowtest"
	"github.com/e6qu/intraktible/decision-engine/legacy"
	"github.com/e6qu/intraktible/decision-engine/models"
	"github.com/e6qu/intraktible/decision-engine/preapproval"
	engineservice "github.com/e6qu/intraktible/decision-engine/service"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
)

// A workspace whose log was written before three paths were retired still
// serves on all of them. The list names each one with its owner and the step
// that replaces it, and an entry leaves the list when that step is taken.
func TestEveryDependencyOnARetiredPathIsListedUntilItsStepIsTaken(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "maker"}
	governed := &releases{deployed: map[string]int{"assess/staging": 1}}
	flowHandler := command.NewHandler(log).WithAgentReleases(governed)
	decideHandler := command.NewDecideHandler(log, st)
	engine := engineservice.New(flowHandler, decideHandler, preapproval.NewHandler(log), st)
	api := testutil.StartAPI(
		t, log, st, "test-key", id, engine.Routes,
		flows.Projector{}, models.Projector{}, experiments.Projector{},
	)
	listed := func() []legacy.Item {
		t.Helper()
		api.Settle(t)
		var out struct {
			Items []legacy.Item `json:"items"`
		}
		api.Request(t, http.MethodGet, "/v1/legacy-dependencies", nil, http.StatusOK, &out)
		return out.Items
	}
	kinds := func(items []legacy.Item) string {
		parts := make([]string, 0, len(items))
		for _, item := range items {
			parts = append(parts, string(item.Kind))
		}
		return strings.Join(parts, ",")
	}
	if items := listed(); len(items) != 0 {
		t.Fatalf("an empty workspace lists %v", items)
	}

	flow := func(slug, name string, graphs ...events.Graph) string {
		t.Helper()
		var created struct {
			FlowID string `json:"flow_id"`
		}
		api.Request(t, http.MethodPost, "/v1/flows",
			map[string]string{"slug": slug, "name": name}, http.StatusCreated, &created)
		for _, graph := range graphs {
			api.Request(t, http.MethodPost, "/v1/flows/"+created.FlowID+"/versions",
				map[string]any{"graph": graph}, http.StatusCreated, nil)
		}
		return created.FlowID
	}
	legacyActor := identity.Identity{Org: id.Org, Workspace: id.Workspace, Actor: "ava"}
	modelEvent := func(typ string, payload any) eventlog.Envelope {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return eventlog.Envelope{
			Org: id.Org, Workspace: id.Workspace, Actor: legacyActor.Actor,
			Stream: events.StreamModels, Type: typ,
			Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Payload: raw,
		}
	}
	spec := json.RawMessage(`{"kind":"logistic","intercept":0,"coefficients":{"x":1}}`)

	// What the log held before: a split in staging, a staging deployment whose
	// AI node runs a registry agent, a model approved with no lineage, and a
	// model whose approval request was left open.
	offers := flow("offers", "Offers", flowtest.ConstGraph("control"), flowtest.ConstGraph("treatment"))
	screening := flow("screening", "Screening", flowtest.PinnedAIGraph())
	for _, name := range []string{"served", "waiting"} {
		api.Request(t, http.MethodPost, "/v1/models",
			map[string]any{"name": name, "spec": spec}, http.StatusCreated, nil)
	}
	for _, e := range []eventlog.Envelope{
		flowtest.LegacySplit(legacyActor, offers, "staging", 1, 2, 25),
		flowtest.LegacyDeployment(legacyActor, screening, "staging", 1),
		modelEvent(events.TypeModelApprovalRequested,
			events.ModelApprovalRequested{RequestID: "old-1", Name: "served", Version: 1}),
		modelEvent(events.TypeModelApprovalApproved,
			events.ModelApprovalApproved{RequestID: "old-1", Name: "served", Version: 1}),
		modelEvent(events.TypeModelApprovalRequested,
			events.ModelApprovalRequested{RequestID: "old-2", Name: "waiting", Version: 1}),
	} {
		api.Append(t, e)
	}

	items := listed()
	if kinds(items) != "deployment_split,registry_agent,model_without_lineage,model_without_lineage" {
		t.Fatalf("listed kinds = %s\n%+v", kinds(items), items)
	}
	split, agent, served, waiting := items[0], items[1], items[2], items[3]
	if split.FlowID != offers || split.Environment != "staging" || split.Version != 1 ||
		split.ChallengerVersion != 2 || split.ChallengerPct != 25 || split.Owner != "maker" {
		t.Fatalf("split = %+v", split)
	}
	if agent.FlowID != screening || agent.Environment != "staging" || agent.Version != 1 ||
		agent.Serving != legacy.ServingLive || agent.NodeID != "a" || agent.Agent != "assess" ||
		agent.AgentVersion != 1 || agent.Owner != "maker" {
		t.Fatalf("registry agent = %+v", agent)
	}
	if served.Model != "served" || served.ModelVersion != 1 || served.Pending || served.Owner != "maker" {
		t.Fatalf("approved model = %+v", served)
	}
	if waiting.Model != "waiting" || !waiting.Pending {
		t.Fatalf("pending model = %+v", waiting)
	}
	for _, item := range items {
		if item.Keeps == "" || item.Stops == "" || item.Step == "" {
			t.Fatalf("an entry does not say what keeps working, what stops, and what to do: %+v", item)
		}
	}

	// A split's challenger running a registry agent is listed as well, and so
	// is a shadow.
	api.Request(t, http.MethodPost, "/v1/flows/"+screening+"/versions",
		map[string]any{"graph": flowtest.ConstGraph("plain")}, http.StatusCreated, nil)
	api.Append(t, flowtest.LegacySplit(legacyActor, screening, "staging", 2, 1, 10))
	items = listed()
	if kinds(items) != "deployment_split,deployment_split,registry_agent,model_without_lineage,model_without_lineage" ||
		items[2].Serving != legacy.ServingChallenger {
		t.Fatalf("after a split onto the registry-agent version: %s\n%+v", kinds(items), items)
	}

	// Each step, taken, removes its entry. The split: deploy one version.
	api.Request(t, http.MethodPost, "/v1/flows/"+offers+"/deployments",
		map[string]any{"environment": "staging", "version": 1}, http.StatusCreated, nil)
	// The registry agent: a version naming the governed template, deployed.
	api.Request(t, http.MethodPost, "/v1/flows/"+screening+"/versions",
		map[string]any{"graph": flowtest.GovernedAIGraph()}, http.StatusCreated, nil)
	api.Request(t, http.MethodPost, "/v1/flows/"+screening+"/deployments",
		map[string]any{"environment": "staging", "version": 3}, http.StatusCreated, nil)
	// The approved model: a version that records where it came from.
	api.Append(t, flowtest.ArtifactModel(id, "served", "artifact-1", spec))
	// The open request: rejected.
	api.Request(t, http.MethodPost, "/v1/models/waiting/reject",
		map[string]any{"request_id": "old-2", "reason": "Needs lineage."}, http.StatusOK, nil)
	if items := listed(); len(items) != 0 {
		t.Fatalf("entries remain after every step was taken: %s\n%+v", kinds(items), items)
	}
}
