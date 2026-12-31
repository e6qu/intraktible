// SPDX-License-Identifier: AGPL-3.0-or-later

// Package events defines immutable provider lifecycle event payloads.
package events

import (
	"github.com/e6qu/intraktible/providers/domain"
)

// StreamProviders is the provider lifecycle stream.
const StreamProviders = "providers"

// StreamFetches carries one event per fetch asked of the governed fetch path.
// It is its own stream so that the lifecycle commands, which fold
// StreamProviders, do not read through the fetch traffic.
const StreamFetches = "providers.fetches"

// TypeFetchRecorded is the outcome of one fetch.
const TypeFetchRecorded = "providers.fetch_recorded"

const (
	TypeProviderInstalled = "providers.installed"
	TypeProviderBound     = "providers.bound"
	TypeProviderTested    = "providers.tested"
	TypeProviderApproved  = "providers.approved"
	TypeProviderDeployed  = "providers.deployed"
	TypeProviderPaused    = "providers.paused"
	TypeProviderResumed   = "providers.resumed"
	TypeProviderUpgraded  = "providers.upgraded"
	TypeProviderRetired   = "providers.retired"
)

// Installed records a new immutable provider manifest version.
type Installed struct {
	Manifest domain.Manifest `json:"manifest"`
}

// Bound records the connector definition a provider version serves an
// environment from.
type Bound struct {
	Name    string         `json:"name"`
	Version int            `json:"version"`
	Binding domain.Binding `json:"binding"`
}

// Tested records one conformance test of a provider version in an environment,
// passed or failed.
type Tested struct {
	Name     string              `json:"name"`
	Version  int                 `json:"version"`
	Evidence domain.TestEvidence `json:"evidence"`
}

// Approved records the four-eyes approval of a provider version for an environment.
type Approved struct {
	Name     string          `json:"name"`
	Version  int             `json:"version"`
	Approval domain.Approval `json:"approval"`
}

// Deployed records a provider version going live in an environment.
type Deployed struct {
	Name        string             `json:"name"`
	Version     int                `json:"version"`
	Environment domain.Environment `json:"environment"`
	DeployedBy  string             `json:"deployed_by"`
}

// Paused records a provider version paused in an environment.
type Paused struct {
	Name        string             `json:"name"`
	Version     int                `json:"version"`
	Environment domain.Environment `json:"environment"`
	Reason      string             `json:"reason"`
	PausedBy    string             `json:"paused_by"`
}

// Resumed records a provider version resumed from paused.
type Resumed struct {
	Name        string             `json:"name"`
	Version     int                `json:"version"`
	Environment domain.Environment `json:"environment"`
	ResumedBy   string             `json:"resumed_by"`
}

// Upgraded records a provider's environment moving to a newer approved version.
type Upgraded struct {
	Name        string             `json:"name"`
	FromVersion int                `json:"from_version"`
	ToVersion   int                `json:"to_version"`
	Environment domain.Environment `json:"environment"`
	UpgradedBy  string             `json:"upgraded_by"`
}

// Retired records a provider version removed from service in an environment.
type Retired struct {
	Name        string             `json:"name"`
	Version     int                `json:"version"`
	Environment domain.Environment `json:"environment"`
	Reason      string             `json:"reason"`
	RetiredBy   string             `json:"retired_by"`
}

// FetchRecorded is the outcome of one fetch through the governed fetch path:
// served, failed, or refused. It carries no request or response data.
type FetchRecorded struct {
	// Reference is the name the caller asked for: a provider, or a bare connector.
	Reference   string             `json:"reference"`
	Environment domain.Environment `json:"environment"`
	Source      domain.Source      `json:"source"`
	// Provider and Version are set when a provider governs the reference.
	Provider string `json:"provider,omitempty"`
	Version  int    `json:"version,omitempty"`
	// Connector is the definition the fetch resolved to, when it resolved.
	Connector string        `json:"connector,omitempty"`
	Result    domain.Result `json:"result"`
	// Failure classifies a result that is not ok: a refusal reason, or
	// timeout, unavailable, circuit_open, schema, failed.
	Failure string `json:"failure,omitempty"`
	// Detail is the error text of a result that is not ok.
	Detail    string  `json:"detail,omitempty"`
	Attempts  int     `json:"attempts"`
	LatencyMs int64   `json:"latency_ms"`
	CostUSD   float64 `json:"cost_usd,omitempty"`
}
