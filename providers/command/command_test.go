// SPDX-License-Identifier: AGPL-3.0-or-later

package command

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/providers/domain"
)

// catalog is a connector catalogue a test fills in and redefines.
type catalog map[string]ConnectorDefinition

func (catalog) KnownType(connectorType string) bool {
	return connectorType == "http" || connectorType == "static"
}

func (c catalog) Definition(_ context.Context, _ identity.Identity, name string) (ConnectorDefinition, bool, error) {
	definition, ok := c[name]
	return definition, ok, nil
}

var (
	installer = identity.Identity{Org: "demo", Workspace: "main", Actor: "installer"}
	checker   = identity.Identity{Org: "demo", Workspace: "main", Actor: "checker"}
)

func setup(t *testing.T) (*Handler, catalog) {
	t.Helper()
	definitions := catalog{
		"bureau-sandbox": {Type: "http", Revision: 3, SendsIdempotencyKey: true},
		"bureau-prod":    {Type: "http", Revision: 4, SendsIdempotencyKey: true},
		"bureau-prod-2":  {Type: "http", Revision: 5, SendsIdempotencyKey: true},
		"canned":         {Type: "static", Revision: 6},
	}
	h := NewHandler(eventlog.NewMemory(), definitions).WithNow(func() time.Time {
		return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	})
	return h, definitions
}

func manifest() domain.Manifest {
	return domain.Manifest{
		ConnectorType: "http",
		Description:   "Credit bureau provider",
		Fixture:       json.RawMessage(`{"ssn":"000-00-0000"}`),
		Conformance: domain.Conformance{
			Schema:          json.RawMessage(`{"type":"object","required":["score"]}`),
			TimeoutSeconds:  10,
			MaxRetries:      2,
			CostPerFetchUSD: 0.05,
		},
	}
}

func refused(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: got %v, want an error containing %q", what, err, want)
	}
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// passed is the evidence a conformance run of that binding would record.
func passed(env domain.Environment, connector string, revision uint64) domain.TestEvidence {
	return domain.TestEvidence{Environment: env, Passed: true, Connector: connector, ConnectorRevision: revision}
}

// serving installs, binds, tests, approves and deploys version 1 of "bureau"
// in production from the definition "bureau-prod".
func serving(t *testing.T, h *Handler) {
	t.Helper()
	ctx := context.Background()
	if _, _, err := h.Install(ctx, installer, "bureau", manifest()); err != nil {
		t.Fatal(err)
	}
	_, err := h.Bind(ctx, installer, "bureau", 1, domain.EnvProduction, "bureau-prod")
	must(t, "bind", err)
	_, err = h.RecordTest(ctx, installer, "bureau", 1, passed(domain.EnvProduction, "bureau-prod", 4))
	must(t, "test", err)
	_, err = h.Approve(ctx, checker, "bureau", 1, "req-1", "reviewed")
	must(t, "approve", err)
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	must(t, "deploy", err)
}

func TestDeployNeedsABindingAPassingTestAndAnIndependentApproval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _ := setup(t)
	version, _, err := h.Install(ctx, installer, "bureau", manifest())
	if err != nil || version != 1 {
		t.Fatalf("install: version %d, %v", version, err)
	}

	_, err = h.RecordTest(ctx, installer, "bureau", 1, passed(domain.EnvProduction, "bureau-prod", 4))
	refused(t, "testing an unbound environment", err, "no binding in production")

	_, err = h.Bind(ctx, installer, "bureau", 1, domain.EnvProduction, "bureau-prod")
	must(t, "bind production", err)
	_, err = h.Bind(ctx, installer, "bureau", 1, domain.EnvSandbox, "bureau-sandbox")
	must(t, "bind sandbox", err)

	_, err = h.Approve(ctx, checker, "bureau", 1, "req-1", "reviewed")
	refused(t, "approving an untested version", err, "must pass a conformance test")

	// Evidence is per environment: a sandbox pass says nothing about production.
	_, err = h.RecordTest(ctx, installer, "bureau", 1, passed(domain.EnvSandbox, "bureau-sandbox", 3))
	must(t, "sandbox test", err)
	_, err = h.Approve(ctx, installer, "bureau", 1, "req-1", "self")
	refused(t, "the author approving", err, "four-eyes")
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvSandbox)
	refused(t, "deploying an unapproved version", err, "must be approved")
	_, err = h.Approve(ctx, checker, "bureau", 1, "req-1", "reviewed")
	must(t, "approve", err)
	_, err = h.Approve(ctx, checker, "bureau", 1, "req-2", "again")
	refused(t, "approving twice", err, "already approved")

	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	refused(t, "deploying where it was not tested", err, "must pass its conformance test in production")
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvStaging)
	refused(t, "deploying where it is not bound", err, "no binding in staging")

	// A failed test replaces an earlier pass.
	_, err = h.RecordTest(ctx, installer, "bureau", 1, passed(domain.EnvProduction, "bureau-prod", 4))
	must(t, "production test", err)
	failed := passed(domain.EnvProduction, "bureau-prod", 4)
	failed.Passed = false
	_, err = h.RecordTest(ctx, installer, "bureau", 1, failed)
	must(t, "failed production test", err)
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	refused(t, "deploying after a failed test", err, "must pass its conformance test in production")

	_, err = h.RecordTest(ctx, installer, "bureau", 1, passed(domain.EnvProduction, "bureau-prod", 4))
	must(t, "production test", err)
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	must(t, "deploy production", err)
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	refused(t, "deploying twice", err, "already holds production")
}

func TestARedefinedConnectorMustBeTestedAgainBeforeDeploy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, definitions := setup(t)
	_, _, err := h.Install(ctx, installer, "bureau", manifest())
	must(t, "install", err)
	_, err = h.Bind(ctx, installer, "bureau", 1, domain.EnvProduction, "bureau-prod")
	must(t, "bind", err)
	_, err = h.RecordTest(ctx, installer, "bureau", 1, passed(domain.EnvProduction, "bureau-prod", 4))
	must(t, "test", err)
	_, err = h.Approve(ctx, checker, "bureau", 1, "req-1", "reviewed")
	must(t, "approve", err)

	definitions["bureau-prod"] = ConnectorDefinition{Type: "http", Revision: 9, SendsIdempotencyKey: true}
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	refused(t, "deploying a definition changed since the test", err, "run the conformance test again")

	_, err = h.RecordTest(ctx, installer, "bureau", 1, passed(domain.EnvProduction, "bureau-prod", 9))
	must(t, "retest", err)
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	must(t, "deploy", err)
}

func TestABindingIsCheckedAgainstTheDefinitionItNames(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _ := setup(t)
	_, _, err := h.Install(ctx, installer, "bureau", manifest())
	must(t, "install", err)

	_, err = h.Bind(ctx, installer, "bureau", 1, domain.EnvProduction, "ghost")
	refused(t, "binding a definition that does not exist", err, `unknown connector "ghost"`)
	_, err = h.Bind(ctx, installer, "bureau", 1, domain.EnvProduction, "canned")
	refused(t, "binding a definition of another type", err, `is of type "static"`)
	_, err = h.Bind(ctx, installer, "bureau", 1, "moon", "bureau-prod")
	refused(t, "binding an environment that does not exist", err, "invalid environment")

	_, err = h.Bind(ctx, installer, "bureau", 1, domain.EnvProduction, "bureau-prod")
	must(t, "bind", err)
	_, err = h.Bind(ctx, installer, "bureau", 1, domain.EnvProduction, "bureau-prod-2")
	refused(t, "rebinding an environment", err, "a different binding is a new version")

	// One definition belongs to one provider.
	_, _, err = h.Install(ctx, installer, "other-bureau", manifest())
	must(t, "install another provider", err)
	_, err = h.Bind(ctx, installer, "other-bureau", 1, domain.EnvProduction, "bureau-prod")
	refused(t, "binding another provider's definition", err, `already bound by provider "bureau"`)

	// A contract that declares an idempotency header needs a connector that
	// can send one.
	idempotent := manifest()
	idempotent.ConnectorType = "static"
	idempotent.Conformance.IdempotencyHeader = "Idempotency-Key"
	_, _, err = h.Install(ctx, installer, "canned-data", idempotent)
	must(t, "install a static provider", err)
	_, err = h.Bind(ctx, installer, "canned-data", 1, domain.EnvSandbox, "canned")
	refused(t, "binding a connector that cannot send the header", err, "cannot send")
}

func TestPauseResumeUpgradeAndRetireMoveOneEnvironment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _ := setup(t)
	serving(t, h)

	_, err := h.Resume(ctx, installer, "bureau", 1, domain.EnvProduction)
	refused(t, "resuming a version that is not paused", err, "not paused")
	_, err = h.Pause(ctx, installer, "bureau", 1, domain.EnvSandbox, "wrong place")
	refused(t, "pausing where it does not serve", err, "not serving sandbox")
	// Pause and resume repeat: each is a new transition, not a replay of the first.
	for round := 0; round < 2; round++ {
		_, err = h.Pause(ctx, installer, "bureau", 1, domain.EnvProduction, "upstream incident")
		must(t, "pause", err)
		_, err = h.Pause(ctx, installer, "bureau", 1, domain.EnvProduction, "again")
		refused(t, "pausing a paused version", err, "not serving production")
		_, err = h.Resume(ctx, installer, "bureau", 1, domain.EnvProduction)
		must(t, "resume", err)
	}

	// Version 2 binds another definition and takes production over by upgrade.
	version, _, err := h.Install(ctx, installer, "bureau", manifest())
	if err != nil || version != 2 {
		t.Fatalf("install: version %d, %v", version, err)
	}
	_, err = h.Bind(ctx, installer, "bureau", 2, domain.EnvProduction, "bureau-prod-2")
	must(t, "bind v2", err)
	_, err = h.Upgrade(ctx, installer, "bureau", 2, domain.EnvProduction)
	refused(t, "upgrading to an unapproved version", err, "must be approved")
	_, err = h.RecordTest(ctx, installer, "bureau", 2, passed(domain.EnvProduction, "bureau-prod-2", 5))
	must(t, "test v2", err)
	_, err = h.Approve(ctx, checker, "bureau", 2, "req-2", "reviewed")
	must(t, "approve v2", err)
	_, err = h.Deploy(ctx, installer, "bureau", 2, domain.EnvProduction)
	refused(t, "deploying beside the version that holds the environment", err, "upgrade to move it")
	_, err = h.Upgrade(ctx, installer, "bureau", 2, domain.EnvStaging)
	refused(t, "upgrading an environment nothing serves", err, "deploy version 2 instead")

	_, err = h.Pause(ctx, installer, "bureau", 1, domain.EnvProduction, "hold")
	must(t, "pause v1", err)
	_, err = h.Upgrade(ctx, installer, "bureau", 2, domain.EnvProduction)
	refused(t, "upgrading away from a paused version", err, "resume or retire it")
	_, err = h.Resume(ctx, installer, "bureau", 1, domain.EnvProduction)
	must(t, "resume v1", err)
	_, err = h.Upgrade(ctx, installer, "bureau", 2, domain.EnvProduction)
	must(t, "upgrade to v2", err)
	_, err = h.Pause(ctx, installer, "bureau", 1, domain.EnvProduction, "stale")
	refused(t, "pausing the version that was upgraded away from", err, "not serving production")

	// Rolling back is an upgrade to the older version, and can be repeated.
	_, err = h.Upgrade(ctx, installer, "bureau", 1, domain.EnvProduction)
	must(t, "roll back to v1", err)
	_, err = h.Upgrade(ctx, installer, "bureau", 2, domain.EnvProduction)
	must(t, "forward to v2 again", err)

	// Retiring frees the environment for another version, and is final for
	// the retired one.
	_, err = h.Retire(ctx, installer, "bureau", 2, domain.EnvProduction, "superseded")
	must(t, "retire v2", err)
	_, err = h.Retire(ctx, installer, "bureau", 2, domain.EnvProduction, "again")
	refused(t, "retiring twice", err, "already retired")
	_, err = h.Deploy(ctx, installer, "bureau", 2, domain.EnvProduction)
	refused(t, "deploying a retired version", err, "is retired in production")
	_, err = h.Deploy(ctx, installer, "bureau", 1, domain.EnvProduction)
	must(t, "deploy v1 after v2 retired", err)
}

func TestManifestValidationFailsLoudly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _ := setup(t)
	cases := map[string]func(*domain.Manifest){
		"connector_type is required":      func(m *domain.Manifest) { m.ConnectorType = "" },
		"is not a connector type":         func(m *domain.Manifest) { m.ConnectorType = "carrier-pigeon" },
		"description is required":         func(m *domain.Manifest) { m.Description = "" },
		"fixture must be a JSON object":   func(m *domain.Manifest) { m.Fixture = json.RawMessage(`[1]`) },
		"conformance schema":              func(m *domain.Manifest) { m.Conformance.Schema = json.RawMessage(`"object"`) },
		"timeout_seconds must be between": func(m *domain.Manifest) { m.Conformance.TimeoutSeconds = 0 },
		"max_retries must be between":     func(m *domain.Manifest) { m.Conformance.MaxRetries = 99 },
		"cost_per_fetch_usd":              func(m *domain.Manifest) { m.Conformance.CostPerFetchUSD = -1 },
		"circuit_breaker_failure_thresh":  func(m *domain.Manifest) { m.Conformance.CircuitBreakerFailureThreshold = -1 },
	}
	for want, breakIt := range cases {
		m := manifest()
		breakIt(&m)
		_, _, err := h.Install(ctx, installer, "bureau", m)
		refused(t, want, err, want)
	}
	_, _, err := h.Install(ctx, installer, "Not A Slug", manifest())
	refused(t, "a name that is not a slug", err, "lowercase alphanumeric")
}

func TestProvidersAreScopedToTheCallersTenant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _ := setup(t)
	serving(t, h)

	for _, other := range []identity.Identity{
		{Org: "other", Workspace: "main", Actor: "installer"},
		{Org: "demo", Workspace: "second", Actor: "installer"},
	} {
		who := other.Org + "/" + other.Workspace
		_, err := h.Bind(ctx, other, "bureau", 1, domain.EnvSandbox, "bureau-sandbox")
		refused(t, who+" binding", err, "unknown provider")
		_, err = h.Pause(ctx, other, "bureau", 1, domain.EnvProduction, "not mine")
		refused(t, who+" pausing", err, "unknown provider")
		_, err = h.Retire(ctx, other, "bureau", 1, domain.EnvProduction, "not mine")
		refused(t, who+" retiring", err, "unknown provider")

		// The same name is free, numbered from 1, and may bind the same
		// definition name: the other tenant's bindings do not claim it.
		version, _, err := h.Install(ctx, other, "bureau", manifest())
		if err != nil || version != 1 {
			t.Fatalf("%s installing its own provider: version %d, %v", who, version, err)
		}
		_, err = h.Bind(ctx, other, "bureau", 1, domain.EnvProduction, "bureau-prod")
		must(t, who+" binding its own provider", err)
	}

	// The owner's provider is untouched by any of it.
	_, err := h.Pause(ctx, installer, "bureau", 1, domain.EnvProduction, "mine")
	must(t, "the owner pausing", err)
}
