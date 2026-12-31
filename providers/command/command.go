// SPDX-License-Identifier: AGPL-3.0-or-later

// Package command implements provider lifecycle validation and event emission.
package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/providers/domain"
	"github.com/e6qu/intraktible/providers/events"
)

// ConnectorDefinition is what a binding is checked against.
type ConnectorDefinition struct {
	Type     string
	Revision uint64
	// SendsIdempotencyKey reports the definition's type can carry an
	// idempotency key in a request header.
	SendsIdempotencyKey bool
}

// Catalog is the connector catalogue provider versions bind into.
type Catalog interface {
	// KnownType reports whether connectorType is a connector type that exists.
	KnownType(connectorType string) bool
	// Definition returns the tenant's connector definition of that name.
	Definition(ctx context.Context, id identity.Identity, name string) (ConnectorDefinition, bool, error)
}

// Handler validates and emits provider lifecycle events.
type Handler struct {
	log     eventlog.Log
	catalog Catalog
	now     func() time.Time
	mu      sync.Mutex
}

// NewHandler constructs a Handler with the system clock. The catalog is
// required: a binding is only as real as the definition it names.
func NewHandler(log eventlog.Log, catalog Catalog) *Handler {
	if catalog == nil {
		panic("providers: a connector catalog is required")
	}
	return &Handler{log: log, catalog: catalog, now: func() time.Time { return time.Now().UTC() }}
}

// WithNow overrides the command clock for deterministic tests and seed builds.
func (h *Handler) WithNow(now func() time.Time) *Handler {
	h.now = now
	return h
}

// versionState folds one provider version's lifecycle.
type versionState struct {
	manifest domain.Manifest
	bindings map[domain.Environment]domain.Binding
	// evidence is the latest conformance test per environment.
	evidence map[domain.Environment]domain.TestEvidence
	approved bool
	stage    map[domain.Environment]domain.Stage
}

// providerState folds every version of one provider.
type providerState struct {
	versions map[int]*versionState
	// transitions counts the deploy, pause, resume, upgrade and retire events
	// folded so far per environment. The next transition claims this number, so
	// two commands that both saw the same history cannot both append.
	transitions map[domain.Environment]int
}

func (p *providerState) version(v int) *versionState {
	st, ok := p.versions[v]
	if !ok {
		st = &versionState{
			bindings: map[domain.Environment]domain.Binding{},
			evidence: map[domain.Environment]domain.TestEvidence{},
			stage:    map[domain.Environment]domain.Stage{},
		}
		p.versions[v] = st
	}
	return st
}

// serving returns the version that holds env — deployed or paused — if any.
func (p *providerState) serving(env domain.Environment) (int, *versionState, bool) {
	for number, st := range p.versions {
		if stage := st.stage[env]; stage == domain.StageDeployed || stage == domain.StagePaused {
			return number, st, true
		}
	}
	return 0, nil, false
}

// fold folds every provider in the caller's organization and workspace.
func (h *Handler) fold(ctx context.Context, id identity.Identity) (map[string]*providerState, error) {
	envelopes, err := h.log.ReadTenantStream(ctx, id.Org, id.Workspace, events.StreamProviders, 0)
	if err != nil {
		return nil, err
	}
	providers := map[string]*providerState{}
	provider := func(name string) *providerState {
		p, ok := providers[name]
		if !ok {
			p = &providerState{versions: map[int]*versionState{}, transitions: map[domain.Environment]int{}}
			providers[name] = p
		}
		return p
	}
	for _, e := range envelopes {
		switch e.Type {
		case events.TypeProviderInstalled:
			var p events.Installed
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			provider(p.Manifest.Name).version(p.Manifest.Version).manifest = p.Manifest
		case events.TypeProviderBound:
			var p events.Bound
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			provider(p.Name).version(p.Version).bindings[p.Binding.Environment] = p.Binding
		case events.TypeProviderTested:
			var p events.Tested
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			provider(p.Name).version(p.Version).evidence[p.Evidence.Environment] = p.Evidence
		case events.TypeProviderApproved:
			var p events.Approved
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			provider(p.Name).version(p.Version).approved = true
		case events.TypeProviderDeployed:
			var p events.Deployed
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			state := provider(p.Name)
			state.version(p.Version).stage[p.Environment] = domain.StageDeployed
			state.transitions[p.Environment]++
		case events.TypeProviderPaused:
			var p events.Paused
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			state := provider(p.Name)
			state.version(p.Version).stage[p.Environment] = domain.StagePaused
			state.transitions[p.Environment]++
		case events.TypeProviderResumed:
			var p events.Resumed
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			state := provider(p.Name)
			state.version(p.Version).stage[p.Environment] = domain.StageDeployed
			state.transitions[p.Environment]++
		case events.TypeProviderUpgraded:
			var p events.Upgraded
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			state := provider(p.Name)
			delete(state.version(p.FromVersion).stage, p.Environment)
			state.version(p.ToVersion).stage[p.Environment] = domain.StageDeployed
			state.transitions[p.Environment]++
		case events.TypeProviderRetired:
			var p events.Retired
			if err := decode(e, &p); err != nil {
				return nil, err
			}
			state := provider(p.Name)
			state.version(p.Version).stage[p.Environment] = domain.StageRetired
			state.transitions[p.Environment]++
		}
	}
	return providers, nil
}

// Install registers a new immutable provider manifest version. The version is
// computed (max existing + 1) so versions are strictly increasing.
func (h *Handler) Install(
	ctx context.Context,
	id identity.Identity,
	name string,
	manifest domain.Manifest,
) (int, eventlog.Envelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	providers, err := h.fold(ctx, id)
	if err != nil {
		return 0, eventlog.Envelope{}, err
	}
	next := 1
	if state, ok := providers[name]; ok {
		for v := range state.versions {
			if v >= next {
				next = v + 1
			}
		}
	}
	manifest.Version = next
	manifest.Name = name
	if err := manifest.Validate(); err != nil {
		return 0, eventlog.Envelope{}, err
	}
	if !h.catalog.KnownType(manifest.ConnectorType) {
		return 0, eventlog.Envelope{}, fmt.Errorf(
			"providers: connector_type %q is not a connector type", manifest.ConnectorType,
		)
	}
	manifest.DefinedBy = id.Actor
	manifest.DefinedAt = h.now()
	env, err := h.append(ctx, id, events.TypeProviderInstalled, events.Installed{
		Manifest: manifest,
	}, "providers.install\x00"+name+"\x00"+fmt.Sprint(next))
	if err != nil {
		return 0, eventlog.Envelope{}, err
	}
	return next, env, nil
}

// Bind names the connector definition a provider version serves an environment
// from. The definition must exist, be of the type the manifest declares, be
// able to carry the idempotency key if the contract declares one, and belong
// to no other provider. A binding is set once: a different definition is a new
// version.
func (h *Handler) Bind(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	environment domain.Environment,
	connector string,
) (eventlog.Envelope, error) {
	if !environment.Valid() {
		return eventlog.Envelope{}, fmt.Errorf("providers: invalid environment %q", environment)
	}
	if connector == "" {
		return eventlog.Envelope{}, errors.New("providers: a binding names a connector definition")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	providers, st, err := h.requireVersion(ctx, id, name, version)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if bound, ok := st.bindings[environment]; ok {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q is already bound to connector %q in %s; a different binding is a new version",
			version, name, bound.Connector, environment,
		)
	}
	if st.stage[environment] == domain.StageRetired {
		return eventlog.Envelope{}, fmt.Errorf("providers: version %d of %q is retired in %s", version, name, environment)
	}
	if owner, bound := boundBy(providers, connector); bound && owner != name {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: connector %q is already bound by provider %q", connector, owner,
		)
	}
	definition, ok, err := h.catalog.Definition(ctx, id, connector)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if !ok {
		return eventlog.Envelope{}, fmt.Errorf("providers: unknown connector %q", connector)
	}
	if definition.Type != st.manifest.ConnectorType {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: connector %q is of type %q; version %d of %q binds type %q",
			connector, definition.Type, version, name, st.manifest.ConnectorType,
		)
	}
	if st.manifest.Conformance.IdempotencyHeader != "" && !definition.SendsIdempotencyKey {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: the contract declares idempotency header %q, which a %q connector cannot send",
			st.manifest.Conformance.IdempotencyHeader, definition.Type,
		)
	}
	return h.append(ctx, id, events.TypeProviderBound, events.Bound{
		Name: name, Version: version,
		Binding: domain.Binding{
			Environment: environment, Connector: connector, BoundBy: id.Actor, BoundAt: h.now(),
		},
	}, "providers.bind\x00"+name+"\x00"+fmt.Sprint(version)+"\x00"+string(environment))
}

// boundBy returns the provider that binds the named connector definition.
func boundBy(providers map[string]*providerState, connector string) (string, bool) {
	for name, state := range providers {
		for _, st := range state.versions {
			for _, binding := range st.bindings {
				if binding.Connector == connector {
					return name, true
				}
			}
		}
	}
	return "", false
}

// RecordTest records one conformance test of a provider version in an
// environment. The evidence is produced by the conformance run, never by an
// API caller; a failed test is recorded too, and replaces an earlier pass.
func (h *Handler) RecordTest(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	evidence domain.TestEvidence,
) (eventlog.Envelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, st, err := h.requireVersion(ctx, id, name, version)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	binding, ok := st.bindings[evidence.Environment]
	if !ok {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q has no binding in %s to test", version, name, evidence.Environment,
		)
	}
	if binding.Connector != evidence.Connector {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: the evidence tested connector %q; version %d of %q binds %q in %s",
			evidence.Connector, version, name, binding.Connector, evidence.Environment,
		)
	}
	evidence.TestedBy = id.Actor
	evidence.TestedAt = h.now()
	return h.append(ctx, id, events.TypeProviderTested, events.Tested{
		Name: name, Version: version, Evidence: evidence,
	}, "")
}

// Approve is the four-eyes gate: an independent actor (not the version's
// author) approves a provider version that has passed a conformance test.
func (h *Handler) Approve(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	requestID, reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("providers: approval reason is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, st, err := h.requireVersion(ctx, id, name, version)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if st.approved {
		return eventlog.Envelope{}, fmt.Errorf("providers: version %d of %q is already approved", version, name)
	}
	passed := false
	for _, evidence := range st.evidence {
		passed = passed || evidence.Passed
	}
	if !passed {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q must pass a conformance test before approval", version, name,
		)
	}
	if id.Actor == st.manifest.DefinedBy {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: four-eyes — %q cannot approve their own provider version", id.Actor,
		)
	}
	return h.append(ctx, id, events.TypeProviderApproved, events.Approved{
		Name: name, Version: version,
		Approval: domain.Approval{
			RequestID: requestID, ApprovedBy: id.Actor, Reason: reason, ApprovedAt: h.now(),
		},
	}, "providers.approve\x00"+name+"\x00"+fmt.Sprint(version))
}

// deployable checks a version may start serving an environment: approved,
// bound, never retired there, and holding a passing conformance test of the
// definition as it is now.
func (h *Handler) deployable(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	st *versionState,
	environment domain.Environment,
) error {
	if !st.approved {
		return fmt.Errorf("providers: version %d of %q must be approved before it serves %s", version, name, environment)
	}
	binding, ok := st.bindings[environment]
	if !ok {
		return fmt.Errorf("providers: version %d of %q has no binding in %s", version, name, environment)
	}
	if st.stage[environment] == domain.StageRetired {
		return fmt.Errorf("providers: version %d of %q is retired in %s", version, name, environment)
	}
	evidence, ok := st.evidence[environment]
	if !ok || !evidence.Passed {
		return fmt.Errorf(
			"providers: version %d of %q must pass its conformance test in %s before it serves it",
			version, name, environment,
		)
	}
	definition, ok, err := h.catalog.Definition(ctx, id, binding.Connector)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("providers: the bound connector %q no longer exists", binding.Connector)
	}
	if definition.Revision != evidence.ConnectorRevision {
		return fmt.Errorf(
			"providers: connector %q was redefined after version %d of %q was tested in %s; run the conformance test again",
			binding.Connector, version, name, environment,
		)
	}
	return nil
}

// Deploy starts a provider version serving an environment. One version of a
// provider holds an environment at a time: moving to another is an upgrade.
func (h *Handler) Deploy(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	environment domain.Environment,
) (eventlog.Envelope, error) {
	if !environment.Valid() {
		return eventlog.Envelope{}, fmt.Errorf("providers: invalid environment %q", environment)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	providers, st, err := h.requireVersion(ctx, id, name, version)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	state := providers[name]
	if holder, _, held := state.serving(environment); held {
		if holder == version {
			return eventlog.Envelope{}, fmt.Errorf(
				"providers: version %d of %q already holds %s", version, name, environment,
			)
		}
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q holds %s; upgrade to move it to version %d", holder, name, environment, version,
		)
	}
	if err := h.deployable(ctx, id, name, version, st, environment); err != nil {
		return eventlog.Envelope{}, err
	}
	return h.append(ctx, id, events.TypeProviderDeployed, events.Deployed{
		Name: name, Version: version, Environment: environment, DeployedBy: id.Actor,
	}, transitionClaim(name, environment, state))
}

// Pause stops a deployed provider version serving an environment until it is
// resumed. Every fetch through the provider there is refused meanwhile.
func (h *Handler) Pause(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	environment domain.Environment,
	reason string,
) (eventlog.Envelope, error) {
	if reason == "" {
		return eventlog.Envelope{}, errors.New("providers: pause reason is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	providers, st, err := h.requireVersion(ctx, id, name, version)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if st.stage[environment] != domain.StageDeployed {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q is not serving %s", version, name, environment,
		)
	}
	return h.append(ctx, id, events.TypeProviderPaused, events.Paused{
		Name: name, Version: version, Environment: environment, Reason: reason, PausedBy: id.Actor,
	}, transitionClaim(name, environment, providers[name]))
}

// Resume returns a paused provider version to service.
func (h *Handler) Resume(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	environment domain.Environment,
) (eventlog.Envelope, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	providers, st, err := h.requireVersion(ctx, id, name, version)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if st.stage[environment] != domain.StagePaused {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q is not paused in %s", version, name, environment,
		)
	}
	return h.append(ctx, id, events.TypeProviderResumed, events.Resumed{
		Name: name, Version: version, Environment: environment, ResumedBy: id.Actor,
	}, transitionClaim(name, environment, providers[name]))
}

// Upgrade moves an environment from the version serving it to another version
// that may serve it: a newer one, or an older one to roll back.
func (h *Handler) Upgrade(
	ctx context.Context,
	id identity.Identity,
	name string,
	toVersion int,
	environment domain.Environment,
) (eventlog.Envelope, error) {
	if !environment.Valid() {
		return eventlog.Envelope{}, fmt.Errorf("providers: invalid environment %q", environment)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	providers, to, err := h.requireVersion(ctx, id, name, toVersion)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	state := providers[name]
	fromVersion, from, held := state.serving(environment)
	if !held {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: no version of %q serves %s to upgrade from; deploy version %d instead",
			name, environment, toVersion,
		)
	}
	if fromVersion == toVersion {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q already holds %s", toVersion, name, environment,
		)
	}
	if from.stage[environment] == domain.StagePaused {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q is paused in %s; resume or retire it before moving the environment",
			fromVersion, name, environment,
		)
	}
	if err := h.deployable(ctx, id, name, toVersion, to, environment); err != nil {
		return eventlog.Envelope{}, err
	}
	return h.append(ctx, id, events.TypeProviderUpgraded, events.Upgraded{
		Name: name, FromVersion: fromVersion, ToVersion: toVersion,
		Environment: environment, UpgradedBy: id.Actor,
	}, transitionClaim(name, environment, state))
}

// Retire removes a provider version from an environment for good: it stops
// serving there and cannot be deployed there again.
func (h *Handler) Retire(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
	environment domain.Environment,
	reason string,
) (eventlog.Envelope, error) {
	if !environment.Valid() {
		return eventlog.Envelope{}, fmt.Errorf("providers: invalid environment %q", environment)
	}
	if reason == "" {
		return eventlog.Envelope{}, errors.New("providers: retirement reason is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	providers, st, err := h.requireVersion(ctx, id, name, version)
	if err != nil {
		return eventlog.Envelope{}, err
	}
	if st.stage[environment] == domain.StageRetired {
		return eventlog.Envelope{}, fmt.Errorf(
			"providers: version %d of %q is already retired in %s", version, name, environment,
		)
	}
	return h.append(ctx, id, events.TypeProviderRetired, events.Retired{
		Name: name, Version: version, Environment: environment, Reason: reason, RetiredBy: id.Actor,
	}, transitionClaim(name, environment, providers[name]))
}

// RecordFetch appends the outcome of one fetch through the governed path.
func (h *Handler) RecordFetch(
	ctx context.Context,
	id identity.Identity,
	outcome events.FetchRecorded,
) (eventlog.Envelope, error) {
	return eventlog.AppendClaim(
		ctx, h.log, id, events.StreamFetches, events.TypeFetchRecorded, h.now(), outcome, "",
	)
}

// transitionClaim is the uniqueness claim of a provider's next lifecycle
// transition in an environment. It names the transition's position in that
// history, so two commands that folded the same history conflict while a
// legitimate repeat (pause, resume, pause again) does not.
func transitionClaim(name string, environment domain.Environment, state *providerState) string {
	return "providers.transition\x00" + name + "\x00" + string(environment) + "\x00" +
		fmt.Sprint(state.transitions[environment])
}

// requireVersion folds the tenant's providers and returns the named version,
// failing when it was never installed.
func (h *Handler) requireVersion(
	ctx context.Context,
	id identity.Identity,
	name string,
	version int,
) (map[string]*providerState, *versionState, error) {
	providers, err := h.fold(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	state, ok := providers[name]
	if !ok {
		return nil, nil, fmt.Errorf("providers: unknown provider %q version %d", name, version)
	}
	st, ok := state.versions[version]
	if !ok || st.manifest.Version != version {
		return nil, nil, fmt.Errorf("providers: unknown provider %q version %d", name, version)
	}
	return providers, st, nil
}

func (h *Handler) append(
	ctx context.Context,
	id identity.Identity,
	typ string,
	payload any,
	claim string,
) (eventlog.Envelope, error) {
	return eventlog.AppendClaim(ctx, h.log, id, events.StreamProviders, typ, h.now(), payload, claim)
}

func decode(envelope eventlog.Envelope, payload any) error {
	if err := json.Unmarshal(envelope.Payload, payload); err != nil {
		return fmt.Errorf("providers: decode %s seq %d: %w", envelope.Type, envelope.Seq, err)
	}
	return nil
}
