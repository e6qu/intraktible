// SPDX-License-Identifier: AGPL-3.0-or-later

package domain

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/e6qu/intraktible/decision-engine/events"
)

// assign sets a context field to the result of an expression.
type assign struct {
	Target string `json:"target"`
	Expr   string `json:"expr"`
}

// assignmentConfig is the config of an Assignment node.
type assignmentConfig struct {
	Assignments []assign `json:"assignments"`
}

// ruleConfig is the config of a Rule node: ordered when/then clauses.
type ruleConfig struct {
	Rules []struct {
		When string   `json:"when"`
		Then []assign `json:"then"`
	} `json:"rules"`
}

// splitConfig is the config of a Split node: a boolean condition selecting the
// "yes"/"no" branch edge.
type splitConfig struct {
	Condition string `json:"condition"`
}

// outputConfig is the config of an Output node. Empty Fields returns the whole
// context; otherwise only the named fields form the response.
type outputConfig struct {
	Fields []string `json:"fields"`
}

// manualReviewConfig is the config of a manual_review node: the case fields to
// open. CompanyName and CaseType are expressions evaluated against the context
// (use quotes for a literal, e.g. "'aml'"); SLADays is a literal.
//
// Suspend makes the node a durable human task: instead of passing through (the
// default, backward-compatible behaviour), the decision PAUSES here and resumes
// only when a reviewer acts. OutputKey is where the reviewer's outcome is injected
// into the record on resume (default "review"), so downstream nodes can branch on it.
type manualReviewConfig struct {
	CompanyName string `json:"company_name"`
	CaseType    string `json:"case_type"`
	SLADays     int    `json:"sla_days"`
	Suspend     bool   `json:"suspend"`
	OutputKey   string `json:"output_key"`
}

// connectConfig is the config of a Connect node: it names a Context Layer
// connector to call and the key its response is injected under (read downstream
// as connect.<output>).
type connectConfig struct {
	Connector string `json:"connector"`
	Output    string `json:"output"`
	// RequiresConsent, when set, names the purpose the decision's subject must have
	// active consent for before this connector is fetched (FCRA permissible purpose).
	RequiresConsent string `json:"requires_consent,omitempty"`
	// SharesNPI marks this connector as transmitting the subject's nonpublic personal
	// information to a nonaffiliated third party — blocked if the subject has opted out
	// of sharing (GLBA §6802).
	SharesNPI bool `json:"shares_npi,omitempty"`
}

// predictConfig is the config of a Predict node: it names a registered model to
// evaluate and the key its prediction is injected under (read downstream as
// predict.<output>, e.g. predict.risk.probability).
type predictConfig struct {
	Model  string `json:"model"`
	Output string `json:"output"`
}

// aiConfig is the config of an AI node: it names what to run and the key its
// output is injected under (read downstream as ai.<output>). Prompt is the
// literal prompt; when empty the node sends the current input as the prompt.
//
// A node names exactly one of two things. Template is a governed agent
// template: the node runs whichever reviewed release is deployed in the
// decision's environment. Agent is an agent in the drafting registry, optionally
// at a pinned Version: nothing reviews it, so a flow version that names one
// goes live in the sandbox only.
type aiConfig struct {
	Agent    string `json:"agent,omitempty"`
	Version  int    `json:"version,omitempty"`
	Template string `json:"template,omitempty"`
	Output   string `json:"output"`
	Prompt   string `json:"prompt,omitempty"`
}

// binding checks that the node names exactly one thing to run.
func (c aiConfig) binding(nodeID string) error {
	switch {
	case c.Agent != "" && c.Template != "":
		return fmt.Errorf(
			"decision-engine: ai node %q names both agent %q and template %q; name one",
			nodeID, c.Agent, c.Template,
		)
	case c.Template != "" && c.Version != 0:
		return fmt.Errorf(
			"decision-engine: ai node %q pins a version on template %q; a template runs the release deployed in the environment",
			nodeID, c.Template,
		)
	case c.Version < 0:
		return fmt.Errorf("decision-engine: node %q agent version must be >= 0", nodeID)
	}
	return nil
}

// reference is the agent or template the node names.
func (c aiConfig) reference() string {
	if c.Template != "" {
		return c.Template
	}
	return c.Agent
}

// codeConfig is the config of a Code node: a Starlark script with the decision
// context predeclared as the `data` dict; its top-level assignments merge back
// into the context.
type codeConfig struct {
	Code string `json:"code"`
}

// scorecardConfig is the config of a Scorecard node: a score is the sum of the
// weights of the factors whose condition holds, written to Output (default
// "score"). Bands optionally map that score to a labelled grade: the score falls
// into the highest band whose Min it reaches (so bands read top-down like a rate
// card), the label is written to Band (default "band"), and the band's reason
// codes are appended to the reserved reason_codes list — the banded scorecard with
// per-band adverse-action codes that credit/insurance teams expect.
type scorecardConfig struct {
	Output  string `json:"output"`
	Factors []struct {
		When   string  `json:"when"`
		Weight float64 `json:"weight"`
	} `json:"factors"`
	Band  string          `json:"band"`
	Bands []scorecardBand `json:"bands"`
}

type scorecardBand struct {
	Min         float64 `json:"min"`
	Label       string  `json:"label"`
	ReasonCodes []struct {
		Code        string `json:"code"`
		Description string `json:"description"`
	} `json:"reason_codes"`
}

// reasonConfig is the config of a Reason node: an ordered list of reason codes,
// each appended to the reserved "reason_codes" list in the context when its When
// condition holds. Code and Description are literal, human-readable text — the
// adverse-action explainability (ECOA/Reg B, insurance) raw material; When is an
// expression evaluated against the context.
type reasonConfig struct {
	Reasons []struct {
		When        string `json:"when"`
		Code        string `json:"code"`
		Description string `json:"description"`
	} `json:"reasons"`
}

// decisionTableConfig is the config of a Decision Table node: ordered rows, each
// a condition with its output assignments, resolved under a DMN-style hit policy.
//
// Hit (default "first"):
//   - first      — the first matching row wins.
//   - unique     — exactly one row may match; >1 is a conflict (error).
//   - any        — multiple rows may match but must all produce identical outputs.
//   - rule_order — every matching row's outputs, collected per target as a list in
//     rule order.
//   - collect    — like rule_order, but each target may be reduced by Aggregate.
//
// Aggregate (collect only): sum | min | max | count (empty = the list itself).
//
// Mode is the deprecated predecessor of Hit: "all" applies every matching row in
// order (last write wins per target); it is honoured when Hit is unset.
type decisionTableConfig struct {
	Hit       string        `json:"hit"`
	Aggregate string        `json:"aggregate"`
	Mode      string        `json:"mode"`
	Rows      []decisionRow `json:"rows"`
}

// decisionRow is one row of a decision table: a condition and its output assignments.
type decisionRow struct {
	When    string   `json:"when"`
	Outputs []assign `json:"outputs"`
}

// axisCond is one bucket of a matrix axis, selected when its condition holds.
type axisCond struct {
	When string `json:"when"`
}

// matrixConfig is the config of a 2D Matrix node: the first matching Rows
// condition and first matching Cols condition select Cells[row][col], a literal
// value written to Output (default "result").
type matrixConfig struct {
	Output string              `json:"output"`
	Rows   []axisCond          `json:"rows"`
	Cols   []axisCond          `json:"cols"`
	Cells  [][]json.RawMessage `json:"cells"`
}

// decodeConfig strictly decodes a node's Config into v (unknown fields rejected
// — fail loudly on a misconfigured node). An empty Config decodes to the zero
// value, which each evaluator treats as "no-op / defaults".
func decodeConfig(n events.Node, v any) error {
	if len(n.Config) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(n.Config))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("decision-engine: node %q config: %w", n.ID, err)
	}
	return nil
}
