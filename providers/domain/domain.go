// SPDX-License-Identifier: AGPL-3.0-or-later

// Package domain holds the pure provider model. A provider is the governed
// name a flow, an agent, or an operator fetches through. Each version declares
// a contract (the connector type it binds, the response schema, the
// operational limits) and binds one connector definition per environment. The
// lifecycle — install, bind, test, approve, deploy, pause, upgrade, retire —
// decides whether a fetch in an environment is served at all. No I/O.
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/e6qu/intraktible/platform/schema"
)

// Stage is one provider version's lifecycle stage in one environment.
type Stage string

const (
	StageDeployed Stage = "deployed"
	StagePaused   Stage = "paused"
	StageRetired  Stage = "retired"
)

// Environment is a decision environment a provider binds to.
type Environment string

const (
	EnvSandbox    Environment = "sandbox"
	EnvStaging    Environment = "staging"
	EnvProduction Environment = "production"
)

// Environments lists every environment in promotion order.
var Environments = []Environment{EnvSandbox, EnvStaging, EnvProduction}

// Valid reports whether e is a known environment.
func (e Environment) Valid() bool {
	return e == EnvSandbox || e == EnvStaging || e == EnvProduction
}

// Conformance is the operational contract a provider version commits to. Every
// field is enforced on each fetch the provider serves.
type Conformance struct {
	// Schema is the JSON Schema every response must satisfy.
	Schema json.RawMessage `json:"schema"`
	// IdempotencyHeader, when set, is the request header that carries the
	// idempotency key, so a retried fetch is deduplicated by the provider.
	IdempotencyHeader string `json:"idempotency_header,omitempty"`
	// MaxRetries bounds automatic retries of a transient failure (0 = no retry).
	MaxRetries int `json:"max_retries"`
	// TimeoutSeconds bounds one attempt.
	TimeoutSeconds int `json:"timeout_seconds"`
	// CircuitBreakerFailureThreshold opens the circuit after this many
	// consecutive failed fetches (0 = no circuit breaker).
	CircuitBreakerFailureThreshold int `json:"circuit_breaker_failure_threshold,omitempty"`
	// CostPerFetchUSD is the operator-declared price of one successful fetch.
	CostPerFetchUSD float64 `json:"cost_per_fetch_usd,omitempty"`
}

// Limits on the contract, so a manifest cannot declare one the fetch path
// would not honour in practice.
const (
	MaxTimeoutSeconds = 120
	MaxRetriesAllowed = 5
)

// Validate checks the conformance contract is satisfiable.
func (c Conformance) Validate() error {
	if _, err := schema.Parse(c.Schema); err != nil {
		return fmt.Errorf("providers: conformance schema: %w", err)
	}
	if c.TimeoutSeconds <= 0 || c.TimeoutSeconds > MaxTimeoutSeconds {
		return fmt.Errorf("providers: conformance timeout_seconds must be between 1 and %d", MaxTimeoutSeconds)
	}
	if c.MaxRetries < 0 || c.MaxRetries > MaxRetriesAllowed {
		return fmt.Errorf("providers: conformance max_retries must be between 0 and %d", MaxRetriesAllowed)
	}
	if c.CircuitBreakerFailureThreshold < 0 {
		return errors.New("providers: conformance circuit_breaker_failure_threshold must be non-negative")
	}
	if c.CostPerFetchUSD < 0 {
		return errors.New("providers: conformance cost_per_fetch_usd must be non-negative")
	}
	return nil
}

// Manifest is one immutable provider version: its name, the connector type a
// binding must have, the fixture its conformance test sends, and the contract.
type Manifest struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	// ConnectorType is the type of connector definition this version binds.
	ConnectorType string `json:"connector_type"`
	Description   string `json:"description"`
	// Fixture is the request the conformance test sends: the params a fetch
	// would carry. It must be a JSON object.
	Fixture     json.RawMessage `json:"fixture"`
	Conformance Conformance     `json:"conformance"`
	DefinedBy   string          `json:"defined_by"`
	DefinedAt   time.Time       `json:"defined_at"`
}

// Validate checks the manifest is complete and well-formed.
func (m Manifest) Validate() error {
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("providers: manifest name is required")
	}
	if !isValidKey(m.Name) {
		return fmt.Errorf("providers: manifest name %q must be lowercase alphanumeric with dashes", m.Name)
	}
	if m.Version < 1 {
		return fmt.Errorf("providers: manifest version %d must be positive", m.Version)
	}
	if strings.TrimSpace(m.ConnectorType) == "" {
		return errors.New("providers: manifest connector_type is required")
	}
	if strings.TrimSpace(m.Description) == "" {
		return errors.New("providers: manifest description is required")
	}
	var fixture map[string]any
	if err := json.Unmarshal(m.Fixture, &fixture); err != nil || fixture == nil {
		return errors.New("providers: manifest fixture must be a JSON object (the params the conformance test sends)")
	}
	return m.Conformance.Validate()
}

// Binding ties a provider version to one connector definition in one
// environment. It is set once per version and environment: a different
// definition is a new version.
type Binding struct {
	Environment Environment `json:"environment"`
	// Connector is the name of the bound connector definition.
	Connector string    `json:"connector"`
	BoundBy   string    `json:"bound_by"`
	BoundAt   time.Time `json:"bound_at"`
}

// TestEvidence is the result of one conformance test: the version's fixture
// fetched through the environment's binding under the version's contract, and
// the response checked against the schema. The platform produces every field.
type TestEvidence struct {
	Environment Environment `json:"environment"`
	Passed      bool        `json:"passed"`
	// Connector and ConnectorRevision identify the definition that was tested.
	// A redefinition changes the revision, and the evidence no longer covers it.
	Connector         string    `json:"connector"`
	ConnectorRevision uint64    `json:"connector_revision"`
	Attempts          int       `json:"attempts"`
	LatencyMs         int64     `json:"latency_ms"`
	Details           string    `json:"details"`
	TestedBy          string    `json:"tested_by"`
	TestedAt          time.Time `json:"tested_at"`
}

// Approval is the four-eyes gate between tested and deployed: an independent
// actor (not the version's author) confirms the provider version may serve.
type Approval struct {
	RequestID  string    `json:"request_id"`
	ApprovedBy string    `json:"approved_by"`
	Reason     string    `json:"reason"`
	ApprovedAt time.Time `json:"approved_at"`
}

// Source names who asked for a fetch.
type Source string

const (
	SourceDecision    Source = "decision"
	SourceAgent       Source = "agent"
	SourceManual      Source = "manual"
	SourceConformance Source = "conformance"
)

// Result is how a fetch ended.
type Result string

const (
	// ResultOK is a response that satisfied the contract.
	ResultOK Result = "ok"
	// ResultFailed is a fetch the connector was asked for and that did not
	// produce a conforming response.
	ResultFailed Result = "failed"
	// ResultRefused is a fetch governance did not let reach the connector.
	ResultRefused Result = "refused"
)

// Refusal is why governance did not serve a fetch.
type Refusal string

const (
	// RefusalNotDeployed: the provider has no version deployed in the environment.
	RefusalNotDeployed Refusal = "not_deployed"
	// RefusalPaused: the provider's version in the environment is paused.
	RefusalPaused Refusal = "paused"
	// RefusalRetired: the provider's version in the environment was retired
	// and no other version has been deployed.
	RefusalRetired Refusal = "retired"
	// RefusalUnbound: the reference is a bare connector, which serves the
	// sandbox only.
	RefusalUnbound Refusal = "unbound"
	// RefusalBound: the reference is a connector definition a provider binds;
	// it is reachable only through that provider.
	RefusalBound Refusal = "bound_to_provider"
)

// RefusedError is the typed error of a fetch governance refused.
type RefusedError struct {
	Refusal     Refusal
	Reference   string
	Environment Environment
	// Provider and Version identify the provider concerned, when there is one.
	Provider string
	Version  int
}

func (e RefusedError) Error() string {
	switch e.Refusal {
	case RefusalNotDeployed:
		return fmt.Sprintf("providers: provider %q has no version deployed in %s", e.Provider, e.Environment)
	case RefusalPaused:
		return fmt.Sprintf("providers: provider %q version %d is paused in %s", e.Provider, e.Version, e.Environment)
	case RefusalRetired:
		return fmt.Sprintf("providers: provider %q version %d is retired in %s", e.Provider, e.Version, e.Environment)
	case RefusalUnbound:
		return fmt.Sprintf(
			"providers: connector %q is not bound by a deployed provider; an unbound connector serves the sandbox only, not %s",
			e.Reference, e.Environment,
		)
	case RefusalBound:
		return fmt.Sprintf(
			"providers: connector %q is bound by provider %q and is reachable only through it", e.Reference, e.Provider,
		)
	default:
		return fmt.Sprintf("providers: fetch of %q refused in %s (%s)", e.Reference, e.Environment, e.Refusal)
	}
}

// FetchRefused marks the error for callers that recognise a refusal
// structurally, without importing this package.
func (RefusedError) FetchRefused() bool { return true }

// isValidKey mirrors tenancy's slug rule: lowercase alphanumerics and dashes.
func isValidKey(key string) bool {
	if len(key) < 2 || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
