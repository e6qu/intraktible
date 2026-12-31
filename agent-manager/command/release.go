// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/e6qu/intraktible/agent-manager/agents"
	"github.com/e6qu/intraktible/agent-manager/eval"
	"github.com/e6qu/intraktible/agent-manager/governance"
	"github.com/e6qu/intraktible/platform/identity"
)

// ReleaseTerms is what a registry draft does not carry and a governed release
// must state: the input it accepts, the purposes it may be used for, how each
// of its tools is approved, what it may spend, and how its cases are judged.
// Instructions, provider, model, output contract, and tool names are read from
// the draft version itself and are never taken from the caller.
type ReleaseTerms struct {
	// Version is the draft version released. It is stated, not "latest": a
	// release carries one immutable draft version.
	Version int `json:"version"`
	// Task describes the template; required when the draft has no template yet.
	Task        string          `json:"task,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
	// OutputSchema is stated only for a draft that has no schema of its own.
	OutputSchema     json.RawMessage                  `json:"output_schema,omitempty"`
	Tools            []governance.ToolPolicy          `json:"tools"`
	DataPurposes     []string                         `json:"data_purposes"`
	Budget           governance.Budget                `json:"budget"`
	TimeoutMS        int64                            `json:"timeout_ms"`
	MaxAttempts      int                              `json:"max_attempts"`
	CircuitBreaker   *governance.CircuitBreakerPolicy `json:"circuit_breaker,omitempty"`
	RequireCitations bool                             `json:"require_citations"`
	RequireHumanGate bool                             `json:"require_human_gate"`
	// Suite says how the draft's cases are judged as a governed suite. It is
	// required when the draft has cases and refused when it has none.
	Suite *SuiteTerms `json:"suite,omitempty"`
}

// SuiteTerms is what a governed suite adds to a draft's cases.
type SuiteTerms struct {
	// Purpose is the data purpose every case is evaluated under; one of the
	// release's own.
	Purpose     string  `json:"purpose"`
	Required    bool    `json:"required"`
	Trials      int     `json:"trials"`
	MinPassRate float64 `json:"min_pass_rate"`
	MaxVariance float64 `json:"max_variance"`
}

// WithGovernance lets a draft be released into agent governance.
func WithGovernance(g *governance.Handler) Option {
	return func(h *Handler) { h.governance = g }
}

// ReleaseDraft carries one version of a registry draft into governance: a
// template of the draft's name (registered if there is none), a draft release
// with the version's instructions, provider, model, output contract, and tools,
// and the draft's cases as the next version of its evaluation suite. The
// release is not evaluated, reviewed, or deployed by this.
func (h *Handler) ReleaseDraft(
	ctx context.Context,
	id identity.Identity,
	agent string,
	terms ReleaseTerms,
) (governance.DraftReleased, error) {
	if err := id.Valid(); err != nil {
		return governance.DraftReleased{}, err
	}
	if h.governance == nil {
		return governance.DraftReleased{}, errors.New("agent-manager: agent governance is not enabled")
	}
	if terms.Version < 1 {
		return governance.DraftReleased{}, errors.New(
			"agent-manager: name the draft version to release; a release carries one immutable version",
		)
	}
	view, ok, err := agents.Read(ctx, h.store, id, agent)
	if err != nil {
		return governance.DraftReleased{}, err
	}
	if !ok {
		return governance.DraftReleased{}, fmt.Errorf("agent-manager: unknown agent %q", agent)
	}
	index := slices.IndexFunc(view.Versions, func(v agents.AgentVersionView) bool {
		return v.Version == terms.Version
	})
	if index < 0 {
		return governance.DraftReleased{}, fmt.Errorf(
			"agent-manager: agent %q has no version %d", agent, terms.Version,
		)
	}
	version := view.Versions[index]
	spec, err := draftSpec(agent, version, terms)
	if err != nil {
		return governance.DraftReleased{}, err
	}
	stored, _, err := eval.Read(ctx, h.store, id, agent)
	if err != nil {
		return governance.DraftReleased{}, err
	}
	suite, err := draftSuite(agent, stored.Cases, spec.DataPurposes, terms.Suite)
	if err != nil {
		return governance.DraftReleased{}, err
	}
	return h.governance.ReleaseDraft(ctx, id, governance.DraftRelease{
		Template: governance.Template{
			TemplateID: agent, Slug: agent, Name: agent, Task: terms.Task,
			Description: "Released from the registry draft of the same name.",
		},
		Spec: spec, Suite: suite,
	})
}

// draftSpec is the release a draft version becomes under the stated terms.
func draftSpec(
	agent string,
	version agents.AgentVersionView,
	terms ReleaseTerms,
) (governance.ReleaseSpec, error) {
	if version.Provider == "" || version.Model == "" {
		return governance.ReleaseSpec{}, fmt.Errorf(
			"agent-manager: version %d of %q names no provider or model; a release pins both, so publish a draft version that names them",
			version.Version, agent,
		)
	}
	output := version.Schema
	switch {
	case len(output) > 0 && len(terms.OutputSchema) > 0:
		return governance.ReleaseSpec{}, errors.New(
			"agent-manager: the draft has an output schema; the release carries it, so state none",
		)
	case len(output) == 0 && len(terms.OutputSchema) == 0:
		return governance.ReleaseSpec{}, errors.New(
			"agent-manager: the draft has no output schema; state the output_schema its release must satisfy",
		)
	case len(output) == 0:
		output = terms.OutputSchema
	}
	// Every tool the draft may call is given its reviewed approval mode, and no
	// tool the draft does not have is added on the way.
	policies := make([]string, 0, len(terms.Tools))
	for _, policy := range terms.Tools {
		policies = append(policies, policy.Name)
	}
	drafted := slices.Clone(version.Tools)
	slices.Sort(policies)
	slices.Sort(drafted)
	if !slices.Equal(policies, drafted) {
		return governance.ReleaseSpec{}, fmt.Errorf(
			"agent-manager: tools must state one policy for each of the draft's tools %v, got %v",
			drafted, policies,
		)
	}
	tools := terms.Tools
	if tools == nil {
		tools = []governance.ToolPolicy{}
	}
	return governance.ReleaseSpec{
		Instructions: version.System, Provider: version.Provider, Model: version.Model,
		InputSchema: terms.InputSchema, OutputSchema: output,
		Tools: tools, DataPurposes: terms.DataPurposes,
		Dependencies: []governance.DependencyPin{{
			Kind: "registry_agent", Name: agent,
			Version: strconv.Itoa(version.Version), Hash: version.Etag,
		}},
		Budget: terms.Budget, TimeoutMS: terms.TimeoutMS, MaxAttempts: terms.MaxAttempts,
		CircuitBreaker:   terms.CircuitBreaker,
		RequireCitations: terms.RequireCitations, RequireHumanGate: terms.RequireHumanGate,
	}, nil
}

// draftSuite is the draft's cases as a governed suite, or nil when it has none.
func draftSuite(
	agent string,
	cases []eval.Case,
	purposes []string,
	terms *SuiteTerms,
) (*governance.EvalSuite, error) {
	if len(cases) == 0 {
		if terms != nil {
			return nil, errors.New(
				"agent-manager: the draft has no cases, so there is no suite to state terms for",
			)
		}
		return nil, nil
	}
	if terms == nil {
		return nil, fmt.Errorf(
			"agent-manager: the draft has %d cases; state the suite terms they are judged under",
			len(cases),
		)
	}
	if !slices.Contains(purposes, terms.Purpose) {
		return nil, fmt.Errorf(
			"agent-manager: suite purpose %q is not one of the release's data purposes %v",
			terms.Purpose, purposes,
		)
	}
	suite := &governance.EvalSuite{
		SuiteID: agent + "-draft-cases", Name: agent + " draft cases",
		Description: "The cases kept beside the registry draft, carried over when it was released.",
		Required:    terms.Required, Trials: terms.Trials,
		MinPassRate: terms.MinPassRate, MaxVariance: terms.MaxVariance,
		Cases: make([]governance.EvalCase, 0, len(cases)),
	}
	for index, item := range cases {
		suite.Cases = append(suite.Cases, item.Governed(fmt.Sprintf("draft-%d", index+1), terms.Purpose))
	}
	return suite, nil
}
