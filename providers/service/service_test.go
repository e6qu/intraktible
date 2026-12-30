// SPDX-License-Identifier: AGPL-3.0-or-later

package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
	"github.com/e6qu/intraktible/providers/command"
	"github.com/e6qu/intraktible/providers/projection"
	"github.com/e6qu/intraktible/providers/service"
)

// connectorTester answers a conformance fetch for the connectors it knows and
// records which were fetched, so a test can tell a fetch from a declaration.
type connectorTester struct {
	responses map[string]string
	mu        sync.Mutex
	fetched   []string
}

func (c *connectorTester) fetchedSoFar() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.fetched...)
}

func (c *connectorTester) Fetch(
	_ context.Context, _ identity.Identity, connector string, _ json.RawMessage,
) (json.RawMessage, error) {
	c.mu.Lock()
	c.fetched = append(c.fetched, connector)
	c.mu.Unlock()
	response, ok := c.responses[connector]
	if !ok {
		return nil, errors.New("connection refused")
	}
	return json.RawMessage(response), nil
}

func startProvidersWith(t *testing.T, tester *connectorTester) *testutil.API {
	log, st := testutil.NewLogStore(t)
	svc := service.New(command.NewHandler(log), st, tester)
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "installer"}
	return testutil.StartAPI(t, log, st, "test-key", id, svc.Routes, projection.Projector{})
}

func startProviders(t *testing.T) *testutil.API {
	return startProvidersWith(t, &connectorTester{responses: map[string]string{"credit-bureau": `{"score":750}`}})
}

func installProvider(t *testing.T, api *testutil.API, name, connector string) {
	t.Helper()
	api.Request(t, "POST", "/v1/providers", map[string]any{
		"name": name, "connector": connector, "description": name + " provider",
		"conformance": map[string]any{"schema": `{"type":"object"}`, "timeout_seconds": 10},
	}, 202, nil)
}

// The test result is what the connector did. A caller cannot state it, and a
// connector that fails or answers with something other than JSON does not pass.
func TestConformanceEvidenceComesFromTheFetchNotTheCaller(t *testing.T) {
	tester := &connectorTester{responses: map[string]string{
		"credit-bureau": `{"score":750}`, "garbled": `<html>`,
	}}
	api := startProvidersWith(t, tester)
	installProvider(t, api, "bureau", "credit-bureau")
	installProvider(t, api, "down", "unreachable")
	installProvider(t, api, "noise", "garbled")

	tested := func(name string) bool {
		var view struct {
			Tested bool `json:"tested"`
		}
		api.Request(t, "GET", "/v1/providers/"+name+"/1", nil, 200, &view)
		return view.Tested
	}
	failure := func(name string) string {
		var body struct {
			Error string `json:"error"`
		}
		api.Request(t, "POST", "/v1/providers/"+name+"/1/test", map[string]any{}, 400, &body)
		return body.Error
	}

	// A stated result is refused before anything is fetched.
	api.Request(t, "POST", "/v1/providers/bureau/1/test", map[string]any{"passed": true}, 400, nil)
	if fetched := tester.fetchedSoFar(); len(fetched) != 0 || tested("bureau") {
		t.Fatalf("a declared result was acted on: fetched %q, tested %v", fetched, tested("bureau"))
	}

	if got := failure("down"); !strings.Contains(got, `fetching connector "unreachable": connection refused`) {
		t.Fatalf("failed fetch reported as %q", got)
	}
	if got := failure("noise"); !strings.Contains(got, "did not return valid JSON") {
		t.Fatalf("garbled response reported as %q", got)
	}
	if tested("down") || tested("noise") {
		t.Fatal("a failed conformance test marked the provider tested")
	}

	api.Request(t, "POST", "/v1/providers/bureau/1/test", map[string]any{}, 202, nil)
	if !tested("bureau") {
		t.Fatal("a passing conformance fetch did not mark the provider tested")
	}
	if fetched, want := tester.fetchedSoFar(), "unreachable,garbled,credit-bureau"; strings.Join(fetched, ",") != want {
		t.Fatalf("fetched %q, want %q", fetched, want)
	}

	// A configuration must be stated; an absent one is not an empty one.
	api.Request(t, "POST", "/v1/providers/bureau/1/configure", map[string]any{"environment": "production"}, 400, nil)
}

func TestProviderLifecycleOverHTTP(t *testing.T) {
	api := startProviders(t)

	// Install v1.
	var installed struct {
		Version int `json:"version"`
	}
	api.Request(t, "POST", "/v1/providers", map[string]any{
		"name":        "bureau",
		"connector":   "credit-bureau",
		"description": "Credit bureau provider",
		"conformance": map[string]any{
			"schema":             `{"type":"object","properties":{"score":{"type":"number"}}}`,
			"timeout_seconds":    10,
			"max_retries":        2,
			"cost_per_fetch_usd": 0.05,
		},
	}, 202, &installed)
	if installed.Version != 1 {
		t.Fatalf("installed version = %d, want 1", installed.Version)
	}

	// Configure for production.
	api.Request(t, "POST", "/v1/providers/bureau/1/configure", map[string]any{
		"environment": "production", "config": map[string]any{"url": "https://bureau.example"},
	}, 202, nil)

	// Deploy is refused before a passing test + approval.
	api.Request(t, "POST", "/v1/providers/bureau/1/deploy", map[string]any{
		"environment": "production",
	}, 400, nil)

	// Pass the conformance test.
	api.Request(t, "POST", "/v1/providers/bureau/1/test", map[string]any{}, 202, nil)

	// The installer cannot self-approve; the independent checker can.
	api.Request(t, "POST", "/v1/providers/bureau/1/approve", map[string]any{
		"request_id": "req-1", "reason": "self approval must be refused",
	}, 400, nil)
	checker := api.AddKey("checker-key", auth.APIKey{
		ID: "checker", Identity: identity.Identity{Org: "demo", Workspace: "main", Actor: "checker"},
		Scope: auth.ScopeAll, Role: auth.RoleApprover,
	})
	checker.Request(t, "POST", "/v1/providers/bureau/1/approve", map[string]any{
		"request_id": "req-1", "reason": "independent review passed",
	}, 202, nil)

	// Deploy to production.
	checker.Request(t, "POST", "/v1/providers/bureau/1/deploy", map[string]any{
		"environment": "production",
	}, 202, nil)

	// The version view reflects the deployment.
	var view struct {
		Version     int               `json:"version"`
		Tested      bool              `json:"tested"`
		Approved    bool              `json:"approved"`
		Deployments map[string]string `json:"deployments"`
	}
	api.Request(t, "GET", "/v1/providers/bureau/1", nil, 200, &view)
	if !view.Tested || !view.Approved || view.Deployments["production"] != "deployed" {
		t.Fatalf("provider view = %+v, want tested+approved+deployed", view)
	}

	// Pause and resume.
	checker.Request(t, "POST", "/v1/providers/bureau/1/pause", map[string]any{
		"environment": "production", "reason": "maintenance",
	}, 202, nil)
	checker.Request(t, "POST", "/v1/providers/bureau/1/resume", map[string]any{
		"environment": "production",
	}, 202, nil)

	// List shows the provider.
	var list struct {
		Providers []struct {
			Name string `json:"name"`
		} `json:"providers"`
	}
	api.Request(t, "GET", "/v1/providers", nil, 200, &list)
	found := false
	for _, p := range list.Providers {
		if p.Name == "bureau" {
			found = true
		}
	}
	if !found {
		t.Fatalf("providers list = %+v, want bureau", list.Providers)
	}
}
