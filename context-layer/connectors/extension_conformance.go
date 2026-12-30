// SPDX-License-Identifier: AGPL-3.0-or-later

package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/schema"
)

// ExtensionContract is the published contract of the extension protocol.
type ExtensionContract struct {
	ContractVersion int                       `json:"contract_version"`
	Request         ExtensionContractRequest  `json:"request"`
	Success         ExtensionContractAnswer   `json:"success"`
	Failure         ExtensionContractFailure  `json:"failure"`
	Conformance     ExtensionContractFixtures `json:"conformance"`
}

// ExtensionContractRequest is the request the platform sends.
type ExtensionContractRequest struct {
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Schema  json.RawMessage   `json:"schema"`
}

// ExtensionContractAnswer is the one successful answer.
type ExtensionContractAnswer struct {
	Status int             `json:"http_status"`
	Schema json.RawMessage `json:"schema"`
}

// ExtensionContractFailure is every other answer.
type ExtensionContractFailure struct {
	Schema json.RawMessage      `json:"schema"`
	Errors []ExtensionErrorRule `json:"errors"`
	// OutOfContract says what the platform does with an answer that is neither.
	OutOfContract string `json:"out_of_contract"`
}

// ExtensionContractFixtures is what the conformance run consists of.
type ExtensionContractFixtures struct {
	// Checks are the fixtures the platform authors: they hold for any extension.
	Checks []ExtensionContractCheck `json:"checks"`
	// FixtureSchema is the schema of the fixture file an author writes.
	FixtureSchema json.RawMessage `json:"fixture_schema"`
}

// ExtensionContractCheck describes one platform-authored fixture.
type ExtensionContractCheck struct {
	Name    string `json:"name"`
	Sends   string `json:"sends"`
	Expects string `json:"expects"`
}

const extensionRequestSchema = `{
  "type": "object",
  "required": ["contract_version", "org", "workspace", "params"],
  "additionalProperties": false,
  "properties": {
    "contract_version": {"const": 1},
    "org": {"type": "string", "minLength": 1},
    "workspace": {"type": "string", "minLength": 1},
    "params": {}
  }
}`

const extensionSuccessSchema = `{
  "type": "object",
  "required": ["data"],
  "additionalProperties": false,
  "properties": {
    "data": {"type": ["object", "array", "string", "number", "boolean"]}
  }
}`

const extensionFixtureSchema = `{
  "type": "object",
  "required": ["fixtures"],
  "additionalProperties": false,
  "properties": {
    "fixtures": {
      "type": "array",
      "minItems": 1,
      "items": {
        "type": "object",
        "required": ["name", "params", "expect"],
        "additionalProperties": false,
        "properties": {
          "name": {"type": "string", "minLength": 1},
          "params": {},
          "expect": {
            "type": "object",
            "additionalProperties": false,
            "properties": {
              "data_schema": {"type": ["object", "boolean"]},
              "error": {"type": "string"}
            }
          }
        }
      }
    }
  }
}`

func extensionFailureSchema() json.RawMessage {
	codes := make([]string, 0, len(ExtensionErrorTaxonomy()))
	for _, rule := range ExtensionErrorTaxonomy() {
		codes = append(codes, fmt.Sprintf("%q", rule.Code))
	}
	return json.RawMessage(`{
  "type": "object",
  "required": ["error"],
  "additionalProperties": false,
  "properties": {
    "error": {
      "type": "object",
      "required": ["code", "message"],
      "additionalProperties": false,
      "properties": {
        "code": {"enum": [` + strings.Join(codes, ", ") + `]},
        "message": {"type": "string", "minLength": 1}
      }
    }
  }
}`)
}

// The platform-authored fixtures.
const (
	extensionCheckMalformed = "refuses a body that is not JSON"
	extensionCheckVersion   = "refuses a contract version it does not speak"
)

// ExtensionContractDocument is the contract in machine-readable form: what
// the connector sends, what it accepts, and what the conformance run checks.
func ExtensionContractDocument() ExtensionContract {
	return ExtensionContract{
		ContractVersion: ExtensionContractVersion,
		Request: ExtensionContractRequest{
			Method: http.MethodPost,
			Headers: map[string]string{
				"Content-Type":          "application/json",
				"Accept":                "application/json",
				ExtensionContractHeader: fmt.Sprint(ExtensionContractVersion),
			},
			Schema: json.RawMessage(extensionRequestSchema),
		},
		Success: ExtensionContractAnswer{Status: http.StatusOK, Schema: json.RawMessage(extensionSuccessSchema)},
		Failure: ExtensionContractFailure{
			Schema: extensionFailureSchema(),
			Errors: ExtensionErrorTaxonomy(),
			OutOfContract: "An answer that is neither fails the fetch as a contract violation. " +
				"With a 5xx or 429 status it is retried like an unavailable extension; with any other status it is not.",
		},
		Conformance: ExtensionContractFixtures{
			Checks: []ExtensionContractCheck{
				{extensionCheckMalformed, `a body that is not JSON`, `status 400 with error code invalid_request`},
				{extensionCheckVersion, `a well-formed request whose contract_version is 0`, `status 400 with error code unsupported_version`},
			},
			FixtureSchema: json.RawMessage(extensionFixtureSchema),
		},
	}
}

// ExtensionFixtureSet is the fixture file an extension author writes: the
// cases only they can know, each with the answer their extension must give.
type ExtensionFixtureSet struct {
	Fixtures []ExtensionFixture `json:"fixtures"`
}

// ExtensionFixture is one case: the params to send and the answer to expect.
type ExtensionFixture struct {
	Name   string               `json:"name"`
	Params json.RawMessage      `json:"params"`
	Expect ExtensionExpectation `json:"expect"`
}

// ExtensionExpectation is the answer a fixture expects: data that satisfies a
// schema, or one error of the taxonomy. Exactly one is set.
type ExtensionExpectation struct {
	DataSchema json.RawMessage    `json:"data_schema,omitempty"`
	Error      ExtensionErrorCode `json:"error,omitempty"`
}

// ParseExtensionFixtures reads and validates a fixture file.
func ParseExtensionFixtures(raw []byte) (ExtensionFixtureSet, error) {
	var set ExtensionFixtureSet
	if err := strictJSON(raw, &set); err != nil {
		return ExtensionFixtureSet{}, fmt.Errorf("context-layer: extension fixtures: %w", err)
	}
	if len(set.Fixtures) == 0 {
		return ExtensionFixtureSet{}, errors.New("context-layer: extension fixtures: at least one fixture is required")
	}
	seen := make(map[string]bool, len(set.Fixtures))
	succeeds := false
	for i, fixture := range set.Fixtures {
		name := strings.TrimSpace(fixture.Name)
		if name == "" {
			return ExtensionFixtureSet{}, fmt.Errorf("context-layer: extension fixtures: fixture %d has no name", i+1)
		}
		if seen[name] {
			return ExtensionFixtureSet{}, fmt.Errorf("context-layer: extension fixtures: fixture name %q is used twice", name)
		}
		seen[name] = true
		if len(fixture.Params) == 0 {
			return ExtensionFixtureSet{}, fmt.Errorf("context-layer: extension fixtures: fixture %q has no params", name)
		}
		hasSchema, hasError := len(fixture.Expect.DataSchema) > 0, fixture.Expect.Error != ""
		if hasSchema == hasError {
			return ExtensionFixtureSet{}, fmt.Errorf("context-layer: extension fixtures: fixture %q must expect exactly one of data_schema and error", name)
		}
		if hasError {
			if _, known := extensionRule(fixture.Expect.Error); !known {
				return ExtensionFixtureSet{}, fmt.Errorf("context-layer: extension fixtures: fixture %q expects error %q, which is not in the taxonomy", name, fixture.Expect.Error)
			}
			continue
		}
		if _, err := schema.Parse(fixture.Expect.DataSchema); err != nil {
			return ExtensionFixtureSet{}, fmt.Errorf("context-layer: extension fixtures: fixture %q data_schema: %w", name, err)
		}
		succeeds = true
	}
	if !succeeds {
		return ExtensionFixtureSet{}, errors.New("context-layer: extension fixtures: at least one fixture must expect data, or nothing shows the extension can answer")
	}
	return set, nil
}

// ExtensionCheckResult is the outcome of one conformance check.
type ExtensionCheckResult struct {
	Name string `json:"name"`
	// Origin is "contract" for a platform-authored fixture and "fixture" for
	// one from the author's file.
	Origin    string `json:"origin"`
	Passed    bool   `json:"passed"`
	Detail    string `json:"detail"`
	LatencyMs int64  `json:"latency_ms"`
}

// ExtensionReport is the outcome of a conformance run.
type ExtensionReport struct {
	ContractVersion int                    `json:"contract_version"`
	Passed          bool                   `json:"passed"`
	Checks          []ExtensionCheckResult `json:"checks"`
}

// ExtensionConformance runs the conformance fixtures against an extension
// definition: the platform's own, which hold for any extension, then the
// author's. Author fixtures are sent through the connector a decision uses, so
// an extension that passes here answers the platform the same way. Each check
// is one attempt with no retry. The error is for a run that could not start; a
// failed check is in the report.
func ExtensionConformance(ctx context.Context, id identity.Identity, config json.RawMessage, egress EgressPolicy, timeout time.Duration, set ExtensionFixtureSet) (ExtensionReport, error) {
	if err := id.Valid(); err != nil {
		return ExtensionReport{}, fmt.Errorf("context-layer: extension conformance needs a tenant identity: %w", err)
	}
	if timeout <= 0 {
		return ExtensionReport{}, errors.New("context-layer: extension conformance needs a timeout")
	}
	conn, err := newExtension(config, egress, buildOptions{timeout: timeout})
	if err != nil {
		return ExtensionReport{}, err
	}
	ctx = identity.With(ctx, id)
	report := ExtensionReport{ContractVersion: ExtensionContractVersion, Passed: true}
	add := func(name, origin string, started time.Time, failure error) {
		result := ExtensionCheckResult{Name: name, Origin: origin, Passed: failure == nil, Detail: "ok", LatencyMs: time.Since(started).Milliseconds()}
		if failure != nil {
			result.Detail = failure.Error()
			report.Passed = false
		}
		report.Checks = append(report.Checks, result)
	}

	wrongVersion, err := json.Marshal(ExtensionRequest{ContractVersion: 0, Org: id.Org, Workspace: id.Workspace, Params: json.RawMessage(`{}`)})
	if err != nil {
		return ExtensionReport{}, fmt.Errorf("context-layer: extension conformance: %w", err)
	}
	for _, check := range []struct {
		name string
		body []byte
		want ExtensionErrorCode
	}{
		{extensionCheckMalformed, []byte(`{"contract_version": `), ExtensionInvalidRequest},
		{extensionCheckVersion, wrongVersion, ExtensionUnsupportedVersion},
	} {
		started := time.Now()
		_, err := conn.raw(ctx, timeout, check.body)
		add(check.name, "contract", started, expectExtensionError(err, check.want))
	}

	for _, fixture := range set.Fixtures {
		started := time.Now()
		attempt, cancel := context.WithTimeout(ctx, timeout)
		data, err := conn.Fetch(attempt, fixture.Params)
		cancel()
		if fixture.Expect.Error != "" {
			add(fixture.Name, "fixture", started, expectExtensionError(err, fixture.Expect.Error))
			continue
		}
		add(fixture.Name, "fixture", started, expectExtensionData(data, err, fixture.Expect.DataSchema))
	}
	return report, nil
}

// raw sends a body as it is, for the checks whose request the connector itself
// would never produce.
func (e extensionConnector) raw(ctx context.Context, timeout time.Duration, body []byte) (json.RawMessage, error) {
	attempt, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	status, answer, err := e.post(attempt, body)
	if err != nil {
		return nil, err
	}
	return readExtensionAnswer(status, answer)
}

func expectExtensionError(err error, want ExtensionErrorCode) error {
	if err == nil {
		return fmt.Errorf("expected error %s, got a 200 answer with data", want)
	}
	var reported ExtensionError
	if !errors.As(err, &reported) {
		return fmt.Errorf("expected error %s, got: %w", want, err)
	}
	if reported.Code != want {
		return fmt.Errorf("expected error %s, got %s (%s)", want, reported.Code, reported.Message)
	}
	return nil
}

func expectExtensionData(data json.RawMessage, err error, dataSchema json.RawMessage) error {
	if err != nil {
		return fmt.Errorf("expected data, got: %w", err)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("data is not JSON: %w", err)
	}
	if err := schema.Validate(dataSchema, value); err != nil {
		return fmt.Errorf("data does not satisfy data_schema: %w", err)
	}
	return nil
}
