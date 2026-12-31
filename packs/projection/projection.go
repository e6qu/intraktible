// SPDX-License-Identifier: AGPL-3.0-or-later

// Package projection folds solution-pack events into the pack read model.
package projection

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/e6qu/intraktible/decision-engine/authoring"
	"github.com/e6qu/intraktible/packs/command"
	"github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/packs/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
)

// CollectionPacks stores one document per pack name per workspace.
const CollectionPacks = "packs"

// FlowSummary names one flow a pack version bundles.
type FlowSummary struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	// NodeTypes are the distinct node types the flow uses, sorted.
	NodeTypes []string `json:"node_types"`
}

// VersionView is one registered version of a pack, without its flow sources.
type VersionView struct {
	Version      int                 `json:"version"`
	Title        string              `json:"title"`
	Description  string              `json:"description"`
	Origin       domain.Origin       `json:"origin"`
	Publisher    string              `json:"publisher,omitempty"`
	Digest       string              `json:"digest"`
	Flows        []FlowSummary       `json:"flows"`
	Dependencies []domain.Dependency `json:"dependencies,omitempty"`
	UpgradeFrom  []int               `json:"upgrade_from,omitempty"`
	DefinedBy    string              `json:"defined_by"`
	DefinedAt    time.Time           `json:"defined_at"`
}

// Transition is one lifecycle step of a pack in the workspace.
type Transition struct {
	Kind        string    `json:"kind"` // installed, upgraded, rolled_back, retired
	FromVersion int       `json:"from_version,omitempty"`
	ToVersion   int       `json:"to_version,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	By          string    `json:"by"`
	At          time.Time `json:"at"`
}

// PackView is one pack in a workspace: its registered versions, the version
// installed, and what the latest application of it proposed.
type PackView struct {
	Org       string        `json:"org"`
	Workspace string        `json:"workspace"`
	Name      string        `json:"name"`
	Versions  []VersionView `json:"versions"`
	// Installed is the installed version, 0 when the pack is not installed.
	Installed int `json:"installed"`
	// Changes are the authoring objects the latest application produced, one
	// per flow. They are proposals; see each changeset for whether it was
	// approved and published.
	Changes   []events.Change `json:"changes"`
	History   []Transition    `json:"history"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// CatalogEntry is one first-party pack as the catalog lists it.
type CatalogEntry struct {
	Name        string        `json:"name"`
	Version     int           `json:"version"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Flows       []FlowSummary `json:"flows"`
}

// ChangeStatus is one proposed flow with where its changeset stands now.
type ChangeStatus struct {
	events.Change
	// ChangeSetState is the changeset's state in governed authoring. It is
	// absent for a flow that needed no proposal.
	ChangeSetState   authoring.ChangeSetState `json:"changeset_state,omitempty"`
	PublishedVersion int                      `json:"published_version,omitempty"`
}

// PackStatus is a pack with the current state of what it proposed.
type PackStatus struct {
	PackView
	Changes []ChangeStatus `json:"changes"`
}

// Summarize reduces a manifest to what a listing shows.
func Summarize(manifest domain.Manifest) ([]FlowSummary, error) {
	flows, err := command.FlowsOf(manifest)
	if err != nil {
		return nil, err
	}
	out := make([]FlowSummary, 0, len(flows))
	for _, flow := range flows {
		seen := map[string]bool{}
		types := []string{}
		for _, node := range flow.Graph.Nodes {
			if t := string(node.Type); !seen[t] {
				seen[t] = true
				types = append(types, t)
			}
		}
		sort.Strings(types)
		out = append(out, FlowSummary{Slug: flow.Slug, Name: flow.Name, NodeTypes: types})
	}
	return out, nil
}

// Projector folds solution-pack lifecycle events into read models.
type Projector struct{}

// Name identifies the projector.
func (Projector) Name() string { return "packs" }

// Collections lists the store collections this projector owns (reset on rebuild).
func (Projector) Collections() []string { return []string{CollectionPacks} }

// Apply folds one pack event into the read models.
func (Projector) Apply(ctx context.Context, envelope eventlog.Envelope, st store.Store) error {
	if envelope.Stream != events.StreamPacks {
		return nil
	}
	moved := func(name string, t Transition, changes []events.Change) error {
		t.By, t.At = envelope.Actor, envelope.Time
		return mutate(ctx, st, envelope, name, func(v *PackView) {
			v.Installed = t.ToVersion
			v.Changes = changes
			v.History = append(v.History, t)
		})
	}
	switch envelope.Type {
	case events.TypePackDefined:
		var p events.Defined
		if err := decode(envelope, &p); err != nil {
			return err
		}
		flows, err := Summarize(p.Manifest)
		if err != nil {
			return fmt.Errorf("packs projection: %s seq %d: %w", envelope.Type, envelope.Seq, err)
		}
		return mutate(ctx, st, envelope, p.Manifest.Name, func(v *PackView) {
			v.Versions = append(v.Versions, VersionView{
				Version: p.Manifest.Version, Title: p.Manifest.Title, Description: p.Manifest.Description,
				Origin: p.Origin, Publisher: p.Publisher, Digest: p.Digest, Flows: flows,
				Dependencies: p.Manifest.Dependencies, UpgradeFrom: p.Manifest.UpgradeFrom,
				DefinedBy: envelope.Actor, DefinedAt: envelope.Time,
			})
			sort.Slice(v.Versions, func(i, j int) bool { return v.Versions[i].Version < v.Versions[j].Version })
		})
	case events.TypePackInstalled:
		var p events.Installed
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return moved(p.Name, Transition{Kind: "installed", ToVersion: p.Version}, p.Changes)
	case events.TypePackUpgraded:
		var p events.Upgraded
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return moved(p.Name, Transition{Kind: "upgraded", FromVersion: p.FromVersion, ToVersion: p.ToVersion}, p.Changes)
	case events.TypePackRolledBack:
		var p events.RolledBack
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return moved(p.Name, Transition{Kind: "rolled_back", FromVersion: p.FromVersion, ToVersion: p.ToVersion}, p.Changes)
	case events.TypePackRetired:
		var p events.Retired
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return moved(p.Name, Transition{Kind: "retired", FromVersion: p.Version, Reason: p.Reason}, []events.Change{})
	default:
		return nil
	}
}

func mutate(ctx context.Context, st store.Store, envelope eventlog.Envelope, name string, change func(*PackView)) error {
	key := store.Key(envelope.Org, envelope.Workspace, name)
	view, found, err := store.GetDoc[PackView](ctx, st, CollectionPacks, key)
	if err != nil {
		return err
	}
	if !found {
		view = PackView{
			Org: envelope.Org, Workspace: envelope.Workspace, Name: name,
			Versions: []VersionView{}, Changes: []events.Change{}, History: []Transition{},
		}
	}
	change(&view)
	view.UpdatedAt = envelope.Time
	return store.PutDoc(ctx, st, CollectionPacks, key, view)
}

func decode(envelope eventlog.Envelope, payload any) error {
	if err := json.Unmarshal(envelope.Payload, payload); err != nil {
		return fmt.Errorf("packs projection: decode %s seq %d: %w", envelope.Type, envelope.Seq, err)
	}
	return nil
}

// List returns the workspace's packs, sorted by name.
func List(ctx context.Context, st store.Store, id identity.Identity) ([]PackView, error) {
	return store.QueryDocs(ctx, st, CollectionPacks, store.Key(id.Org, id.Workspace, ""), nil,
		func(a, b PackView) bool { return a.Name < b.Name })
}

// Read returns one pack.
func Read(ctx context.Context, st store.Store, id identity.Identity, name string) (PackView, bool, error) {
	return store.GetDoc[PackView](ctx, st, CollectionPacks, store.Key(id.Org, id.Workspace, name))
}
