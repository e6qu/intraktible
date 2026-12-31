// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/platform/identity"
)

// ErrUngovernedAgent refuses to put a flow version live outside the sandbox
// while one of its AI nodes would run an agent nothing reviewed. A version that
// is already live keeps serving, and an environment can still be rolled back to
// a version that was live in it.
var ErrUngovernedAgent = errors.New("decision-engine: an AI node would run an agent nothing reviewed")

// AgentReleases reports the release of a governed agent template deployed in an
// environment, failing when the template has none there. The engine never
// imports agent governance; the composition root supplies the adapter.
type AgentReleases interface {
	DeployedRelease(ctx context.Context, id identity.Identity, template, environment string) (int, error)
}

// WithAgentReleases supplies the lookup a version's governed AI nodes are checked
// against before the version goes live. Without it, a version with such a node
// is refused outside the sandbox.
func (h *Handler) WithAgentReleases(p AgentReleases) *Handler {
	h.agentReleases = p
	return h
}

// RequireGovernedAgents checks that every AI node of a published flow version
// can run in environment: outside the sandbox each must name a governed agent
// template with a release deployed there.
func (h *Handler) RequireGovernedAgents(
	ctx context.Context,
	id identity.Identity,
	flowID string,
	version int,
	environment string,
) error {
	if domain.Environment(environment) == domain.EnvSandbox {
		return nil
	}
	graph, err := h.publishedGraph(ctx, id, flowID, version)
	if err != nil {
		return err
	}
	specs, err := domain.AISpecs(graph)
	if err != nil {
		return err
	}
	for _, spec := range specs {
		if !spec.Governed() {
			return fmt.Errorf(
				"%w: version %d of flow %q cannot go live in %s because AI node %q runs agent %q from the drafting registry, which serves the sandbox only; publish a version whose node names a governed agent template with a release deployed in %s",
				ErrUngovernedAgent, version, flowID, environment, spec.NodeID, spec.Agent, environment,
			)
		}
		if h.agentReleases == nil {
			return fmt.Errorf(
				"%w: version %d of flow %q cannot go live in %s because AI node %q names governed agent template %q and agent governance is not running here",
				ErrUngovernedAgent, version, flowID, environment, spec.NodeID, spec.Template,
			)
		}
		if _, err := h.agentReleases.DeployedRelease(ctx, id, spec.Template, environment); err != nil {
			return fmt.Errorf(
				"%w: version %d of flow %q cannot go live in %s because of AI node %q: %w",
				ErrUngovernedAgent, version, flowID, environment, spec.NodeID, err,
			)
		}
	}
	return nil
}

// publishedGraph reads the executable graph of one published flow version.
func (h *Handler) publishedGraph(
	ctx context.Context,
	id identity.Identity,
	flowID string,
	version int,
) (events.Graph, error) {
	evs, err := h.log.ReadTenantStream(ctx, id.Org, id.Workspace, events.StreamFlows, 0)
	if err != nil {
		return events.Graph{}, err
	}
	for _, e := range evs {
		if e.Stream != events.StreamFlows || e.Org != id.Org || e.Workspace != id.Workspace ||
			e.Type != events.TypeFlowVersionPublished {
			continue
		}
		var p events.FlowVersionPublished
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			return events.Graph{}, fmt.Errorf("decision-engine: decode published seq %d: %w", e.Seq, err)
		}
		if p.FlowID == flowID && p.Version == version {
			return p.Graph, nil
		}
	}
	return events.Graph{}, fmt.Errorf("decision-engine: flow %q has no published version %d", flowID, version)
}
