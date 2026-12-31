// SPDX-License-Identifier: AGPL-3.0-or-later

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/e6qu/intraktible/providers/domain"
	"github.com/e6qu/intraktible/providers/projection"
)

// ProviderView / ProviderHealth are the platform's public provider read models.
type (
	ProviderView   = projection.ProviderView
	ProviderHealth = projection.HealthView
)

// ProviderInstallAccepted is the install result (the assigned version).
type ProviderInstallAccepted struct {
	EventID string `json:"event_id"`
	Seq     uint64 `json:"seq"`
	Version int    `json:"version"`
}

// ProviderManifest is what a new provider version declares: the connector type
// it binds, the fixture its conformance test sends, and its contract.
type ProviderManifest struct {
	Name          string             `json:"name"`
	ConnectorType string             `json:"connector_type"`
	Description   string             `json:"description"`
	Fixture       json.RawMessage    `json:"fixture"`
	Conformance   domain.Conformance `json:"conformance"`
}

// InstallProvider registers a new immutable provider manifest version.
func (c *Client) InstallProvider(ctx context.Context, manifest ProviderManifest) (ProviderInstallAccepted, error) {
	return do[ProviderInstallAccepted](ctx, c, http.MethodPost, "/v1/providers", manifest)
}

// ListProviders lists provider manifest versions and lifecycle state.
func (c *Client) ListProviders(ctx context.Context) ([]ProviderView, error) {
	out, err := do[struct {
		Providers []ProviderView `json:"providers"`
	}](ctx, c, http.MethodGet, "/v1/providers", nil)
	return out.Providers, err
}

// GetProvider reads one provider manifest version.
func (c *Client) GetProvider(ctx context.Context, name string, version int) (ProviderView, error) {
	return do[ProviderView](ctx, c, http.MethodGet, providerPath(name, version), nil)
}

// BindProvider names the connector definition a provider version serves an
// environment from.
func (c *Client) BindProvider(
	ctx context.Context,
	name string,
	version int,
	environment domain.Environment,
	connector string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, providerPath(name, version)+"/bind",
		map[string]any{"environment": environment, "connector": connector})
}

// ProviderTestResult is a recorded conformance test: the evidence says whether
// it passed.
type ProviderTestResult struct {
	EventID  string              `json:"event_id"`
	Seq      uint64              `json:"seq"`
	Evidence domain.TestEvidence `json:"evidence"`
}

// TestProvider runs the conformance test of a provider version in one
// environment. The platform fetches the manifest's fixture through that
// environment's binding and records what happened, passed or failed; the
// caller supplies no result.
func (c *Client) TestProvider(
	ctx context.Context,
	name string,
	version int,
	environment domain.Environment,
) (ProviderTestResult, error) {
	return do[ProviderTestResult](ctx, c, http.MethodPost, providerPath(name, version)+"/test",
		map[string]any{"environment": environment})
}

// ApproveProvider approves a tested provider version for deployment (four-eyes).
func (c *Client) ApproveProvider(
	ctx context.Context,
	name string,
	version int,
	requestID, reason string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, providerPath(name, version)+"/approve",
		map[string]string{"request_id": requestID, "reason": reason})
}

// DeployProvider deploys an approved provider version to an environment.
func (c *Client) DeployProvider(
	ctx context.Context,
	name string,
	version int,
	environment domain.Environment,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, providerPath(name, version)+"/deploy",
		map[string]any{"environment": environment})
}

// PauseProvider pauses a deployed provider version.
func (c *Client) PauseProvider(
	ctx context.Context,
	name string,
	version int,
	environment domain.Environment,
	reason string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, providerPath(name, version)+"/pause",
		map[string]any{"environment": environment, "reason": reason})
}

// ResumeProvider resumes a paused provider version.
func (c *Client) ResumeProvider(
	ctx context.Context,
	name string,
	version int,
	environment domain.Environment,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, providerPath(name, version)+"/resume",
		map[string]any{"environment": environment})
}

// UpgradeProvider moves an environment to another provider version that may
// serve it: a newer one, or an older one to roll back.
func (c *Client) UpgradeProvider(
	ctx context.Context,
	name string,
	toVersion int,
	environment domain.Environment,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost,
		"/v1/providers/"+url.PathEscape(name)+"/upgrade",
		map[string]any{"to_version": toVersion, "environment": environment})
}

// RetireProvider retires a provider version from an environment.
func (c *Client) RetireProvider(
	ctx context.Context,
	name string,
	version int,
	environment domain.Environment,
	reason string,
) (CommandResult, error) {
	return do[CommandResult](ctx, c, http.MethodPost, providerPath(name, version)+"/retire",
		map[string]any{"environment": environment, "reason": reason})
}

// ProviderHealth lists fetch health per reference and environment, counted
// from every fetch asked of the platform.
func (c *Client) ProviderHealth(ctx context.Context) ([]ProviderHealth, error) {
	out, err := do[struct {
		Health []ProviderHealth `json:"health"`
	}](ctx, c, http.MethodGet, "/v1/providers/health", nil)
	return out.Health, err
}

func providerPath(name string, version int) string {
	return "/v1/providers/" + url.PathEscape(name) + "/" + strconv.Itoa(version)
}
