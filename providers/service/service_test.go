// SPDX-License-Identifier: AGPL-3.0-or-later

package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	contextcmd "github.com/e6qu/intraktible/context-layer/command"
	"github.com/e6qu/intraktible/context-layer/connectors"
	contextservice "github.com/e6qu/intraktible/context-layer/service"
	"github.com/e6qu/intraktible/platform/auth"
	"github.com/e6qu/intraktible/platform/effect"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/testutil"
	"github.com/e6qu/intraktible/providers/domain"
	"github.com/e6qu/intraktible/providers/gateway"
	"github.com/e6qu/intraktible/providers/projection"
	"github.com/e6qu/intraktible/providers/service"
)

var installer = identity.Identity{Org: "demo", Workspace: "main", Actor: "installer"}

// upstream is an HTTP endpoint a connector definition points at. It counts the
// requests it receives and answers with whatever the test last told it to.
type upstream struct {
	*httptest.Server
	hits    atomic.Int64
	mu      sync.Mutex
	status  int
	body    string
	delay   time.Duration
	headers []http.Header
}

func newUpstream(t *testing.T, body string) *upstream {
	t.Helper()
	u := &upstream{status: http.StatusOK, body: body}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.hits.Add(1)
		u.mu.Lock()
		status, body, delay := u.status, u.body, u.delay
		u.headers = append(u.headers, r.Header.Clone())
		u.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(u.Close)
	return u
}

func (u *upstream) answer(status int, body string, delay time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.status, u.body, u.delay = status, body, delay
}

func (u *upstream) lastHeader(name string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.headers) == 0 {
		return ""
	}
	return u.headers[len(u.headers)-1].Get(name)
}

// platform is the providers and connector HTTP surfaces over one log and store,
// composed as the server composes them, plus the gateway itself.
type platform struct {
	*testutil.API
	checker *testutil.API
	gateway *gateway.Gateway
}

func start(t *testing.T) platform {
	t.Helper()
	log, st := testutil.NewLogStore(t)
	// The test upstreams listen on loopback, which the default egress policy blocks.
	conn := connectors.Provider{Store: st, Egress: connectors.EgressPolicy{AllowPrivate: true}}
	cmd, gw := gateway.Wire(log, st, conn, func() time.Time { return time.Now().UTC() })
	routes := func(mux *http.ServeMux) {
		service.New(cmd, st, gw).Routes(mux)
		contextservice.New(contextcmd.NewHandler(log), st, gw.Manual()).Routes(mux)
	}
	api := testutil.StartAPI(t, log, st, "test-key", installer, routes, projection.Projector{}, connectors.Projector{})
	checker := api.AddKey("checker-key", auth.APIKey{
		ID: "checker", Identity: identity.Identity{Org: "demo", Workspace: "main", Actor: "checker"},
		Scope: auth.ScopeAll, Role: auth.RoleAdmin,
	})
	return platform{API: api, checker: checker, gateway: gw}
}

func (p platform) defineHTTP(t *testing.T, name string, target *upstream) {
	t.Helper()
	p.Request(t, "POST", "/v1/context/connectors", map[string]any{
		"name": name, "type": "http", "config": map[string]any{"url": target.URL, "method": "POST"},
	}, 202, nil)
}

// contract is a manifest's conformance block with a strict response schema.
func contract(overrides map[string]any) map[string]any {
	c := map[string]any{
		"schema": map[string]any{
			"type": "object", "required": []string{"score"},
			"properties": map[string]any{"score": map[string]any{"type": "number"}},
		},
		"timeout_seconds": 5,
	}
	for k, v := range overrides {
		c[k] = v
	}
	return c
}

func (p platform) install(t *testing.T, name string, conformance map[string]any) int {
	t.Helper()
	var installed struct {
		Version int `json:"version"`
	}
	p.Request(t, "POST", "/v1/providers", map[string]any{
		"name": name, "connector_type": "http", "description": name + " provider",
		"fixture": map[string]any{"ssn": "000-00-0000"}, "conformance": conformance,
	}, 202, &installed)
	return installed.Version
}

func (p platform) act(t *testing.T, name string, version int, action string, body map[string]any, wantStatus int) {
	t.Helper()
	p.Request(t, "POST", "/v1/providers/"+name+"/"+itoa(version)+"/"+action, body, wantStatus, nil)
}

func itoa(n int) string { return string(rune('0' + n)) }

type testResult struct {
	Evidence domain.TestEvidence `json:"evidence"`
}

func (p platform) test(t *testing.T, name string, version int, env string) domain.TestEvidence {
	t.Helper()
	var result testResult
	p.Request(t, "POST", "/v1/providers/"+name+"/"+itoa(version)+"/test", map[string]any{"environment": env}, 200, &result)
	return result.Evidence
}

// serve takes a provider version from installed to deployed in env, bound to
// the named connector definition.
func (p platform) serve(t *testing.T, name string, version int, env, connector string) {
	t.Helper()
	p.act(t, name, version, "bind", map[string]any{"environment": env, "connector": connector}, 202)
	if evidence := p.test(t, name, version, env); !evidence.Passed {
		t.Fatalf("conformance test of %s v%d in %s failed: %s", name, version, env, evidence.Details)
	}
	var view projection.ProviderView
	p.Request(t, "GET", "/v1/providers/"+name+"/"+itoa(version), nil, 200, &view)
	if !view.Approved {
		p.checker.Request(t, "POST", "/v1/providers/"+name+"/"+itoa(version)+"/approve",
			map[string]any{"request_id": "req-" + name, "reason": "reviewed"}, 202, nil)
	}
	p.act(t, name, version, "deploy", map[string]any{"environment": env}, 202)
}

type fetched struct {
	Response json.RawMessage `json:"response"`
	Error    string          `json:"error"`
}

func (p platform) fetch(t *testing.T, name, env string, wantStatus int) fetched {
	t.Helper()
	var out fetched
	p.Request(t, "POST", "/v1/context/connectors/"+name+"/fetch",
		map[string]any{"environment": env, "params": map[string]any{"ssn": "123"}}, wantStatus, &out)
	return out
}

func (p platform) health(t *testing.T, name, env string) projection.HealthView {
	t.Helper()
	var list struct {
		Health []projection.HealthView `json:"health"`
	}
	p.Request(t, "GET", "/v1/providers/health", nil, 200, &list)
	for _, h := range list.Health {
		if h.Name == name && string(h.Environment) == env {
			return h
		}
	}
	return projection.HealthView{}
}

// A provider gives a connector its environment: the same reference reaches the
// sandbox endpoint from the sandbox and the production endpoint from
// production, and nothing reaches an environment the provider is not deployed in.
func TestAProviderServesEachEnvironmentFromItsOwnBinding(t *testing.T) {
	p := start(t)
	sandbox, production := newUpstream(t, `{"score":1}`), newUpstream(t, `{"score":2}`)
	p.defineHTTP(t, "bureau-sandbox", sandbox)
	p.defineHTTP(t, "bureau-prod", production)
	version := p.install(t, "bureau", contract(nil))
	p.serve(t, "bureau", version, "sandbox", "bureau-sandbox")
	p.serve(t, "bureau", version, "production", "bureau-prod")
	sandboxBefore, productionBefore := sandbox.hits.Load(), production.hits.Load()

	if got := p.fetch(t, "bureau", "sandbox", 200); string(got.Response) != `{"score":1}` {
		t.Fatalf("the sandbox fetch answered %s, want the sandbox endpoint's response", got.Response)
	}
	if got := p.fetch(t, "bureau", "production", 200); string(got.Response) != `{"score":2}` {
		t.Fatalf("the production fetch answered %s, want the production endpoint's response", got.Response)
	}
	if sandbox.hits.Load() != sandboxBefore+1 || production.hits.Load() != productionBefore+1 {
		t.Fatalf("each endpoint should have been called once more: sandbox %d→%d, production %d→%d",
			sandboxBefore, sandbox.hits.Load(), productionBefore, production.hits.Load())
	}

	// Staging has no deployment: the fetch is refused and reaches no endpoint.
	refusal := p.fetch(t, "bureau", "staging", 409)
	if !strings.Contains(refusal.Error, "no version deployed in staging") {
		t.Fatalf("the staging fetch said %q, want a not-deployed refusal", refusal.Error)
	}
	// A bound definition is reachable only through its provider, so the
	// production endpoint cannot be called from the sandbox by its own name.
	direct := p.fetch(t, "bureau-prod", "sandbox", 409)
	if !strings.Contains(direct.Error, `bound by provider "bureau"`) {
		t.Fatalf("the direct fetch said %q, want a bound-to-provider refusal", direct.Error)
	}
	if sandbox.hits.Load() != sandboxBefore+1 || production.hits.Load() != productionBefore+1 {
		t.Fatal("a refused fetch reached an endpoint")
	}
}

// An unbound connector serves the sandbox and nothing else.
func TestAnUnboundConnectorServesTheSandboxOnly(t *testing.T) {
	p := start(t)
	target := newUpstream(t, `{"anything":true}`)
	p.defineHTTP(t, "scratch", target)

	if got := p.fetch(t, "scratch", "sandbox", 200); string(got.Response) != `{"anything":true}` {
		t.Fatalf("the sandbox fetch answered %s", got.Response)
	}
	for _, env := range []string{"staging", "production"} {
		refusal := p.fetch(t, "scratch", env, 409)
		if !strings.Contains(refusal.Error, "serves the sandbox only") {
			t.Fatalf("the %s fetch said %q, want an unbound refusal", env, refusal.Error)
		}
	}
	if target.hits.Load() != 1 {
		t.Fatalf("the endpoint was called %d times, want once", target.hits.Load())
	}
	// A name that is nothing is the caller's mistake in every environment, and
	// is not a fetch.
	p.fetch(t, "ghost", "sandbox", 404)
	p.fetch(t, "ghost", "production", 404)

	health := p.health(t, "scratch", "production")
	if health.Governed || health.Refused != 1 || health.Failures["unbound"] != 1 || health.Served != 0 {
		t.Fatalf("production health of the unbound connector = %+v, want one unbound refusal", health)
	}
	if ghost := p.health(t, "ghost", "sandbox"); ghost.Fetches != 0 {
		t.Fatalf("an unknown name was counted as a fetch: %+v", ghost)
	}
}

// Pausing stops a provider serving; resuming starts it again; retiring ends
// it. Each refusal is counted in health.
func TestPausingAProviderStopsItsFetches(t *testing.T) {
	p := start(t)
	target := newUpstream(t, `{"score":700}`)
	p.defineHTTP(t, "bureau-prod", target)
	version := p.install(t, "bureau", contract(map[string]any{"cost_per_fetch_usd": 0.25}))
	p.serve(t, "bureau", version, "production", "bureau-prod")
	afterConformance := target.hits.Load()

	p.fetch(t, "bureau", "production", 200)
	p.act(t, "bureau", version, "pause", map[string]any{"environment": "production", "reason": "incident"}, 202)
	refusal := p.fetch(t, "bureau", "production", 409)
	if !strings.Contains(refusal.Error, "is paused in production") {
		t.Fatalf("the fetch of a paused provider said %q", refusal.Error)
	}
	if target.hits.Load() != afterConformance+1 {
		t.Fatal("a fetch reached the endpoint while its provider was paused")
	}
	p.act(t, "bureau", version, "resume", map[string]any{"environment": "production"}, 202)
	p.fetch(t, "bureau", "production", 200)

	p.act(t, "bureau", version, "retire", map[string]any{"environment": "production", "reason": "contract ended"}, 202)
	refusal = p.fetch(t, "bureau", "production", 409)
	if !strings.Contains(refusal.Error, "is retired in production") {
		t.Fatalf("the fetch of a retired provider said %q", refusal.Error)
	}
	if target.hits.Load() != afterConformance+2 {
		t.Fatalf("the endpoint was called %d times after the test, want twice", target.hits.Load()-afterConformance)
	}

	health := p.health(t, "bureau", "production")
	if !health.Governed || health.Fetches != 4 || health.Served != 2 || health.Refused != 2 || health.Failed != 0 {
		t.Fatalf("health = %+v, want 4 fetches: 2 served, 2 refused", health)
	}
	if health.Failures["paused"] != 1 || health.Failures["retired"] != 1 {
		t.Fatalf("refusals by reason = %v, want one paused and one retired", health.Failures)
	}
	// Cost is the declared price of the fetches that were served. The
	// conformance test is not traffic and is not counted.
	if health.CostUSD != 0.5 {
		t.Fatalf("cost = %v, want 0.50 for two served fetches at 0.25", health.CostUSD)
	}
}

// The conformance test fetches the manifest's fixture through one
// environment's binding and checks the response against the declared schema.
// Its evidence covers that environment only, and nothing a caller says.
func TestConformanceIsTestedPerEnvironmentAgainstTheSchema(t *testing.T) {
	p := start(t)
	good, wrongShape, down := newUpstream(t, `{"score":640}`), newUpstream(t, `{"score":"high"}`), newUpstream(t, `{}`)
	down.answer(http.StatusInternalServerError, `{"error":"boom"}`, 0)
	p.defineHTTP(t, "bureau-sandbox", good)
	p.defineHTTP(t, "bureau-staging", wrongShape)
	p.defineHTTP(t, "bureau-prod", down)
	version := p.install(t, "bureau", contract(nil))

	// A test needs a binding, and takes nothing but the environment.
	p.act(t, "bureau", version, "test", map[string]any{"environment": "sandbox"}, 400)
	for env, connector := range map[string]string{
		"sandbox": "bureau-sandbox", "staging": "bureau-staging", "production": "bureau-prod",
	} {
		p.act(t, "bureau", version, "bind", map[string]any{"environment": env, "connector": connector}, 202)
	}
	p.act(t, "bureau", version, "test", map[string]any{"environment": "sandbox", "passed": true}, 400)
	if good.hits.Load() != 0 {
		t.Fatal("a refused test request still fetched")
	}

	sandbox := p.test(t, "bureau", version, "sandbox")
	if !sandbox.Passed || sandbox.Connector != "bureau-sandbox" || sandbox.ConnectorRevision == 0 || sandbox.Attempts != 1 {
		t.Fatalf("sandbox evidence = %+v, want a pass of bureau-sandbox in one attempt", sandbox)
	}
	staging := p.test(t, "bureau", version, "staging")
	if staging.Passed || !strings.Contains(staging.Details, "declared schema") {
		t.Fatalf("staging evidence = %+v, want a schema failure", staging)
	}
	production := p.test(t, "bureau", version, "production")
	if production.Passed || !strings.Contains(production.Details, "status 500") {
		t.Fatalf("production evidence = %+v, want an upstream failure", production)
	}

	var view projection.ProviderView
	p.Request(t, "GET", "/v1/providers/bureau/1", nil, 200, &view)
	if !view.Evidence[domain.EnvSandbox].Passed || view.Evidence[domain.EnvStaging].Passed || view.Evidence[domain.EnvProduction].Passed {
		t.Fatalf("recorded evidence = %+v, want only the sandbox passing", view.Evidence)
	}

	// The sandbox pass lets the version be approved and deployed to the
	// sandbox, and to nowhere it did not pass.
	p.checker.Request(t, "POST", "/v1/providers/bureau/1/approve", map[string]any{"request_id": "r1", "reason": "reviewed"}, 202, nil)
	p.act(t, "bureau", version, "deploy", map[string]any{"environment": "staging"}, 400)
	p.act(t, "bureau", version, "deploy", map[string]any{"environment": "production"}, 400)
	p.act(t, "bureau", version, "deploy", map[string]any{"environment": "sandbox"}, 202)

	// Redefining the sandbox definition voids the evidence for a later deploy:
	// version 2 binds the same definition and must test what it is now.
	p.defineHTTP(t, "bureau-sandbox", wrongShape)
	p.fetch(t, "bureau", "sandbox", 502)
	if failed := p.health(t, "bureau", "sandbox"); failed.Failed != 1 || failed.Failures["schema"] != 1 {
		t.Fatalf("health after a non-conforming response = %+v, want one schema failure", failed)
	}
}

// The contract a manifest declares is what a fetch runs under: its timeout,
// its retry bound, and its circuit threshold. Each failure is recorded with
// its class, attempts and latency.
func TestAFetchRunsUnderTheDeclaredContract(t *testing.T) {
	p := start(t)
	target := newUpstream(t, `{"score":1}`)
	// A circuit is the process's, as a connector's health is, and this test opens
	// one: a name of its own keeps a second run in the same process from meeting
	// the circuit the first left open.
	connector := "bureau-prod-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	p.defineHTTP(t, connector, target)
	version := p.install(t, "bureau", contract(map[string]any{
		"timeout_seconds": 1, "max_retries": 2, "circuit_breaker_failure_threshold": 2,
	}))
	p.serve(t, "bureau", version, "production", connector)

	// A transient failure is retried up to the bound: one attempt and two retries.
	target.answer(http.StatusServiceUnavailable, `{}`, 0)
	before := target.hits.Load()
	p.fetch(t, "bureau", "production", 502)
	if attempts := target.hits.Load() - before; attempts != 3 {
		t.Fatalf("the endpoint saw %d attempts, want 3 (max_retries 2)", attempts)
	}
	// A second failed fetch reaches the threshold and opens the circuit; the
	// third is refused by it without reaching the endpoint.
	p.fetch(t, "bureau", "production", 502)
	before = target.hits.Load()
	p.fetch(t, "bureau", "production", 502)
	if target.hits.Load() != before {
		t.Fatal("the third fetch reached the endpoint through an open circuit")
	}

	health := p.health(t, "bureau", "production")
	if health.Failed != 3 || health.Failures["unavailable"] != 2 || health.Failures["circuit_open"] != 1 {
		t.Fatalf("health = %+v, want two unavailable failures and one circuit_open", health)
	}
	if health.LastFailure == "" || !strings.Contains(health.LastDetail, "circuit open") {
		t.Fatalf("health does not carry the last failure: %+v", health)
	}

	// A permanent failure is not retried.
	slow := newUpstream(t, `{"score":1}`)
	p.defineHTTP(t, "slow-prod", slow)
	slowVersion := p.install(t, "slow", contract(map[string]any{"timeout_seconds": 1, "max_retries": 0}))
	p.serve(t, "slow", slowVersion, "production", "slow-prod")
	slow.answer(http.StatusBadRequest, `{}`, 0)
	before = slow.hits.Load()
	p.fetch(t, "slow", "production", 502)
	if attempts := slow.hits.Load() - before; attempts != 1 {
		t.Fatalf("a 400 was attempted %d times, want once", attempts)
	}
	// An attempt that outlasts the declared timeout is cut off and classed as one.
	const upstreamDelay = 3 * time.Second
	slow.answer(http.StatusOK, `{"score":1}`, upstreamDelay)
	started := time.Now()
	p.fetch(t, "slow", "production", 502)
	// An attempt that was not cut off cannot end before the upstream answers; how
	// soon after the declared second it ends depends on how busy the machine is.
	if elapsed := time.Since(started); elapsed >= upstreamDelay {
		t.Fatalf("the fetch took %s, want it cut off at the declared 1s timeout, before the upstream answered", elapsed)
	}
	slowHealth := p.health(t, "slow", "production")
	if slowHealth.Failures["timeout"] != 1 || slowHealth.Failures["failed"] != 1 || slowHealth.LatencyMsMax < 900 {
		t.Fatalf("health = %+v, want one timeout of about a second and one permanent failure", slowHealth)
	}
	// The recorded detail names the host that failed and never the URL's path.
	if strings.Contains(slowHealth.LastDetail, slow.URL+"/") || !strings.Contains(slowHealth.LastDetail, "timed out") {
		t.Fatalf("recorded detail = %q, want a timeout that quotes no more than the host", slowHealth.LastDetail)
	}
}

// A contract that declares an idempotency header makes every fetch of a
// recorded effect carry the effect's key in it, whatever the definition names.
func TestTheDeclaredIdempotencyHeaderCarriesTheEffectKey(t *testing.T) {
	p := start(t)
	target := newUpstream(t, `{"score":1}`)
	p.defineHTTP(t, "bureau-prod", target)
	version := p.install(t, "bureau", contract(map[string]any{"idempotency_header": "X-Request-Key"}))
	p.serve(t, "bureau", version, "production", "bureau-prod")

	ctx, err := effect.WithRequest(context.Background(), effect.Request{Key: "decision-1/node-3", Attempt: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err = effect.WithEnvironment(ctx, "production")
	if err != nil {
		t.Fatal(err)
	}
	p.Settle(t)
	decisions := p.gateway.Decisions()
	delivery, err := decisions.EffectDelivery(ctx, installer, "bureau")
	if err != nil || delivery != effect.ProviderIdempotent {
		t.Fatalf("delivery = %q, %v; want provider_idempotent", delivery, err)
	}
	if _, err := decisions.Fetch(ctx, installer, "bureau", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got := target.lastHeader("X-Request-Key"); got != "decision-1/node-3" {
		t.Fatalf("the endpoint received idempotency key %q, want the effect key", got)
	}

	// A fetch from the decision engine without an environment is a wiring
	// fault, not a sandbox fetch.
	if _, err := decisions.Fetch(context.Background(), installer, "bureau", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a decision fetch with no environment was served")
	}
	// A refused fetch is a typed error a caller can tell from a failure.
	p.act(t, "bureau", version, "pause", map[string]any{"environment": "production", "reason": "hold"}, 202)
	p.Request(t, "GET", "/v1/providers", nil, 200, nil) // let the pause reach the read model
	_, err = decisions.Fetch(ctx, installer, "bureau", json.RawMessage(`{}`))
	var refused domain.RefusedError
	if !errors.As(err, &refused) || refused.Refusal != domain.RefusalPaused || refused.Version != version {
		t.Fatalf("a paused fetch returned %v, want a typed paused refusal of version %d", err, version)
	}
}

// An agent's connector tool runs in the environment of the decision it was
// called from, and in the sandbox when it was called from none.
func TestAnAgentToolCallOutsideADecisionIsASandboxFetch(t *testing.T) {
	p := start(t)
	sandbox, production := newUpstream(t, `{"score":1}`), newUpstream(t, `{"score":2}`)
	p.defineHTTP(t, "bureau-sandbox", sandbox)
	p.defineHTTP(t, "bureau-prod", production)
	version := p.install(t, "bureau", contract(nil))
	p.serve(t, "bureau", version, "sandbox", "bureau-sandbox")
	p.serve(t, "bureau", version, "production", "bureau-prod")
	p.Settle(t)

	tools := p.gateway.AgentTools()
	outside, err := tools.Fetch(context.Background(), installer, "bureau", json.RawMessage(`{}`))
	if err != nil || string(outside) != `{"score":1}` {
		t.Fatalf("a tool call outside a decision answered %s, %v; want the sandbox binding", outside, err)
	}
	inProduction, err := effect.WithEnvironment(context.Background(), "production")
	if err != nil {
		t.Fatal(err)
	}
	inside, err := tools.Fetch(inProduction, installer, "bureau", json.RawMessage(`{}`))
	if err != nil || string(inside) != `{"score":2}` {
		t.Fatalf("a tool call inside a production decision answered %s, %v; want the production binding", inside, err)
	}
}

// An extension is governed like any connector: the provider's schema judges
// what the extension returned, an error it reports in the contract's terms is
// retried or not as the taxonomy says, and an answer outside the contract
// fails the fetch.
func TestAProviderGovernsAnExtension(t *testing.T) {
	p := start(t)
	ext := newUpstream(t, `{"data":{"score":640}}`)
	p.Request(t, "POST", "/v1/context/connectors", map[string]any{
		"name": "scores-ext", "type": "extension", "config": map[string]any{"url": ext.URL},
	}, 202, nil)
	var installed struct {
		Version int `json:"version"`
	}
	p.Request(t, "POST", "/v1/providers", map[string]any{
		"name": "scores", "connector_type": "extension", "description": "scores from the extension",
		"fixture":     map[string]any{"subject": "applicant/1"},
		"conformance": contract(map[string]any{"max_retries": 2, "idempotency_header": "Idempotency-Key"}),
	}, 202, &installed)
	p.serve(t, "scores", installed.Version, "production", "scores-ext")

	// The provider's schema is applied to the data the extension returned, not
	// to the envelope around it.
	if got := p.fetch(t, "scores", "production", 200); string(got.Response) != `{"score":640}` {
		t.Fatalf("response = %s", got.Response)
	}
	if got := ext.lastHeader(connectors.ExtensionContractHeader); got != "1" {
		t.Fatalf("contract header = %q", got)
	}

	// Data of the wrong shape is a schema failure, and is not retried.
	ext.answer(200, `{"data":{"score":"high"}}`, 0)
	before := ext.hits.Load()
	p.fetch(t, "scores", "production", 502)
	if hits := ext.hits.Load() - before; hits != 1 {
		t.Fatalf("a schema failure was attempted %d times", hits)
	}

	// not_found is the extension's answer: one attempt.
	ext.answer(404, `{"error":{"code":"not_found","message":"no such applicant"}}`, 0)
	before = ext.hits.Load()
	p.fetch(t, "scores", "production", 502)
	if hits := ext.hits.Load() - before; hits != 1 {
		t.Fatalf("not_found was attempted %d times", hits)
	}

	// unavailable is retried to the provider's bound: 1 + max_retries.
	ext.answer(503, `{"error":{"code":"unavailable","message":"warming up"}}`, 0)
	before = ext.hits.Load()
	p.fetch(t, "scores", "production", 502)
	if hits := ext.hits.Load() - before; hits != 3 {
		t.Fatalf("unavailable was attempted %d times, want 3", hits)
	}

	// An answer that is not the contract's fails the fetch even with a 200.
	ext.answer(200, `{"score":640}`, 0)
	p.fetch(t, "scores", "production", 502)

	health := p.health(t, "scores", "production")
	if health.Served != 1 || health.Failed != 4 || health.Failures["schema"] != 1 ||
		health.Failures["unavailable"] != 1 || health.Failures["failed"] != 2 {
		t.Fatalf("health = %+v", health)
	}
}
