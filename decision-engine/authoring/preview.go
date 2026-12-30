// SPDX-License-Identifier: AGPL-3.0-or-later

package authoring

import (
	"context"
	"encoding/json"

	"github.com/e6qu/intraktible/decision-engine/events"
	"github.com/e6qu/intraktible/platform/identity"
)

// ImportPreview is what importing a canonical flow would propose against the
// workspace's flow of the same slug, without writing anything.
type ImportPreview struct {
	FlowID string `json:"flow_id,omitempty"`
	// Exists reports that a flow with the slug exists in the workspace.
	Exists bool `json:"exists"`
	// BaseVersion is that flow's latest published version (0 when it has none).
	BaseVersion int `json:"base_version"`
	// Proposed are the semantic differences from the published version to the
	// canonical source: what a reviewer of the import's changeset would see.
	Proposed []Difference `json:"proposed"`
}

// canonicalComparison is a canonical source placed beside the workspace's
// published flow of the same slug.
type canonicalComparison struct {
	flowID       string
	exists       bool
	latest       int
	published    flowVersionAggregate
	graph        events.Graph
	inputSchema  json.RawMessage
	dependencies []events.FlowDependency
}

func (h *Handler) compareCanonical(ctx context.Context, id identity.Identity, asset CanonicalFlow) (canonicalComparison, error) {
	if err := id.Valid(); err != nil {
		return canonicalComparison{}, err
	}
	normalized, err := NormalizeCanonicalFlow(asset)
	if err != nil {
		return canonicalComparison{}, err
	}
	catalog, err := h.foldComponents(ctx, id)
	if err != nil {
		return canonicalComparison{}, err
	}
	graph, _, err := workspaceComponentReferences(normalized.Graph, catalog.bySlug)
	if err != nil {
		return canonicalComparison{}, err
	}
	_, dependencies, err := Compile(graph, catalog)
	if err != nil {
		return canonicalComparison{}, err
	}
	out := canonicalComparison{graph: graph, inputSchema: normalized.InputSchema, dependencies: dependencies}
	out.flowID, out.latest, out.exists, err = h.foldFlowBySlug(ctx, id, normalized.Slug)
	if err != nil || out.latest == 0 {
		return out, err
	}
	flow, _, err := h.foldFlow(ctx, id, out.flowID)
	if err != nil {
		return canonicalComparison{}, err
	}
	out.published = flow.versions[out.latest]
	if len(out.published.sourceGraph.Nodes) > 0 {
		// The authored source is what a canonical document is comparable to;
		// the compiled graph has its reusable components expanded.
		out.published.graph = out.published.sourceGraph
	}
	return out, nil
}

// PreviewCanonicalImport reports what importing asset would propose.
func (h *Handler) PreviewCanonicalImport(ctx context.Context, id identity.Identity, asset CanonicalFlow) (ImportPreview, error) {
	c, err := h.compareCanonical(ctx, id, asset)
	if err != nil {
		return ImportPreview{}, err
	}
	proposed, err := SemanticChangeSetDiff(
		c.published.graph, c.published.inputSchema, c.published.dependencies,
		c.graph, c.inputSchema, c.dependencies,
	)
	if err != nil {
		return ImportPreview{}, err
	}
	return ImportPreview{FlowID: c.flowID, Exists: c.exists, BaseVersion: c.latest, Proposed: proposed}, nil
}

// DriftFromCanonical reports how the workspace's published flow has moved away
// from a canonical source it was once imported from: the differences from the
// source to the published version. published is false when the flow has no
// published version, in which case there is nothing to have drifted.
func (h *Handler) DriftFromCanonical(ctx context.Context, id identity.Identity, asset CanonicalFlow) (drift []Difference, published bool, err error) {
	c, err := h.compareCanonical(ctx, id, asset)
	if err != nil || c.latest == 0 {
		return nil, false, err
	}
	drift, err = SemanticChangeSetDiff(
		c.graph, c.inputSchema, c.dependencies,
		c.published.graph, c.published.inputSchema, c.published.dependencies,
	)
	return drift, true, err
}
