// SPDX-License-Identifier: AGPL-3.0-or-later

// Package projection folds provider lifecycle and fetch events into read models.
package projection

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/providers/domain"
	"github.com/e6qu/intraktible/providers/events"
)

const (
	// CollectionProviders stores one document per provider version.
	CollectionProviders = "providers"
	// CollectionHealth stores fetch health per reference and environment.
	CollectionHealth = "providers_health"
)

// ProviderView is one provider version's read model.
type ProviderView struct {
	Org       string          `json:"org"`
	Workspace string          `json:"workspace"`
	Name      string          `json:"name"`
	Version   int             `json:"version"`
	Manifest  domain.Manifest `json:"manifest"`
	// Bindings is the bound connector definition per environment.
	Bindings map[domain.Environment]domain.Binding `json:"bindings"`
	// Evidence is the latest conformance test per environment.
	Evidence map[domain.Environment]domain.TestEvidence `json:"evidence"`
	Approved bool                                       `json:"approved"`
	Approval *domain.Approval                           `json:"approval,omitempty"`
	// Deployments is the lifecycle stage per environment this version has
	// reached one in: deployed, paused, or retired.
	Deployments map[domain.Environment]domain.Stage `json:"deployments"`
	UpdatedAt   string                              `json:"updated_at"`
}

// HealthView is the fetch health of one reference in one environment, counted
// from every fetch asked of the governed path. Governed is false for a bare
// connector, which no provider governs and which serves the sandbox only.
type HealthView struct {
	Org         string             `json:"org"`
	Workspace   string             `json:"workspace"`
	Name        string             `json:"name"`
	Governed    bool               `json:"governed"`
	Environment domain.Environment `json:"environment"`
	// Fetches counts every fetch asked for; Served, Failed and Refused split it.
	Fetches int64 `json:"fetches"`
	Served  int64 `json:"served"`
	Failed  int64 `json:"failed"`
	Refused int64 `json:"refused"`
	// Failures counts the fetches that were not served, by failure class.
	Failures map[string]int64 `json:"failures,omitempty"`
	// LatencyMsTotal is the summed latency of the fetches that reached the
	// connector; LatencyMsMax is the slowest of them.
	LatencyMsTotal int64 `json:"latency_ms_total"`
	LatencyMsMax   int64 `json:"latency_ms_max"`
	// CostUSD is the declared cost of the served fetches.
	CostUSD     float64 `json:"cost_usd"`
	LastSuccess string  `json:"last_success,omitempty"`
	LastFailure string  `json:"last_failure,omitempty"`
	LastDetail  string  `json:"last_detail,omitempty"`
}

// Projector folds provider events into read models.
type Projector struct{}

// Name identifies the projector.
func (Projector) Name() string { return "providers" }

// Collections lists the store collections this projector owns (reset on rebuild).
func (Projector) Collections() []string {
	return []string{CollectionProviders, CollectionHealth}
}

// Apply folds one provider event into the read models.
func (Projector) Apply(ctx context.Context, envelope eventlog.Envelope, st store.Store) error {
	if envelope.Stream == events.StreamFetches {
		if envelope.Type != events.TypeFetchRecorded {
			return nil
		}
		return applyFetch(ctx, envelope, st)
	}
	if envelope.Stream != events.StreamProviders {
		return nil
	}
	switch envelope.Type {
	case events.TypeProviderInstalled:
		var p events.Installed
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return store.PutDoc(ctx, st, CollectionProviders, providerKey(envelope, p.Manifest.Name, p.Manifest.Version),
			ProviderView{
				Org: envelope.Org, Workspace: envelope.Workspace,
				Name: p.Manifest.Name, Version: p.Manifest.Version, Manifest: p.Manifest,
				Bindings:    map[domain.Environment]domain.Binding{},
				Evidence:    map[domain.Environment]domain.TestEvidence{},
				Deployments: map[domain.Environment]domain.Stage{},
				UpdatedAt:   ts(envelope),
			})
	case events.TypeProviderBound:
		var p events.Bound
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutate(ctx, st, envelope, p.Name, p.Version, func(v *ProviderView) {
			v.Bindings[p.Binding.Environment] = p.Binding
		})
	case events.TypeProviderTested:
		var p events.Tested
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutate(ctx, st, envelope, p.Name, p.Version, func(v *ProviderView) {
			v.Evidence[p.Evidence.Environment] = p.Evidence
		})
	case events.TypeProviderApproved:
		var p events.Approved
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return mutate(ctx, st, envelope, p.Name, p.Version, func(v *ProviderView) {
			v.Approved = true
			v.Approval = &p.Approval
		})
	case events.TypeProviderDeployed:
		var p events.Deployed
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return setStage(ctx, st, envelope, p.Name, p.Version, p.Environment, domain.StageDeployed)
	case events.TypeProviderPaused:
		var p events.Paused
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return setStage(ctx, st, envelope, p.Name, p.Version, p.Environment, domain.StagePaused)
	case events.TypeProviderResumed:
		var p events.Resumed
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return setStage(ctx, st, envelope, p.Name, p.Version, p.Environment, domain.StageDeployed)
	case events.TypeProviderUpgraded:
		var p events.Upgraded
		if err := decode(envelope, &p); err != nil {
			return err
		}
		if err := mutate(ctx, st, envelope, p.Name, p.FromVersion, func(v *ProviderView) {
			delete(v.Deployments, p.Environment)
		}); err != nil {
			return err
		}
		return setStage(ctx, st, envelope, p.Name, p.ToVersion, p.Environment, domain.StageDeployed)
	case events.TypeProviderRetired:
		var p events.Retired
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return setStage(ctx, st, envelope, p.Name, p.Version, p.Environment, domain.StageRetired)
	default:
		return nil
	}
}

func setStage(
	ctx context.Context,
	st store.Store,
	envelope eventlog.Envelope,
	name string,
	version int,
	environment domain.Environment,
	stage domain.Stage,
) error {
	return mutate(ctx, st, envelope, name, version, func(v *ProviderView) {
		v.Deployments[environment] = stage
	})
}

func mutate(
	ctx context.Context,
	st store.Store,
	envelope eventlog.Envelope,
	name string,
	version int,
	change func(*ProviderView),
) error {
	k := providerKey(envelope, name, version)
	view, found, err := store.GetDoc[ProviderView](ctx, st, CollectionProviders, k)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf(
			"providers projection: provider %q version %d is missing at seq %d", name, version, envelope.Seq,
		)
	}
	if view.Bindings == nil {
		view.Bindings = map[domain.Environment]domain.Binding{}
	}
	if view.Evidence == nil {
		view.Evidence = map[domain.Environment]domain.TestEvidence{}
	}
	if view.Deployments == nil {
		view.Deployments = map[domain.Environment]domain.Stage{}
	}
	change(&view)
	view.UpdatedAt = ts(envelope)
	return store.PutDoc(ctx, st, CollectionProviders, k, view)
}

func providerKey(envelope eventlog.Envelope, name string, version int) string {
	return store.Key(envelope.Org, envelope.Workspace, name+"/"+fmt.Sprint(version))
}

func ts(envelope eventlog.Envelope) string {
	return envelope.Time.Format("2006-01-02T15:04:05.999999999Z07:00")
}

func decode(envelope eventlog.Envelope, payload any) error {
	if err := json.Unmarshal(envelope.Payload, payload); err != nil {
		return fmt.Errorf("providers projection: decode %s seq %d: %w", envelope.Type, envelope.Seq, err)
	}
	return nil
}

// applyFetch folds one fetch outcome into the health of its reference and
// environment. A conformance test is not traffic and is not counted.
func applyFetch(ctx context.Context, envelope eventlog.Envelope, st store.Store) error {
	var p events.FetchRecorded
	if err := decode(envelope, &p); err != nil {
		return err
	}
	if p.Source == domain.SourceConformance {
		return nil
	}
	key := store.Key(envelope.Org, envelope.Workspace, p.Reference+"/"+string(p.Environment))
	health, _, err := store.GetDoc[HealthView](ctx, st, CollectionHealth, key)
	if err != nil {
		return err
	}
	health.Org = envelope.Org
	health.Workspace = envelope.Workspace
	health.Name = p.Reference
	health.Governed = p.Provider != ""
	health.Environment = p.Environment
	health.Fetches++
	if p.Attempts > 0 {
		health.LatencyMsTotal += p.LatencyMs
		if p.LatencyMs > health.LatencyMsMax {
			health.LatencyMsMax = p.LatencyMs
		}
	}
	switch p.Result {
	case domain.ResultOK:
		health.Served++
		health.CostUSD += p.CostUSD
		health.LastSuccess = ts(envelope)
	case domain.ResultFailed, domain.ResultRefused:
		if p.Result == domain.ResultFailed {
			health.Failed++
		} else {
			health.Refused++
		}
		if health.Failures == nil {
			health.Failures = map[string]int64{}
		}
		health.Failures[p.Failure]++
		health.LastFailure = ts(envelope)
		health.LastDetail = p.Detail
	default:
		return fmt.Errorf("providers projection: fetch at seq %d has unknown result %q", envelope.Seq, p.Result)
	}
	return store.PutDoc(ctx, st, CollectionHealth, key, health)
}

// List returns every provider version of the caller's tenant, by name and version.
func List(ctx context.Context, st store.Store, id identity.Identity) ([]ProviderView, error) {
	return store.QueryDocs(ctx, st, CollectionProviders, store.Key(id.Org, id.Workspace, ""),
		nil,
		func(a, b ProviderView) bool {
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.Version < b.Version
		})
}

// Read returns one provider version.
func Read(ctx context.Context, st store.Store, id identity.Identity, name string, version int) (ProviderView, bool, error) {
	return store.GetDoc[ProviderView](
		ctx, st, CollectionProviders, store.Key(id.Org, id.Workspace, name+"/"+fmt.Sprint(version)),
	)
}

// ListHealth returns the tenant's fetch health, by reference and environment.
func ListHealth(ctx context.Context, st store.Store, id identity.Identity) ([]HealthView, error) {
	return store.QueryDocs(ctx, st, CollectionHealth, store.Key(id.Org, id.Workspace, ""),
		nil,
		func(a, b HealthView) bool {
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.Environment < b.Environment
		})
}

// Resolution is what governs one fetch of a reference in an environment.
type Resolution struct {
	// Governed is true when a provider governs the reference. When false the
	// reference is a bare connector, which the caller fetches by that name.
	Governed bool
	// The remaining fields are set for a governed reference.
	Provider string
	Version  int
	Manifest domain.Manifest
	Binding  domain.Binding
}

// Resolve decides how a fetch of reference in environment is governed. A
// provider of that name governs it: the version deployed in the environment
// serves the fetch from its binding, and a provider with no such version
// refuses it. A reference no provider is named after is a bare connector: it is
// refused if a provider binds that definition, refused outside the sandbox,
// and otherwise ungoverned.
func Resolve(
	ctx context.Context,
	st store.Store,
	id identity.Identity,
	reference string,
	environment domain.Environment,
) (Resolution, error) {
	if !environment.Valid() {
		return Resolution{}, fmt.Errorf("providers: invalid environment %q", environment)
	}
	all, err := List(ctx, st, id)
	if err != nil {
		return Resolution{}, err
	}
	var versions []ProviderView
	for _, view := range all {
		if view.Name == reference {
			versions = append(versions, view)
		}
	}
	if len(versions) > 0 {
		return resolveProvider(versions, reference, environment)
	}
	for _, view := range all {
		for _, binding := range view.Bindings {
			if binding.Connector == reference {
				return Resolution{}, domain.RefusedError{
					Refusal: domain.RefusalBound, Reference: reference, Environment: environment,
					Provider: view.Name, Version: view.Version,
				}
			}
		}
	}
	if environment != domain.EnvSandbox {
		return Resolution{}, domain.RefusedError{
			Refusal: domain.RefusalUnbound, Reference: reference, Environment: environment,
		}
	}
	return Resolution{}, nil
}

func resolveProvider(versions []ProviderView, name string, environment domain.Environment) (Resolution, error) {
	// Newest first, so a refusal names the most recent version concerned.
	sort.Slice(versions, func(i, j int) bool { return versions[i].Version > versions[j].Version })
	refused := domain.RefusedError{
		Refusal: domain.RefusalNotDeployed, Reference: name, Environment: environment, Provider: name,
	}
	for _, view := range versions {
		switch view.Deployments[environment] {
		case domain.StageDeployed:
			binding, ok := view.Bindings[environment]
			if !ok {
				return Resolution{}, fmt.Errorf(
					"providers: version %d of %q is deployed in %s without a connector binding; bind and deploy a new version",
					view.Version, name, environment,
				)
			}
			return Resolution{
				Governed: true, Provider: name, Version: view.Version, Manifest: view.Manifest, Binding: binding,
			}, nil
		case domain.StagePaused:
			return Resolution{}, domain.RefusedError{
				Refusal: domain.RefusalPaused, Reference: name, Environment: environment,
				Provider: name, Version: view.Version,
			}
		case domain.StageRetired:
			if refused.Refusal == domain.RefusalNotDeployed {
				refused.Refusal = domain.RefusalRetired
				refused.Version = view.Version
			}
		}
	}
	return Resolution{}, refused
}
