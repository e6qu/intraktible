// SPDX-License-Identifier: AGPL-3.0-or-later

// Package usage meters what the tenancy quotas limit. The counters are a
// projection of the events that create the metered things, counted by each
// event's recorded time, so a replay of the log counts exactly as it was
// counted live.
package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	decisionevents "github.com/e6qu/intraktible/decision-engine/events"
	modelingdomain "github.com/e6qu/intraktible/modeling/domain"
	modelingevents "github.com/e6qu/intraktible/modeling/events"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/tenancy/domain"
	"github.com/e6qu/intraktible/tenancy/events"
)

// Collection holds one usage document per workspace and one per organization.
const Collection = "tenancy_usage"

// View is the metered usage of a workspace, or of an organization when
// Workspace is empty (the sum of its workspaces).
type View struct {
	OrgKey    string `json:"org_key"`
	Workspace string `json:"workspace,omitempty"`
	// Decisions counts started decisions by UTC month ("2006-01").
	Decisions map[string]int64 `json:"decisions"`
	// Artifacts counts model artifacts that exist and are not archived.
	Artifacts int64 `json:"artifacts"`
	// ArtifactIDs names a workspace's counted artifacts, so that registering
	// one twice or archiving one twice cannot move the count.
	ArtifactIDs []string `json:"artifact_ids,omitempty"`
	// Exhausted lists each first refusal of a quota at a limit in a period.
	Exhausted []Refusal `json:"exhausted,omitempty"`
}

// Refusal is one recorded quota exhaustion.
type Refusal struct {
	Quota  domain.Quota `json:"quota"`
	Period string       `json:"period"`
	Limit  int64        `json:"limit"`
	Used   int64        `json:"used"`
	At     string       `json:"at"`
}

// Meter is one quota: what is used against its limit. A limit of zero is no
// limit.
type Meter struct {
	Used  int64 `json:"used"`
	Limit int64 `json:"limit"`
}

// Report is the usage of one organization or one workspace against its
// quotas, as an administrator reads it.
type Report struct {
	OrgKey    string `json:"org_key"`
	Workspace string `json:"workspace,omitempty"`
	// Decisions is the reported period's count against the monthly limit.
	Decisions Meter `json:"decisions_per_month"`
	Artifacts Meter `json:"artifacts"`
	// Workspaces counts an organization's workspaces that are not deleted.
	Workspaces *Meter `json:"workspaces,omitempty"`
	// DecisionsByPeriod is every month's count, by UTC month.
	DecisionsByPeriod map[string]int64 `json:"decisions_by_period"`
	// Exhausted lists each first refusal of a quota at a limit in a period.
	Exhausted []Refusal `json:"exhausted"`
}

// OrganizationReport is an organization's usage and each of its workspaces',
// for the UTC month Period.
type OrganizationReport struct {
	Period       string   `json:"period"`
	Organization Report   `json:"organization"`
	Workspaces   []Report `json:"workspaces"`
}

// WorkspaceReport is one workspace's usage for the UTC month Period.
type WorkspaceReport struct {
	Period    string `json:"period"`
	Workspace Report `json:"workspace"`
}

// Report sets the usage against the limits that apply to it.
func (v View) Report(period string, decisionLimit, artifactLimit int64) Report {
	byPeriod := v.Decisions
	if byPeriod == nil {
		byPeriod = map[string]int64{}
	}
	exhausted := v.Exhausted
	if exhausted == nil {
		exhausted = []Refusal{}
	}
	return Report{
		OrgKey: v.OrgKey, Workspace: v.Workspace,
		Decisions:         Meter{Used: v.Decisions[period], Limit: decisionLimit},
		Artifacts:         Meter{Used: v.Artifacts, Limit: artifactLimit},
		DecisionsByPeriod: byPeriod, Exhausted: exhausted,
	}
}

func workspaceKey(org, workspace string) string {
	return store.Key("", "", "ws/"+org+"/"+workspace)
}

func organizationKey(org string) string { return store.Key("", "", "org/"+org) }

// Workspace reads a workspace's usage. A workspace that has used nothing has
// no document and reads as zero.
func Workspace(ctx context.Context, st store.Store, org, workspace string) (View, error) {
	view, _, err := store.GetDoc[View](ctx, st, Collection, workspaceKey(org, workspace))
	view.OrgKey, view.Workspace = org, workspace
	return view, err
}

// Organization reads the sum of an organization's workspaces' usage.
func Organization(ctx context.Context, st store.Store, org string) (View, error) {
	view, _, err := store.GetDoc[View](ctx, st, Collection, organizationKey(org))
	view.OrgKey = org
	return view, err
}

// Projector folds the events that create metered things into usage.
type Projector struct{}

// Name identifies the projector.
func (Projector) Name() string { return "tenancy-usage" }

// Collections lists the store collections this projector owns.
func (Projector) Collections() []string { return []string{Collection} }

// Apply folds one event into the usage counters.
func (Projector) Apply(ctx context.Context, envelope eventlog.Envelope, st store.Store) error {
	switch envelope.Type {
	case decisionevents.TypeDecisionStarted:
		period := domain.Period(envelope.Time)
		return both(ctx, st, envelope, func(v *View) {
			if v.Decisions == nil {
				v.Decisions = map[string]int64{}
			}
			v.Decisions[period]++
		})
	case modelingevents.TypeArtifactRegistered:
		var p modelingevents.ArtifactRegistered
		if err := decode(envelope, &p); err != nil {
			return err
		}
		return setArtifact(ctx, st, envelope, p.Registration.ArtifactID, true)
	case decisionevents.TypeModelDefined:
		var p decisionevents.ModelDefined
		if err := decode(envelope, &p); err != nil {
			return err
		}
		if p.Lineage == nil || p.Training == nil {
			return nil
		}
		return setArtifact(ctx, st, envelope, p.Lineage.ArtifactID, true)
	case modelingevents.TypeArtifactStageChanged:
		var p modelingevents.ArtifactStageChanged
		if err := decode(envelope, &p); err != nil {
			return err
		}
		if p.To != modelingdomain.ArtifactArchived {
			return nil
		}
		return setArtifact(ctx, st, envelope, p.ArtifactID, false)
	case events.TypeQuotaExhausted:
		var p events.QuotaExhausted
		if err := decode(envelope, &p); err != nil {
			return err
		}
		key := organizationKey(p.OrgKey)
		if p.Scope == domain.ScopeWorkspace {
			key = workspaceKey(p.OrgKey, p.Workspace)
		}
		return mutate(ctx, st, key, func(v *View) {
			v.Exhausted = append(v.Exhausted, Refusal{
				Quota: p.Quota, Period: p.Period, Limit: p.Limit, Used: p.Used,
				At: envelope.Time.UTC().Format(time.RFC3339Nano),
			})
		})
	default:
		return nil
	}
}

// setArtifact counts an artifact in, or out, of its workspace and its
// organization, once.
func setArtifact(
	ctx context.Context, st store.Store, envelope eventlog.Envelope, artifactID string, exists bool,
) error {
	workspace, err := Workspace(ctx, st, envelope.Org, envelope.Workspace)
	if err != nil {
		return err
	}
	if slices.Contains(workspace.ArtifactIDs, artifactID) == exists {
		return nil
	}
	delta := int64(1)
	if !exists {
		delta = -1
	}
	return both(ctx, st, envelope, func(v *View) {
		v.Artifacts += delta
		if v.Workspace == "" {
			return
		}
		if exists {
			v.ArtifactIDs = append(v.ArtifactIDs, artifactID)
			return
		}
		v.ArtifactIDs = slices.DeleteFunc(v.ArtifactIDs, func(id string) bool { return id == artifactID })
	})
}

// both applies a change to the event's workspace and to its organization.
func both(ctx context.Context, st store.Store, envelope eventlog.Envelope, change func(*View)) error {
	if err := mutate(ctx, st, workspaceKey(envelope.Org, envelope.Workspace), func(v *View) {
		v.OrgKey, v.Workspace = envelope.Org, envelope.Workspace
		change(v)
	}); err != nil {
		return err
	}
	return mutate(ctx, st, organizationKey(envelope.Org), func(v *View) {
		v.OrgKey = envelope.Org
		change(v)
	})
}

func mutate(ctx context.Context, st store.Store, key string, change func(*View)) error {
	view, _, err := store.GetDoc[View](ctx, st, Collection, key)
	if err != nil {
		return err
	}
	change(&view)
	return store.PutDoc(ctx, st, Collection, key, view)
}

func decode(envelope eventlog.Envelope, into any) error {
	if err := json.Unmarshal(envelope.Payload, into); err != nil {
		return fmt.Errorf("tenancy usage: decode %s seq %d: %w", envelope.Type, envelope.Seq, err)
	}
	return nil
}
