// SPDX-License-Identifier: AGPL-3.0-or-later

// Package flowtest provides shared flow fixtures for decision-engine tests so
// the graph builders are defined once across the unit/integration/e2e layers.
package flowtest

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/e6qu/intraktible/decision-engine/events"
	modelingdomain "github.com/e6qu/intraktible/modeling/domain"
	modelingevents "github.com/e6qu/intraktible/modeling/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
)

// LegacySplit is the event a deployment recorded while it could still send a
// percentage of traffic to a second version. No command writes it any more; a
// test appends it to stand in for a log written before that was retired.
func LegacySplit(id identity.Identity, flowID, environment string, version, challenger, pct int) eventlog.Envelope {
	payload, err := json.Marshal(events.FlowVersionDeployed{
		FlowID: flowID, Environment: environment, Version: version,
		ChallengerVersion: challenger, ChallengerPct: pct,
	})
	if err != nil {
		panic(fmt.Sprintf("flowtest: marshal legacy split: %v", err))
	}
	return eventlog.Envelope{
		Org: id.Org, Workspace: id.Workspace, Actor: id.Actor,
		Stream: events.StreamFlows, Type: events.TypeFlowVersionDeployed,
		Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Payload: payload,
	}
}

// LegacyDeployment is the event a deployment recorded before a version's AI
// nodes had to name governed agents. No command writes it for such a version
// any more; a test appends it to stand in for a log written before then.
func LegacyDeployment(id identity.Identity, flowID, environment string, version int) eventlog.Envelope {
	return LegacySplit(id, flowID, environment, version, 0, 0)
}

// LegacySplitRequest is the request for such a deployment, left pending in a
// log written before the split was retired.
func LegacySplitRequest(id identity.Identity, requestID, flowID, environment string, version, challenger, pct int) eventlog.Envelope {
	payload, err := json.Marshal(events.DeploymentRequested{
		RequestID: requestID, FlowID: flowID, Environment: environment, Version: version,
		ChallengerVersion: challenger, ChallengerPct: pct,
	})
	if err != nil {
		panic(fmt.Sprintf("flowtest: marshal legacy split request: %v", err))
	}
	return eventlog.Envelope{
		Org: id.Org, Workspace: id.Workspace, Actor: id.Actor,
		Stream: events.StreamFlows, Type: events.TypeDeploymentRequested,
		Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Payload: payload,
	}
}

// ArtifactModel is the definition the modeling registry records when it reads
// a model's spec from a registered artifact. A decision-engine test that runs
// without that registry appends it to stand in for the registry's work.
func ArtifactModel(id identity.Identity, name, artifactID string, spec json.RawMessage) eventlog.Envelope {
	payload, err := json.Marshal(events.ModelDefined{
		Name: name, Spec: spec,
		Source: &events.ArtifactSource{
			ArtifactID: artifactID, ArtifactHash: strings.Repeat("a", 64), Publisher: "model-ci",
			StorageRef: "https://models.example.test/" + artifactID,
			CheckedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		},
	})
	if err != nil {
		panic(fmt.Sprintf("flowtest: marshal artifact model: %v", err))
	}
	return eventlog.Envelope{
		Org: id.Org, Workspace: id.Workspace, Actor: id.Actor,
		Stream: events.StreamModels, Type: events.TypeModelDefined,
		Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Payload: payload,
	}
}

// ArtifactPromoted is the modeling registry's record of an artifact reaching
// the stage, from the one before it.
func ArtifactPromoted(id identity.Identity, artifactID string, to modelingdomain.ArtifactStage) eventlog.Envelope {
	from := modelingdomain.ArtifactRegistered
	if to == modelingdomain.ArtifactProduction {
		from = modelingdomain.ArtifactValidated
	}
	payload, err := json.Marshal(modelingevents.ArtifactStageChanged{
		ArtifactID: artifactID, From: from, To: to, Reason: "review passed",
	})
	if err != nil {
		panic(fmt.Sprintf("flowtest: marshal artifact stage: %v", err))
	}
	return eventlog.Envelope{
		Org: id.Org, Workspace: id.Workspace, Actor: id.Actor,
		Stream: modelingevents.StreamModeling, Type: modelingevents.TypeArtifactStageChanged,
		Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Payload: payload,
	}
}

// FailingGraph is a valid graph whose Assignment references an undefined field,
// so every decision through it fails loudly at node "a".
func FailingGraph() events.Graph {
	return events.Graph{
		Nodes: []events.Node{
			{ID: "in", Type: events.NodeInput},
			{ID: "a", Type: events.NodeAssignment, Config: json.RawMessage(`{"assignments":[{"target":"y","expr":"undefined_field + 1"}]}`)},
			{ID: "out", Type: events.NodeOutput},
		},
		Edges: []events.Edge{{From: "in", To: "a"}, {From: "a", To: "out"}},
	}
}

// ConstGraph is a flow that outputs a constant {"decision": <value>}, used to
// tell which version ran in version-routing tests.
func ConstGraph(value string) events.Graph {
	cfg := json.RawMessage(fmt.Sprintf(`{"assignments":[{"target":"decision","expr":"'%s'"}]}`, value))
	return events.Graph{
		Nodes: []events.Node{
			{ID: "in", Type: events.NodeInput},
			{ID: "a", Type: events.NodeAssignment, Config: cfg},
			{ID: "out", Type: events.NodeOutput, Config: json.RawMessage(`{"fields":["decision"]}`)},
		},
		Edges: []events.Edge{{From: "in", To: "a"}, {From: "a", To: "out"}},
	}
}

// LinearGraph is a minimal valid flow: input -> rule -> output.
func LinearGraph() events.Graph {
	return events.Graph{
		Nodes: []events.Node{
			{ID: "in", Type: events.NodeInput},
			{ID: "r", Type: events.NodeRule},
			{ID: "out", Type: events.NodeOutput},
		},
		Edges: []events.Edge{{From: "in", To: "r"}, {From: "r", To: "out"}},
	}
}

// DecisionGraph is a small executable flow used by the decide/history tests:
// input -> assignment(score = fico + bonus) -> split(score >= 700) ->
// approve/decline -> output(decision, score).
func DecisionGraph() events.Graph {
	cfg := func(s string) json.RawMessage { return json.RawMessage(s) }
	return events.Graph{
		Nodes: []events.Node{
			{ID: "in", Type: events.NodeInput},
			{ID: "score", Type: events.NodeAssignment, Config: cfg(`{"assignments":[{"target":"score","expr":"fico + bonus"}]}`)},
			{ID: "s", Type: events.NodeSplit, Config: cfg(`{"condition":"score >= 700"}`)},
			{ID: "approve", Type: events.NodeAssignment, Config: cfg(`{"assignments":[{"target":"decision","expr":"'APPROVE'"}]}`)},
			{ID: "decline", Type: events.NodeAssignment, Config: cfg(`{"assignments":[{"target":"decision","expr":"'DECLINE'"}]}`)},
			{ID: "out", Type: events.NodeOutput, Config: cfg(`{"fields":["decision","score"]}`)},
		},
		Edges: []events.Edge{
			{From: "in", To: "score"},
			{From: "score", To: "s"},
			{From: "s", To: "approve", Branch: "yes"},
			{From: "s", To: "decline", Branch: "no"},
			{From: "approve", To: "out"},
			{From: "decline", To: "out"},
		},
	}
}

// tierBranch is the shared tail of the feature/connect fixtures: a split on cond
// into high/low assignments of `tier`, ending at an output of just `tier`. head is
// the node the input connects to and the split's predecessor.
func tierBranch(cond, head string) events.Graph {
	cfg := func(s string) json.RawMessage { return json.RawMessage(s) }
	return events.Graph{
		Nodes: []events.Node{
			{ID: "s", Type: events.NodeSplit, Config: cfg(`{"condition":"` + cond + `"}`)},
			{ID: "high", Type: events.NodeAssignment, Config: cfg(`{"assignments":[{"target":"tier","expr":"'high'"}]}`)},
			{ID: "low", Type: events.NodeAssignment, Config: cfg(`{"assignments":[{"target":"tier","expr":"'low'"}]}`)},
			{ID: "out", Type: events.NodeOutput, Config: cfg(`{"fields":["tier"]}`)},
		},
		Edges: []events.Edge{
			{From: head, To: "s"},
			{From: "s", To: "high", Branch: "yes"},
			{From: "s", To: "low", Branch: "no"},
			{From: "high", To: "out"},
			{From: "low", To: "out"},
		},
	}
}

// ConnectGraph is a flow that calls a connector then branches on its response:
// input -> connect(bureau) -> split(connect.bureau.score >= 50) -> high/low ->
// output(tier). The interpreter yields the connector when it reaches node c.
func ConnectGraph() events.Graph {
	g := tierBranch("connect.bureau.score >= 50", "c")
	g.Nodes = append([]events.Node{
		{ID: "in", Type: events.NodeInput},
		{ID: "c", Type: events.NodeConnect, Config: json.RawMessage(`{"connector":"bureau","output":"bureau"}`)},
	}, g.Nodes...)
	g.Edges = append([]events.Edge{{From: "in", To: "c"}}, g.Edges...)
	return g
}

// AIGraph is a flow that runs an agent then branches on its structured output:
// input -> ai(assess) -> split(ai.assess.score >= 50) -> high/low -> output(tier).
func AIGraph() events.Graph {
	g := tierBranch("ai.assess.score >= 50", "a")
	g.Nodes = append([]events.Node{
		{ID: "in", Type: events.NodeInput},
		{ID: "a", Type: events.NodeAI, Config: json.RawMessage(`{"agent":"assess","output":"assess"}`)},
	}, g.Nodes...)
	g.Edges = append([]events.Edge{{From: "in", To: "a"}}, g.Edges...)
	return g
}

// GovernedAIGraph is AIGraph with its AI node naming a governed agent template
// instead of an agent in the drafting registry.
func GovernedAIGraph() events.Graph {
	g := AIGraph()
	for i := range g.Nodes {
		if g.Nodes[i].Type == events.NodeAI {
			g.Nodes[i].Config = json.RawMessage(`{"template":"assess","output":"assess"}`)
		}
	}
	return g
}

// PinnedAIGraph is AIGraph with its registry agent pinned to version 1.
func PinnedAIGraph() events.Graph {
	g := AIGraph()
	for i := range g.Nodes {
		if g.Nodes[i].Type == events.NodeAI {
			g.Nodes[i].Config = json.RawMessage(`{"agent":"assess","version":1,"output":"assess"}`)
		}
	}
	return g
}

// PredictGraph is a flow that scores an input with a model then branches on the
// prediction: input -> predict(risk) -> split(predict.risk.probability >= 0.5) ->
// high/low -> output(tier). The interpreter yields the model at node p.
func PredictGraph() events.Graph {
	return predictBranch("predict.risk.probability >= 0.5")
}

// ScoredGraph is PredictGraph branching on the model's points instead: 600 or more
// is the high tier.
func ScoredGraph() events.Graph {
	return predictBranch("predict.risk.points >= 600")
}

func predictBranch(cond string) events.Graph {
	g := tierBranch(cond, "p")
	g.Nodes = append([]events.Node{
		{ID: "in", Type: events.NodeInput},
		{ID: "p", Type: events.NodePredict, Config: json.RawMessage(`{"model":"risk","output":"risk"}`)},
	}, g.Nodes...)
	g.Edges = append([]events.Edge{{From: "in", To: "p"}}, g.Edges...)
	return g
}

// FeatureGraph is a flow whose Split reads an injected Context Layer feature
// (features.txn_count_24h): input -> split(>= 3) -> high/low -> output(tier).
func FeatureGraph() events.Graph {
	g := tierBranch("features.txn_count_24h >= 3", "in")
	g.Nodes = append([]events.Node{{ID: "in", Type: events.NodeInput}}, g.Nodes...)
	return g
}

// ManualReviewGraph is a flow that always escalates: input -> manual_review (no
// sla_days, so the open path applies the default) -> output(decision). Used by the
// escalation/preview tests for the decision->case link and the MANUAL_REVIEW code.
func ManualReviewGraph() events.Graph {
	cfg := func(s string) json.RawMessage { return json.RawMessage(s) }
	return events.Graph{
		Nodes: []events.Node{
			{ID: "in", Type: events.NodeInput},
			{ID: "review", Type: events.NodeManualReview, Config: cfg(`{"company_name":"'Acme Corp'","case_type":"'aml'"}`)},
			{ID: "out", Type: events.NodeOutput, Config: cfg(`{"fields":["decision"]}`)},
		},
		Edges: []events.Edge{{From: "in", To: "review"}, {From: "review", To: "out"}},
	}
}
