// SPDX-License-Identifier: AGPL-3.0-or-later

package governance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/e6qu/intraktible/platform/identity"
)

// DraftRelease is a registry draft on its way into governance: the template it
// is released under, the release that carries the draft's configuration, and
// the cases its author kept beside it, as the suite the release is evaluated on.
type DraftRelease struct {
	// Template is registered when no template has its id yet; an existing
	// template is left as it is and gains the next release.
	Template Template
	Spec     ReleaseSpec
	// Suite is nil when the draft has no cases.
	Suite *EvalSuite
}

// DraftReleased says what releasing a draft recorded.
type DraftReleased struct {
	TemplateID         string `json:"template_id"`
	TemplateRegistered bool   `json:"template_registered"`
	Release            int    `json:"release"`
	SpecHash           string `json:"spec_hash"`
	SuiteID            string `json:"suite_id,omitempty"`
	SuiteVersion       int    `json:"suite_version,omitempty"`
	Cases              int    `json:"cases"`
}

// ReleaseDraft records a draft as a governed release in draft status, with its
// cases as a suite version. Nothing here evaluates, reviews, or deploys: the
// release goes on through a campaign, an independent review, and a deployment
// like any other. Everything is checked before the first event is written, so a
// refused draft leaves no template, release, or suite behind.
func (h *Handler) ReleaseDraft(
	ctx context.Context,
	id identity.Identity,
	draft DraftRelease,
) (DraftReleased, error) {
	if err := id.Valid(); err != nil {
		return DraftReleased{}, err
	}
	spec := draft.Spec
	spec.Provider = strings.TrimSpace(spec.Provider)
	spec.Model = strings.TrimSpace(spec.Model)
	spec.Dependencies = CanonicalPins(spec.Dependencies)
	if err := spec.Validate(); err != nil {
		return DraftReleased{}, err
	}
	if draft.Suite != nil {
		check := *draft.Suite
		check.Version, check.DatasetHash = 1, ""
		hash, err := hashJSON(check)
		if err != nil {
			return DraftReleased{}, err
		}
		check.DatasetHash = hash
		if err := check.Validate(); err != nil {
			return DraftReleased{}, err
		}
	}
	existing, registered, err := h.template(ctx, id, draft.Template.TemplateID)
	if err != nil {
		return DraftReleased{}, err
	}
	if registered {
		if existing.HighImpact && !spec.RequireHumanGate {
			return DraftReleased{}, errors.New(
				"agent governance: high-impact template releases require a human gate",
			)
		}
	} else {
		template := draft.Template
		template.Slug = strings.TrimSpace(template.Slug)
		template.Name = strings.TrimSpace(template.Name)
		template.Task = strings.TrimSpace(template.Task)
		if err := template.Validate(); err != nil {
			return DraftReleased{}, err
		}
		if _, _, err := h.RegisterTemplate(ctx, id, template); err != nil {
			return DraftReleased{}, err
		}
	}
	out := DraftReleased{TemplateID: draft.Template.TemplateID, TemplateRegistered: !registered}
	out.Release, out.SpecHash, _, err = h.CreateRelease(ctx, id, out.TemplateID, spec)
	if err != nil {
		return DraftReleased{}, err
	}
	if draft.Suite == nil {
		return out, nil
	}
	suite, _, err := h.PublishSuite(ctx, id, *draft.Suite)
	if err != nil {
		return DraftReleased{}, fmt.Errorf(
			"agent governance: release %s@%d was created, but its cases were not published: %w",
			out.TemplateID, out.Release, err,
		)
	}
	out.SuiteID, out.SuiteVersion, out.Cases = suite.SuiteID, suite.Version, len(suite.Cases)
	return out, nil
}

// template reads one template from the tenant's governance stream.
func (h *Handler) template(
	ctx context.Context,
	id identity.Identity,
	templateID string,
) (Template, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state, err := h.fold(ctx, id)
	if err != nil {
		return Template{}, false, err
	}
	template, ok := state.templates[templateID]
	return template, ok, nil
}
