// SPDX-License-Identifier: AGPL-3.0-or-later

// Package command implements the solution-pack lifecycle. Applying a pack
// version to a workspace runs each of its flows through governed authoring:
// a canonical import that becomes a draft, and a changeset opened and
// submitted for it. Nothing a pack carries is published by installing it.
package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/e6qu/intraktible/decision-engine/authoring"
	"github.com/e6qu/intraktible/packs/domain"
	"github.com/e6qu/intraktible/packs/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
)

// Authoring is the governed authoring surface a pack installs through.
type Authoring interface {
	ValidateCanonicalImport(context.Context, identity.Identity, authoring.CanonicalFlow, string) error
	ImportCanonicalFlow(context.Context, identity.Identity, authoring.CanonicalFlow, string) (authoring.ImportResult, error)
	PreviewCanonicalImport(context.Context, identity.Identity, authoring.CanonicalFlow) (authoring.ImportPreview, error)
	DriftFromCanonical(context.Context, identity.Identity, authoring.CanonicalFlow) ([]authoring.Difference, bool, error)
	CreateChangeSet(context.Context, identity.Identity, authoring.ChangeSetInput, string) (string, eventlog.Envelope, error)
	SubmitChangeSet(context.Context, identity.Identity, string) (eventlog.Envelope, error)
}

// Builtins is the set of first-party packs the binary ships.
type Builtins interface {
	Lookup(name string) (domain.Manifest, bool)
}

// Handler validates and applies solution-pack commands.
type Handler struct {
	log       eventlog.Log
	authoring Authoring
	trust     domain.TrustStore
	builtins  Builtins
	now       func() time.Time
	mu        sync.Mutex
}

// NewHandler constructs a Handler with the system clock.
func NewHandler(log eventlog.Log, through Authoring, trust domain.TrustStore, builtins Builtins) *Handler {
	return &Handler{
		log: log, authoring: through, trust: trust, builtins: builtins,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// WithNow overrides the command clock for deterministic tests and seed builds.
func (h *Handler) WithNow(now func() time.Time) *Handler {
	h.now = now
	return h
}

// Trusted lists the publishers whose packs this deployment accepts.
func (h *Handler) Trusted() []domain.TrustedPublisher { return h.trust.Publishers() }

// packState is one pack folded from the log.
type packState struct {
	versions  map[int]events.Defined
	installed int // 0 = not installed
	// transitions counts the install, upgrade, rollback and retire events folded
	// so far. The next transition claims this number, so two commands that both
	// decided from the same state cannot both be recorded, and each application
	// of a version gets import keys of its own.
	transitions int
}

// fold folds every pack in the caller's organization and workspace.
func (h *Handler) fold(ctx context.Context, id identity.Identity) (map[string]*packState, error) {
	if err := id.Valid(); err != nil {
		return nil, err
	}
	envelopes, err := h.log.ReadTenantStream(ctx, id.Org, id.Workspace, events.StreamPacks, 0)
	if err != nil {
		return nil, err
	}
	packs := map[string]*packState{}
	state := func(name string) *packState {
		if packs[name] == nil {
			packs[name] = &packState{versions: map[int]events.Defined{}}
		}
		return packs[name]
	}
	moved := func(name string, version int) {
		s := state(name)
		s.installed = version
		s.transitions++
	}
	for _, e := range envelopes {
		switch e.Type {
		case events.TypePackDefined:
			var p events.Defined
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			state(p.Manifest.Name).versions[p.Manifest.Version] = p
		case events.TypePackInstalled:
			var p events.Installed
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			moved(p.Name, p.Version)
		case events.TypePackUpgraded:
			var p events.Upgraded
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			moved(p.Name, p.ToVersion)
		case events.TypePackRolledBack:
			var p events.RolledBack
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			moved(p.Name, p.ToVersion)
		case events.TypePackRetired:
			var p events.Retired
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			moved(p.Name, 0)
		}
	}
	return packs, nil
}

// flowOf reads a flow artifact's canonical source. Its slug is the artifact's
// id, so what a manifest lists is what it installs.
func flowOf(artifact domain.Artifact) (authoring.CanonicalFlow, error) {
	flow, err := authoring.DecodeCanonicalFlow(artifact.Content)
	if err != nil {
		return authoring.CanonicalFlow{}, fmt.Errorf("packs: artifact %q: %w", artifact.ID, err)
	}
	if flow.Slug != artifact.ID {
		return authoring.CanonicalFlow{}, fmt.Errorf("packs: artifact %q holds the flow %q", artifact.ID, flow.Slug)
	}
	return flow, nil
}

// FlowsOf reads every flow of a manifest, in manifest order.
func FlowsOf(manifest domain.Manifest) ([]authoring.CanonicalFlow, error) {
	flows := make([]authoring.CanonicalFlow, 0, len(manifest.Artifacts))
	for _, artifact := range manifest.Artifacts {
		flow, err := flowOf(artifact)
		if err != nil {
			return nil, err
		}
		flows = append(flows, flow)
	}
	return flows, nil
}

// DefineBuiltin registers the first-party pack with the name in the workspace
// and returns its version. Registering it again is the same registration.
func (h *Handler) DefineBuiltin(ctx context.Context, id identity.Identity, name string) (int, eventlog.Envelope, error) {
	manifest, ok := h.builtins.Lookup(name)
	if !ok {
		return 0, eventlog.Envelope{}, fmt.Errorf("packs: no first-party pack is named %q", name)
	}
	e, err := h.define(ctx, id, events.Defined{Manifest: manifest, Origin: domain.OriginBuiltin})
	return manifest.Version, e, err
}

// DefineSigned registers a published pack version. The signature must verify
// against a key the operator configured for the named publisher.
func (h *Handler) DefineSigned(ctx context.Context, id identity.Identity, signed domain.Signed) (domain.Manifest, eventlog.Envelope, error) {
	manifest, err := h.trust.Verify(signed)
	if err != nil {
		return domain.Manifest{}, eventlog.Envelope{}, err
	}
	if _, reserved := h.builtins.Lookup(manifest.Name); reserved {
		return domain.Manifest{}, eventlog.Envelope{}, fmt.Errorf("packs: the name %q belongs to a first-party pack", manifest.Name)
	}
	e, err := h.define(ctx, id, events.Defined{
		Manifest: manifest, Origin: domain.OriginPublished,
		Publisher: signed.Publisher, Signature: signed.Signature,
	})
	return manifest, e, err
}

// define records a version once. A version already registered with the same
// content is left as it is and returns no event; one registered with other
// content is refused, since a version's content never changes.
func (h *Handler) define(ctx context.Context, id identity.Identity, defined events.Defined) (eventlog.Envelope, error) {
	manifest := defined.Manifest
	if err := manifest.Validate(); err != nil {
		return eventlog.Envelope{}, err
	}
	if _, err := FlowsOf(manifest); err != nil {
		return eventlog.Envelope{}, err
	}
	digest, err := manifest.Digest()
	if err != nil {
		return eventlog.Envelope{}, err
	}
	defined.Digest = digest
	h.mu.Lock()
	defer h.mu.Unlock()
	registered := func() (bool, error) {
		packs, err := h.fold(ctx, id)
		if err != nil {
			return false, err
		}
		state := packs[manifest.Name]
		if state == nil {
			return false, nil
		}
		prior, ok := state.versions[manifest.Version]
		if !ok {
			return false, nil
		}
		if prior.Digest != digest {
			return true, fmt.Errorf(
				"packs: version %d of pack %q is already registered with different content", manifest.Version, manifest.Name,
			)
		}
		return true, nil
	}
	if found, err := registered(); err != nil || found {
		return eventlog.Envelope{}, err
	}
	e, err := eventlog.AppendClaim(ctx, h.log, id, events.StreamPacks, events.TypePackDefined, h.now(), defined,
		fmt.Sprintf("packs.define\x00%s\x00%d", manifest.Name, manifest.Version))
	if errors.Is(err, eventlog.ErrConflict) {
		// Another replica registered this version first; it stands if it is the same.
		_, err := registered()
		return eventlog.Envelope{}, err
	}
	return e, err
}

// FlowPlan is what applying a pack version would do for one of its flows.
type FlowPlan struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	// FlowID is the workspace's flow with the slug, when one exists.
	FlowID      string              `json:"flow_id,omitempty"`
	Exists      bool                `json:"exists"`
	BaseVersion int                 `json:"base_version"`
	Action      events.ChangeAction `json:"action"`
	// Proposed are the semantic differences the changeset would carry.
	Proposed []authoring.Difference `json:"proposed"`
	// Drift is how the published flow differs from what the installed
	// version of this pack shipped: changes made in the workspace, which the
	// proposal would replace.
	Drift []authoring.Difference `json:"drift"`
}

// Plan is what applying a pack version would do, computed without writing.
type Plan struct {
	Name             string     `json:"name"`
	Version          int        `json:"version"`
	InstalledVersion int        `json:"installed_version"`
	Flows            []FlowPlan `json:"flows"`
	// Dropped are flows the installed version ships and this one does not.
	// Applying this version leaves them as they are.
	Dropped []string `json:"dropped"`
}

// Plan reports what applying version of the named pack would propose.
func (h *Handler) Plan(ctx context.Context, id identity.Identity, name string, version int) (Plan, error) {
	packs, err := h.fold(ctx, id)
	if err != nil {
		return Plan{}, err
	}
	state, defined, err := registeredVersion(packs, name, version)
	if err != nil {
		return Plan{}, err
	}
	return h.plan(ctx, id, state, defined)
}

func (h *Handler) plan(ctx context.Context, id identity.Identity, state *packState, defined events.Defined) (Plan, error) {
	target, err := FlowsOf(defined.Manifest)
	if err != nil {
		return Plan{}, err
	}
	shipped := map[string]authoring.CanonicalFlow{}
	if installed, ok := state.versions[state.installed]; ok {
		flows, err := FlowsOf(installed.Manifest)
		if err != nil {
			return Plan{}, err
		}
		for _, flow := range flows {
			shipped[flow.Slug] = flow
		}
	}
	plan := Plan{
		Name: defined.Manifest.Name, Version: defined.Manifest.Version, InstalledVersion: state.installed,
		Flows: make([]FlowPlan, 0, len(target)), Dropped: []string{},
	}
	for _, flow := range target {
		preview, err := h.authoring.PreviewCanonicalImport(ctx, id, flow)
		if err != nil {
			return Plan{}, fmt.Errorf("packs: flow %q: %w", flow.Slug, err)
		}
		entry := FlowPlan{
			Slug: flow.Slug, Name: flow.Name, FlowID: preview.FlowID, Exists: preview.Exists,
			BaseVersion: preview.BaseVersion, Action: events.ChangeProposed,
			Proposed: preview.Proposed, Drift: []authoring.Difference{},
		}
		if preview.BaseVersion > 0 && len(preview.Proposed) == 0 {
			entry.Action = events.ChangeUnchanged
		}
		if prior, tracked := shipped[flow.Slug]; tracked {
			drift, published, err := h.authoring.DriftFromCanonical(ctx, id, prior)
			if err != nil {
				return Plan{}, fmt.Errorf("packs: flow %q: %w", flow.Slug, err)
			}
			if published {
				entry.Drift = drift
			}
		}
		delete(shipped, flow.Slug)
		plan.Flows = append(plan.Flows, entry)
	}
	for slug := range shipped {
		plan.Dropped = append(plan.Dropped, slug)
	}
	sort.Strings(plan.Dropped)
	return plan, nil
}

func registeredVersion(packs map[string]*packState, name string, version int) (*packState, events.Defined, error) {
	state := packs[name]
	if state == nil {
		return nil, events.Defined{}, fmt.Errorf("packs: unknown pack %q", name)
	}
	defined, ok := state.versions[version]
	if !ok {
		return nil, events.Defined{}, fmt.Errorf("packs: unknown pack %q version %d", name, version)
	}
	return state, defined, nil
}

// Applied is the result of applying a pack version.
type Applied struct {
	Changes []events.Change
	Event   eventlog.Envelope
}

// transition says whether a pack's state permits a move to the target
// version, and names and builds the event that records it.
type transition func(state *packState, target domain.Manifest) (typ string, record func([]events.Change) any, err error)

// Install applies a registered version to a workspace that does not have the
// pack installed.
func (h *Handler) Install(ctx context.Context, id identity.Identity, name string, version int) (Applied, error) {
	return h.apply(ctx, id, name, version, func(state *packState, _ domain.Manifest) (string, func([]events.Change) any, error) {
		if state.installed != 0 {
			return "", nil, fmt.Errorf("packs: pack %q is installed at version %d; upgrade or roll back instead", name, state.installed)
		}
		return events.TypePackInstalled, func(changes []events.Change) any {
			return events.Installed{Name: name, Version: version, Changes: changes}
		}, nil
	})
}

// Upgrade moves an installed pack to a newer registered version.
func (h *Handler) Upgrade(ctx context.Context, id identity.Identity, name string, toVersion int) (Applied, error) {
	return h.apply(ctx, id, name, toVersion, func(state *packState, target domain.Manifest) (string, func([]events.Change) any, error) {
		if state.installed == 0 {
			return "", nil, fmt.Errorf("packs: pack %q is not installed", name)
		}
		if toVersion <= state.installed {
			return "", nil, fmt.Errorf("packs: pack %q is at version %d; an upgrade target must be newer", name, state.installed)
		}
		if len(target.UpgradeFrom) > 0 && !containsInt(target.UpgradeFrom, state.installed) {
			return "", nil, fmt.Errorf("packs: pack %q version %d does not upgrade from version %d", name, toVersion, state.installed)
		}
		from := state.installed
		return events.TypePackUpgraded, func(changes []events.Change) any {
			return events.Upgraded{Name: name, FromVersion: from, ToVersion: toVersion, Changes: changes}
		}, nil
	})
}

// Rollback moves an installed pack to an older registered version.
func (h *Handler) Rollback(ctx context.Context, id identity.Identity, name string, toVersion int) (Applied, error) {
	return h.apply(ctx, id, name, toVersion, func(state *packState, _ domain.Manifest) (string, func([]events.Change) any, error) {
		if state.installed == 0 {
			return "", nil, fmt.Errorf("packs: pack %q is not installed", name)
		}
		if toVersion >= state.installed {
			return "", nil, fmt.Errorf("packs: pack %q is at version %d; a rollback target must be older", name, state.installed)
		}
		from := state.installed
		return events.TypePackRolledBack, func(changes []events.Change) any {
			return events.RolledBack{Name: name, FromVersion: from, ToVersion: toVersion, Changes: changes}
		}, nil
	})
}

// apply runs one version of a pack through governed authoring and records
// what that produced.
func (h *Handler) apply(ctx context.Context, id identity.Identity, name string, version int, allowed transition) (Applied, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	packs, err := h.fold(ctx, id)
	if err != nil {
		return Applied{}, err
	}
	state, defined, err := registeredVersion(packs, name, version)
	if err != nil {
		return Applied{}, err
	}
	manifest := defined.Manifest
	typ, record, err := allowed(state, manifest)
	if err != nil {
		return Applied{}, err
	}
	if err := h.stillTrusted(defined); err != nil {
		return Applied{}, err
	}
	for _, dependency := range manifest.Dependencies {
		other := packs[dependency.Name]
		if other == nil || other.installed != dependency.Version {
			return Applied{}, fmt.Errorf("packs: pack %q version %d must be installed first", dependency.Name, dependency.Version)
		}
	}
	if state.installed != 0 {
		if err := requiredBy(packs, name, state.installed); err != nil {
			return Applied{}, err
		}
	}
	plan, err := h.plan(ctx, id, state, defined)
	if err != nil {
		return Applied{}, err
	}
	flows, err := FlowsOf(manifest)
	if err != nil {
		return Applied{}, err
	}
	// Each application of a version has keys of its own, so a retry of this one
	// resolves to the drafts and changesets it already made, and a later
	// reinstall makes new ones.
	key := func(slug string) string {
		return fmt.Sprintf("pack/%s/%d/%d/%s", name, version, state.transitions, slug)
	}
	// Every flow is validated before any is written, so one bad flow does not
	// leave the others half applied.
	for i, flow := range flows {
		if plan.Flows[i].Action == events.ChangeUnchanged {
			continue
		}
		if err := h.authoring.ValidateCanonicalImport(ctx, id, flow, key(flow.Slug)); err != nil {
			return Applied{}, fmt.Errorf("packs: flow %q: %w", flow.Slug, err)
		}
	}
	changes := make([]events.Change, 0, len(flows))
	for i, flow := range flows {
		planned := plan.Flows[i]
		if planned.Action == events.ChangeUnchanged {
			changes = append(changes, events.Change{
				Slug: flow.Slug, FlowID: planned.FlowID, Action: events.ChangeUnchanged, BaseVersion: planned.BaseVersion,
			})
			continue
		}
		change, err := h.propose(ctx, id, defined, flow, key(flow.Slug))
		if err != nil {
			return Applied{}, fmt.Errorf("packs: flow %q: %w", flow.Slug, err)
		}
		change.BaseVersion = planned.BaseVersion
		changes = append(changes, change)
	}
	e, err := eventlog.AppendClaim(ctx, h.log, id, events.StreamPacks, typ, h.now(), record(changes), transitionClaim(name, state))
	if errors.Is(err, eventlog.ErrConflict) {
		return Applied{}, fmt.Errorf("packs: pack %q changed while this was being applied; read it again", name)
	}
	if err != nil {
		return Applied{}, err
	}
	return Applied{Changes: changes, Event: e}, nil
}

// propose imports one flow as a draft and opens and submits a changeset for
// it. The changeset is the installer's proposal: someone else reviews it.
func (h *Handler) propose(ctx context.Context, id identity.Identity, defined events.Defined, flow authoring.CanonicalFlow, key string) (events.Change, error) {
	imported, err := h.authoring.ImportCanonicalFlow(ctx, id, flow, key)
	if err != nil {
		return events.Change{}, err
	}
	manifest := defined.Manifest
	changeSetID, _, err := h.authoring.CreateChangeSet(ctx, id, authoring.ChangeSetInput{
		DraftID: imported.DraftID, DraftRevision: imported.Revision,
		Title: fmt.Sprintf("Pack %s v%d: %s", manifest.Name, manifest.Version, flow.Name),
		Rationale: fmt.Sprintf(
			"Proposed by applying version %d of the %s solution pack %q (manifest sha256 %s).",
			manifest.Version, defined.Origin, manifest.Name, defined.Digest,
		),
	}, key)
	if err != nil {
		return events.Change{}, err
	}
	if _, err := h.authoring.SubmitChangeSet(ctx, id, changeSetID); err != nil {
		return events.Change{}, err
	}
	return events.Change{
		Slug: flow.Slug, FlowID: imported.FlowID, Action: events.ChangeProposed, CreatedFlow: imported.Created,
		DraftID: imported.DraftID, ChangeSetID: changeSetID,
	}, nil
}

// stillTrusted re-checks a published version against the keys trusted now. A
// version registered under a key the operator has since removed is no longer
// applied.
func (h *Handler) stillTrusted(defined events.Defined) error {
	if defined.Origin == domain.OriginBuiltin {
		return nil
	}
	canonical, err := defined.Manifest.CanonicalBytes()
	if err != nil {
		return err
	}
	_, err = h.trust.Verify(domain.Signed{Manifest: canonical, Publisher: defined.Publisher, Signature: defined.Signature})
	return err
}

// requiredBy refuses to move a pack off a version another installed pack pins.
func requiredBy(packs map[string]*packState, name string, version int) error {
	names := make([]string, 0, len(packs))
	for other := range packs {
		names = append(names, other)
	}
	sort.Strings(names)
	for _, other := range names {
		state := packs[other]
		if state.installed == 0 {
			continue
		}
		for _, dependency := range state.versions[state.installed].Manifest.Dependencies {
			if dependency.Name == name && dependency.Version == version {
				return fmt.Errorf("packs: installed pack %q requires %q at version %d", other, name, version)
			}
		}
	}
	return nil
}

// Retire stops the workspace tracking an installed pack. The flows it
// proposed, their published versions, and their open changesets are left as
// they are; the pack can be installed again.
func (h *Handler) Retire(ctx context.Context, id identity.Identity, name, reason string) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("packs: a reason is required to retire a pack")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	packs, err := h.fold(ctx, id)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	state := packs[name]
	if state == nil || state.installed == 0 {
		return eventlog.Envelope{}, fmt.Errorf("packs: pack %q is not installed", name)
	}
	if err := requiredBy(packs, name, state.installed); err != nil {
		return eventlog.Envelope{}, err
	}
	e, err := eventlog.AppendClaim(ctx, h.log, id, events.StreamPacks, events.TypePackRetired, h.now(),
		events.Retired{Name: name, Version: state.installed, Reason: reason}, transitionClaim(name, state))
	if errors.Is(err, eventlog.ErrConflict) {
		return eventlog.Envelope{}, fmt.Errorf("packs: pack %q changed while this was being applied; read it again", name)
	}
	return e, err
}

// transitionClaim is the uniqueness claim of a pack's next lifecycle transition.
// It names the transition's position in the pack's history, not the version
// involved, so a pack can be reinstalled after it is retired and upgraded again
// after a rollback, while two commands racing from the same state still collide.
func transitionClaim(name string, state *packState) string {
	return fmt.Sprintf("packs.transition\x00%s\x00%d", name, state.transitions)
}

func containsInt(values []int, value int) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func decode(envelope eventlog.Envelope, payload any) error {
	if err := json.Unmarshal(envelope.Payload, payload); err != nil {
		return fmt.Errorf("packs: decode %s seq %d: %w", envelope.Type, envelope.Seq, err)
	}
	return nil
}
