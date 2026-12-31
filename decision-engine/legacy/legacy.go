// SPDX-License-Identifier: AGPL-3.0-or-later

// Package legacy lists what a workspace still runs on a path that has been
// retired. Retiring a path stops nothing that is already live and changes no
// recorded decision; the stricter rule applies the next time the thing is
// deployed or approved. This list is how an owner finds out before that
// moment: each entry says what keeps working, what the next step will be
// refused, and what to do instead. It is a read over the projections and
// records nothing.
package legacy

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/e6qu/intraktible/decision-engine/domain"
	"github.com/e6qu/intraktible/decision-engine/experiments"
	"github.com/e6qu/intraktible/decision-engine/flows"
	"github.com/e6qu/intraktible/decision-engine/models"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// Kind is the retired path an entry depends on.
type Kind string

const (
	// KindSplit is a deployment that sends a percentage of traffic to a second
	// version. Governed experiments replaced it.
	KindSplit Kind = "deployment_split"
	// KindRegistryAgent is a flow version serving outside the sandbox whose AI
	// node runs a registry draft. Governed agent releases replaced it.
	KindRegistryAgent Kind = "registry_agent"
	// KindModelWithoutLineage is a model on the path to production with nothing
	// recording where it came from. Training jobs and signed artifacts replaced it.
	KindModelWithoutLineage Kind = "model_without_lineage"
)

// Serving is how a flow version takes traffic in an environment.
type Serving string

const (
	ServingLive       Serving = "live"
	ServingChallenger Serving = "challenger"
	ServingShadow     Serving = "shadow"
	ServingArm        Serving = "experiment_arm"
)

// Item is one thing that depends on a retired path.
type Item struct {
	Kind Kind `json:"kind"`
	// Owner is who published the flow version or defined the model.
	Owner       string  `json:"owner,omitempty"`
	FlowID      string  `json:"flow_id,omitempty"`
	FlowName    string  `json:"flow_name,omitempty"`
	Environment string  `json:"environment,omitempty"`
	Version     int     `json:"version,omitempty"`
	Serving     Serving `json:"serving,omitempty"`

	ChallengerVersion int `json:"challenger_version,omitempty"`
	ChallengerPct     int `json:"challenger_pct,omitempty"`

	NodeID       string `json:"node_id,omitempty"`
	Agent        string `json:"agent,omitempty"`
	AgentVersion int    `json:"agent_version,omitempty"`
	ExperimentID string `json:"experiment_id,omitempty"`

	Model        string `json:"model,omitempty"`
	ModelVersion int    `json:"model_version,omitempty"`
	// Pending is set for a model whose approval request is still open.
	Pending bool `json:"pending,omitempty"`

	// Keeps says what goes on working, Stops what will be refused, and Step
	// what to do instead.
	Keeps string `json:"keeps"`
	Stops string `json:"stops"`
	Step  string `json:"step"`
}

// List returns the tenant's dependencies on retired paths: flows first, by
// name and environment, then models by name.
func List(ctx context.Context, s store.Store, id identity.Identity) ([]Item, error) {
	if err := id.Valid(); err != nil {
		return nil, err
	}
	flowViews, err := flows.List(ctx, s, id)
	if err != nil {
		return nil, err
	}
	trials, err := experiments.List(ctx, s, id)
	if err != nil {
		return nil, err
	}
	modelViews, err := models.List(ctx, s, id)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(flowViews, func(i, j int) bool { return flowViews[i].Name < flowViews[j].Name })
	sort.SliceStable(modelViews, func(i, j int) bool { return modelViews[i].Name < modelViews[j].Name })
	items := []Item{}
	for _, flow := range flowViews {
		found, err := flowItems(flow, trials)
		if err != nil {
			return nil, err
		}
		items = append(items, found...)
	}
	for _, model := range modelViews {
		if item, depends := modelItem(model); depends {
			items = append(items, item)
		}
	}
	return items, nil
}

// served is one version taking traffic in an environment.
type served struct {
	version      int
	as           Serving
	experimentID string
}

func flowItems(flow flows.FlowView, trials []experiments.View) ([]Item, error) {
	var items []Item
	for _, environment := range domain.PromotionOrder {
		if environment == domain.EnvSandbox {
			continue
		}
		env := string(environment)
		deployment, live := flow.Deployments[env]
		var serving []served
		if live {
			serving = append(serving, served{version: deployment.Version, as: ServingLive})
			if deployment.ChallengerVersion > 0 {
				serving = append(serving, served{version: deployment.ChallengerVersion, as: ServingChallenger})
				items = append(items, splitItem(flow, env, deployment))
			}
		}
		if shadow := flow.Shadows[env]; shadow > 0 {
			serving = append(serving, served{version: shadow, as: ServingShadow})
		}
		for _, trial := range trials {
			if trial.Spec.FlowID != flow.FlowID || trial.Spec.Environment != env ||
				(trial.State != experiments.StateRunning && trial.State != experiments.StatePaused) {
				continue
			}
			for _, arm := range trial.Spec.Arms {
				if arm.Kind != experiments.ArmChampion {
					serving = append(serving, served{
						version: arm.Version, as: ServingArm, experimentID: trial.ExperimentID,
					})
				}
			}
		}
		seen := map[int]bool{}
		for _, entry := range serving {
			if seen[entry.version] {
				continue
			}
			seen[entry.version] = true
			found, err := agentItems(flow, env, entry)
			if err != nil {
				return nil, err
			}
			items = append(items, found...)
		}
	}
	return items, nil
}

func splitItem(flow flows.FlowView, environment string, deployment flows.DeploymentView) Item {
	return Item{
		Kind: KindSplit, Owner: publisher(flow, deployment.Version),
		FlowID: flow.FlowID, FlowName: flow.Name, Environment: environment,
		Version: deployment.Version, Serving: ServingLive,
		ChallengerVersion: deployment.ChallengerVersion, ChallengerPct: deployment.ChallengerPct,
		Keeps: fmt.Sprintf(
			"Version %d keeps receiving %d%% of %s traffic beside version %d, and every decision already recorded replays unchanged.",
			deployment.ChallengerVersion, deployment.ChallengerPct, environment, deployment.Version,
		),
		Stops: fmt.Sprintf(
			"The split ends the next time %s is deployed: a deployment carries one version, and a request that names a challenger is refused.",
			environment,
		),
		Step: fmt.Sprintf(
			"Start an experiment on this flow in %s with version %d as the champion and version %d as a challenger arm, then deploy version %d on its own.",
			environment, deployment.Version, deployment.ChallengerVersion, deployment.Version,
		),
	}
}

func agentItems(flow flows.FlowView, environment string, entry served) ([]Item, error) {
	index := slices.IndexFunc(flow.Versions, func(v flows.VersionView) bool { return v.Version == entry.version })
	if index < 0 {
		return nil, fmt.Errorf(
			"legacy: flow %q serves version %d in %s, which it never published",
			flow.FlowID, entry.version, environment,
		)
	}
	specs, err := domain.AISpecs(flow.Versions[index].Graph)
	if err != nil {
		return nil, fmt.Errorf("legacy: flow %q version %d: %w", flow.FlowID, entry.version, err)
	}
	var items []Item
	for _, spec := range specs {
		if spec.Governed() {
			continue
		}
		items = append(items, Item{
			Kind: KindRegistryAgent, Owner: flow.Versions[index].PublishedBy,
			FlowID: flow.FlowID, FlowName: flow.Name, Environment: environment,
			Version: entry.version, Serving: entry.as, ExperimentID: entry.experimentID,
			NodeID: spec.NodeID, Agent: spec.Agent, AgentVersion: spec.Version,
			Keeps: fmt.Sprintf(
				"Version %d keeps running the registry agent %q at its pinned version in %s, and can be rolled back to.",
				entry.version, spec.Agent, environment,
			),
			Stops: fmt.Sprintf(
				"No version whose node %q names a registry agent can go live outside the sandbox again: not by deployment, promotion, approval, schedule, shadow, or as an experiment arm.",
				spec.NodeID,
			),
			Step: fmt.Sprintf(
				"Release %q as a governed agent, have the release evaluated, reviewed, and deployed in %s, then publish a version whose node %q names the template and deploy it.",
				spec.Agent, environment, spec.NodeID,
			),
		})
	}
	return items, nil
}

func publisher(flow flows.FlowView, version int) string {
	for _, v := range flow.Versions {
		if v.Version == version {
			return v.PublishedBy
		}
	}
	return ""
}

func modelItem(model models.ModelView) (Item, bool) {
	if model.Lineage != nil || model.Source != nil || model.RetiredVersion == model.Version {
		return Item{}, false
	}
	const step = "Train the model with a governed training job, or publish its spec as a signed artifact and define the model from that; then have the new version validated and approved."
	base := Item{
		Kind: KindModelWithoutLineage, Owner: model.Owner,
		Model: model.Name, ModelVersion: model.Version, Step: step,
	}
	switch {
	case model.ApprovedVersion == model.Version:
		base.Keeps = fmt.Sprintf(
			"Version %d was approved before lineage was required and keeps serving every environment.",
			model.Version,
		)
		base.Stops = "The next version defined by hand, or fitted from a posted dataset, serves the sandbox only and cannot be approved."
		return base, true
	case model.Pending != nil && model.Pending.Version == model.Version:
		base.Pending = true
		base.Keeps = "Nothing is serving on this request: the version was defined by hand and runs in the sandbox."
		base.Stops = "The open approval request cannot be approved. It can be rejected."
		return base, true
	default:
		return Item{}, false
	}
}
