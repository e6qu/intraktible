// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	agentevents "github.com/e6qu/intraktible/agent-manager/events"
	"github.com/e6qu/intraktible/platform/ai"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
	"github.com/e6qu/intraktible/server"
	tenancyevents "github.com/e6qu/intraktible/tenancy/events"
	tenancyusage "github.com/e6qu/intraktible/tenancy/usage"
)

const devKey = "dev-sandbox-key" // #nosec G101 -- the well-known public dev key, not a secret

// deployment is the assembled backend, driven through its real handler chain.
type deployment struct {
	t   *testing.T
	srv *server.Server
	log eventlog.Log
}

// boot assembles the whole backend the way `intraktible serve` does, over an
// in-memory log and store, with the development key as the operator.
func boot(t *testing.T, configure ...func(*server.Config)) *deployment {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	log := eventlog.NewMemory()
	cfg := server.Config{Modules: "all", DevAPIKey: devKey, StoreKind: "memory"}
	for _, change := range configure {
		change(&cfg)
	}
	srv, err := server.New(ctx, cfg, log, store.NewMemory())
	if err != nil {
		cancel()
		t.Fatalf("assemble: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		srv.Close()
	})
	return &deployment{t: t, srv: srv, log: log}
}

// settle waits until the read models reflect every event recorded so far.
func (d *deployment) settle() {
	d.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for d.srv.Projections.Applied() < d.log.Head() {
		if time.Now().After(deadline) {
			d.t.Fatalf("read models stopped at %d of %d: %v",
				d.srv.Projections.Applied(), d.log.Head(), d.srv.Projections.Err())
		}
		time.Sleep(time.Millisecond)
	}
}

type credential struct {
	key    string
	cookie *http.Cookie
}

func apiKey(key string) credential { return credential{key: key} }

// do issues one request and returns its status and decoded JSON body.
func (d *deployment) do(as credential, method, path string, body any) (int, map[string]any) {
	d.t.Helper()
	d.settle()
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			d.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	if as.key != "" {
		req.Header.Set("X-Api-Key", as.key)
	}
	if as.cookie != nil {
		req.AddCookie(as.cookie)
		req.Header.Set("X-Requested-With", "test")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	d.srv.Handler.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 && json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		out = map[string]any{"raw": rec.Body.String()}
	}
	return rec.Code, out
}

// want issues a request and fails unless it answers with the status.
func (d *deployment) want(as credential, method, path string, body any, status int) map[string]any {
	d.t.Helper()
	got, out := d.do(as, method, path, body)
	if got != status {
		d.t.Fatalf("%s %s = %d %v, want %d", method, path, got, out, status)
	}
	return out
}

// refused fails unless the request is refused with the tenancy code.
func (d *deployment) refused(as credential, method, path string, body any, code string) {
	d.t.Helper()
	status, out := d.do(as, method, path, body)
	if status != http.StatusForbidden || out["code"] != code {
		d.t.Fatalf("%s %s = %d %v, want 403 with code %q", method, path, status, out, code)
	}
}

// organization creates an organization and returns its administrator's key.
func (d *deployment) organization(key, admin string) credential {
	d.t.Helper()
	out := d.want(apiKey(devKey), http.MethodPost, "/v1/platform/orgs", map[string]any{
		"key": key, "display": key, "admin_actor": admin,
	}, http.StatusCreated)
	secret, _ := out["admin_key_secret"].(string)
	if secret == "" {
		d.t.Fatalf("no administrator key in %v", out)
	}
	return apiKey(secret)
}

// member grants an actor a role in a workspace and issues them a key, as the
// workspace's administrator would.
func (d *deployment) member(admin credential, org, workspace, actor, role string) credential {
	d.t.Helper()
	d.want(admin, http.MethodPost, "/v1/orgs/"+org+"/workspaces/"+workspace+"/memberships",
		map[string]any{"actor": actor, "role": role}, http.StatusAccepted)
	out := d.want(admin, http.MethodPost, "/v1/api-keys", map[string]any{
		"name": actor + " key", "actor": actor, "workspace": workspace, "role": role, "scope": "*",
	}, http.StatusCreated)
	secret, _ := out["secret"].(string)
	if secret == "" {
		d.t.Fatalf("no key secret in %v", out)
	}
	return apiKey(secret)
}

// session exchanges a key for a browser session.
func (d *deployment) session(as credential) credential {
	d.t.Helper()
	d.settle()
	body, _ := json.Marshal(map[string]string{"api_key": as.key})
	req := httptest.NewRequest(http.MethodPost, "/v1/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	d.srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		d.t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "session" {
			return credential{cookie: c}
		}
	}
	d.t.Fatal("login set no session cookie")
	return credential{}
}

// routeClasses is one request per class of route the role table knows, plus
// the surfaces outside it. A tenant's state must refuse all of them.
var routeClasses = []struct {
	name, method, path string
	body               any
}{
	{"read", http.MethodGet, "/v1/flows", nil},
	{"caller introspection", http.MethodGet, "/v1/me", nil},
	{"runtime operation", http.MethodPost, "/v1/flows/any/sandbox/decide", map[string]any{"data": map[string]any{}}},
	{"streamed decision", http.MethodPost, "/v1/flows/any/sandbox/decide/stream", map[string]any{"data": map[string]any{}}},
	{"authoring", http.MethodPost, "/v1/flows", map[string]any{"slug": "x"}},
	{"approval", http.MethodPost, "/v1/flows/any/deployments", map[string]any{}},
	{"audit", http.MethodGet, "/v1/audit", nil},
	{"credential management", http.MethodGet, "/v1/api-keys", nil},
	{"tenancy administration", http.MethodGet, "/v1/orgs/acme/workspaces", nil},
	{"a route that does not exist", http.MethodGet, "/v1/no-such-route", nil},
}

func TestASuspendedWorkspaceRefusesItsValidKeyOnEveryRouteClass(t *testing.T) {
	d := boot(t)
	admin := d.organization("acme", "alice")
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces", map[string]any{"key": "west", "display": "West"},
		http.StatusAccepted)
	westAdmin := d.member(admin, "acme", "west", "wendy", "admin")
	d.want(westAdmin, http.MethodGet, "/v1/flows", nil, http.StatusOK)
	d.want(admin, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// Suspend the main workspace: its administrator's valid key is refused
	// everywhere, with the reason.
	d.want(apiKey(devKey), http.MethodPost, "/v1/orgs/acme/workspaces/main/suspend",
		map[string]any{"reason": "billing"}, http.StatusAccepted)
	for _, route := range routeClasses {
		d.refused(admin, route.method, route.path, route.body, "workspace_suspended")
	}
	// No session is issued for it either.
	status, out := d.do(credential{}, http.MethodPost, "/v1/login", map[string]any{"api_key": admin.key})
	if status != http.StatusForbidden || out["code"] != "workspace_suspended" {
		t.Fatalf("login = %d %v, want 403 workspace_suspended", status, out)
	}

	// Resuming it restores the same key.
	d.want(apiKey(devKey), http.MethodPost, "/v1/orgs/acme/workspaces/main/resume", nil, http.StatusOK)
	d.want(admin, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// Suspending the organization refuses every workspace in it, and only the
	// operator can lift it.
	d.want(apiKey(devKey), http.MethodPost, "/v1/platform/orgs/acme/suspend",
		map[string]any{"reason": "investigation"}, http.StatusAccepted)
	for _, route := range routeClasses {
		d.refused(admin, route.method, route.path, route.body, "organization_suspended")
	}
	d.want(apiKey(devKey), http.MethodPost, "/v1/platform/orgs/acme/resume", nil, http.StatusOK)
	d.want(admin, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// A deleted workspace is refused for good.
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/west/delete",
		map[string]any{"reason": "closed"}, http.StatusAccepted)
	for _, route := range routeClasses {
		d.refused(westAdmin, route.method, route.path, route.body, "workspace_deleted")
	}
}

// skips reads how many times a background worker has left a tenant's work
// alone for the reason, from the deployment's own metrics endpoint.
func (d *deployment) skips(worker, reason string) float64 {
	d.t.Helper()
	rec := httptest.NewRecorder()
	d.srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", http.NoBody))
	series := `intraktible_background_tenant_skips_total{reason="` + reason + `",worker="` + worker + `"} `
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if value, found := strings.CutPrefix(line, series); found {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				d.t.Fatalf("metric line %q: %v", line, err)
			}
			return n
		}
	}
	return 0
}

// runOutcome folds the log for an agent run's recorded outcome.
func (d *deployment) runOutcome(runID string) (string, bool) {
	d.t.Helper()
	recorded, err := d.log.ReadStream(context.Background(), agentevents.StreamAgents, 0)
	if err != nil {
		d.t.Fatal(err)
	}
	for _, e := range recorded {
		var run agentevents.AgentRunRecorded
		if e.Type == agentevents.TypeAgentRunRecorded && json.Unmarshal(e.Payload, &run) == nil && run.RunID == runID {
			return run.Status, true
		}
	}
	return "", false
}

func TestASuspendedWorkspacesQueuedWorkDoesNotRunAndSaysSo(t *testing.T) {
	d := boot(t, func(cfg *server.Config) { cfg.AIProvider = ai.Stub{} })
	admin := d.organization("acme", "alice")
	d.want(admin, http.MethodPost, "/v1/agents", map[string]any{"name": "echo"}, http.StatusAccepted)
	d.want(apiKey(devKey), http.MethodPost, "/v1/orgs/acme/workspaces/main/suspend",
		map[string]any{"reason": "billing"}, http.StatusAccepted)
	d.settle()

	// A run accepted just before the suspension is still in the durable queue.
	before := d.skips("agent_run", "workspace_suspended")
	at := time.Now().UTC()
	if _, err := eventlog.AppendJSON(context.Background(), d.log, "acme", "main", "alice",
		agentevents.StreamAgents, agentevents.TypeAgentRunStarted, at,
		agentevents.AgentRunStarted{
			RunID: "run-held", Agent: "echo", Prompt: "hello", TimeoutMS: 30_000, MaxAttempts: 1, At: at,
		}); err != nil {
		t.Fatal(err)
	}
	if !testutil.EventuallyWithin(t, 5*time.Second, func() bool {
		return d.skips("agent_run", "workspace_suspended") > before
	}) {
		t.Fatal("no worker reported skipping the suspended workspace's run")
	}
	if status, done := d.runOutcome("run-held"); done {
		t.Fatalf("a suspended workspace's queued run was executed: %s", status)
	}

	d.want(apiKey(devKey), http.MethodPost, "/v1/orgs/acme/workspaces/main/resume", nil, http.StatusOK)
	if !testutil.EventuallyWithin(t, 5*time.Second, func() bool {
		status, done := d.runOutcome("run-held")
		return done && status == "completed"
	}) {
		t.Fatal("the resumed workspace's queued run never completed")
	}
}

// deployedFlow publishes a one-step flow and deploys it to sandbox.
func (d *deployment) deployedFlow(as credential, slug string) {
	d.t.Helper()
	created := d.want(as, http.MethodPost, "/v1/flows", map[string]any{"slug": slug, "name": slug}, http.StatusCreated)
	flowID, _ := created["flow_id"].(string)
	d.want(as, http.MethodPost, "/v1/flows/"+flowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"x"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "out"}},
		},
	}, http.StatusCreated)
	d.want(as, http.MethodPost, "/v1/flows/"+flowID+"/deployments",
		map[string]any{"environment": "sandbox", "version": 1}, http.StatusCreated)
}

// exhaustions counts the quota exhaustions recorded in the log.
func (d *deployment) exhaustions() int {
	d.t.Helper()
	recorded, err := d.log.ReadStream(context.Background(), tenancyevents.StreamTenancy, 0)
	if err != nil {
		d.t.Fatal(err)
	}
	count := 0
	for _, e := range recorded {
		if e.Type == tenancyevents.TypeQuotaExhausted {
			count++
		}
	}
	return count
}

func TestAnExhaustedQuotaRefusesObservablyAndReplaysTheSame(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	d := boot(t, func(cfg *server.Config) { cfg.Now = func() time.Time { return at } })
	admin := d.organization("acme", "alice")
	d.deployedFlow(admin, "offers")
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/configure",
		map[string]any{"config": map[string]any{"max_decisions_per_month": 2}}, http.StatusAccepted)
	decide := func() (int, map[string]any) {
		return d.do(admin, http.MethodPost, "/v1/flows/offers/sandbox/decide",
			map[string]any{"data": map[string]any{"x": 1}})
	}

	for n := 1; n <= 2; n++ {
		if status, out := decide(); status != http.StatusOK {
			t.Fatalf("decision %d of 2 = %d %v", n, status, out)
		}
	}
	// The third is refused, and says exactly why.
	for attempt := 1; attempt <= 2; attempt++ {
		status, out := decide()
		if status != http.StatusTooManyRequests || out["code"] != "quota_exhausted" ||
			out["quota"] != "decisions_per_month" || out["scope"] != "workspace" ||
			out["period"] != "2026-12" || out["limit"] != float64(2) || out["used"] != float64(2) {
			t.Fatalf("refused decision, attempt %d = %d %v", attempt, status, out)
		}
	}
	// It is observable: one recorded exhaustion however often it is hit, and
	// the usage report shows the meter at its limit.
	d.settle()
	if got := d.exhaustions(); got != 1 {
		t.Fatalf("%d exhaustions recorded for two refusals in one period, want 1", got)
	}
	report := d.want(admin, http.MethodGet, "/v1/orgs/acme/workspaces/main/usage", nil, http.StatusOK)
	workspace, _ := report["workspace"].(map[string]any)
	decisions, _ := workspace["decisions_per_month"].(map[string]any)
	exhausted, _ := workspace["exhausted"].([]any)
	if report["period"] != "2026-12" || decisions["used"] != float64(2) || decisions["limit"] != float64(2) ||
		len(exhausted) != 1 {
		t.Fatalf("usage report = %v", report)
	}
	// The organization's report adds up its workspaces.
	org := d.want(admin, http.MethodGet, "/v1/orgs/acme/usage", nil, http.StatusOK)
	organization, _ := org["organization"].(map[string]any)
	orgDecisions, _ := organization["decisions_per_month"].(map[string]any)
	workspaces, _ := organization["workspaces"].(map[string]any)
	if orgDecisions["used"] != float64(2) || orgDecisions["limit"] != float64(0) || workspaces["used"] != float64(1) {
		t.Fatalf("organization usage = %v", org)
	}

	// It is replay-stable: the log alone rebuilds the same meter.
	replayed := store.NewMemory()
	if _, err := projection.New(d.log, replayed, server.Projectors("all")...).RebuildTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	meter, err := tenancyusage.Workspace(context.Background(), replayed, "acme", "main")
	if err != nil || meter.Decisions["2026-12"] != 2 || len(meter.Exhausted) != 1 {
		t.Fatalf("replayed meter = %+v err=%v, want 2 decisions and 1 exhaustion in 2026-12", meter, err)
	}

	// A refused decision recorded nothing on the decision stream, and the next
	// month admits again.
	at = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if status, out := decide(); status != http.StatusOK {
		t.Fatalf("first decision of the next month = %d %v", status, out)
	}
	d.settle()
	if next := d.want(admin, http.MethodGet, "/v1/orgs/acme/workspaces/main/usage", nil, http.StatusOK); next["period"] != "2027-01" {
		t.Fatalf("usage after the month turned = %v", next)
	}
}

func TestARevokedMembersKeyAndSessionStopWorking(t *testing.T) {
	d := boot(t)
	admin := d.organization("acme", "alice")
	bob := d.member(admin, "acme", "main", "bob", "editor")
	bobSession := d.session(bob)

	d.want(bob, http.MethodGet, "/v1/flows", nil, http.StatusOK)
	d.want(bobSession, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// Suspension ends the access without touching either credential.
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships/bob/suspend",
		map[string]any{"reason": "leave"}, http.StatusAccepted)
	d.refused(bob, http.MethodGet, "/v1/flows", nil, "membership_suspended")
	d.refused(bobSession, http.MethodGet, "/v1/flows", nil, "membership_suspended")
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships/bob/resume", nil, http.StatusOK)
	d.want(bob, http.MethodGet, "/v1/flows", nil, http.StatusOK)
	d.want(bobSession, http.MethodGet, "/v1/flows", nil, http.StatusOK)

	// Revocation ends it, for the key and the session issued before it.
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships/bob/revoke",
		map[string]any{"reason": "offboarded"}, http.StatusAccepted)
	for _, route := range routeClasses {
		d.refused(bob, route.method, route.path, route.body, "membership_revoked")
		d.refused(bobSession, route.method, route.path, route.body, "membership_revoked")
	}
	// A revoked member cannot be issued a new key.
	if status, out := d.do(admin, http.MethodPost, "/v1/api-keys", map[string]any{
		"name": "again", "actor": "bob", "role": "viewer", "scope": "*",
	}); status != http.StatusConflict {
		t.Fatalf("key for a revoked member = %d %v, want 409", status, out)
	}

	// Granting a membership is how access is given back, and the old
	// credentials act with the role the new grant carries.
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships",
		map[string]any{"actor": "bob", "role": "viewer"}, http.StatusAccepted)
	d.want(bob, http.MethodGet, "/v1/flows", nil, http.StatusOK)
	if status, out := d.do(bob, http.MethodPost, "/v1/flows", map[string]any{"slug": "x"}); status != http.StatusForbidden || out["code"] != nil {
		t.Fatalf("an editor key held by a viewer authored: %d %v", status, out)
	}
}

func TestAKeyIsIssuedOnlyToAMemberAndNeverAboveTheMembership(t *testing.T) {
	d := boot(t)
	admin := d.organization("acme", "alice")

	if status, out := d.do(admin, http.MethodPost, "/v1/api-keys", map[string]any{
		"name": "ghost", "actor": "nobody", "role": "viewer", "scope": "*",
	}); status != http.StatusConflict {
		t.Fatalf("key for a non-member = %d %v, want 409", status, out)
	}
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships",
		map[string]any{"actor": "carol", "role": "operator"}, http.StatusAccepted)
	if status, out := d.do(admin, http.MethodPost, "/v1/api-keys", map[string]any{
		"name": "too much", "actor": "carol", "role": "admin", "scope": "*",
	}); status != http.StatusConflict {
		t.Fatalf("admin key for an operator = %d %v, want 409", status, out)
	}

	// A demotion reaches a key issued before it.
	carol := d.member(admin, "acme", "main", "dave", "editor")
	d.want(carol, http.MethodGet, "/v1/flows", nil, http.StatusOK)
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships/dave/role",
		map[string]any{"role": "viewer"}, http.StatusAccepted)
	if status, out := d.do(carol, http.MethodPost, "/v1/flows", map[string]any{"slug": "x"}); status != http.StatusForbidden {
		t.Fatalf("a demoted member authored: %d %v", status, out)
	}
}

func TestOnlyTheOrganizationsAdministratorsAdministerItsWorkspaces(t *testing.T) {
	d := boot(t)
	admin := d.organization("acme", "alice")
	d.organization("globex", "gina")
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces", map[string]any{"key": "west", "display": "West"},
		http.StatusAccepted)
	// wendy administers west only: its memberships and its keys, nothing above.
	wendy := d.member(admin, "acme", "west", "wendy", "admin")
	d.want(wendy, http.MethodPost, "/v1/orgs/acme/workspaces/west/memberships",
		map[string]any{"actor": "walt", "role": "viewer"}, http.StatusAccepted)
	d.want(wendy, http.MethodGet, "/v1/orgs/acme/workspaces", nil, http.StatusOK)
	for _, attempt := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/v1/orgs/acme/workspaces", map[string]any{"key": "east", "display": "East"}},
		{http.MethodPost, "/v1/orgs/acme/workspaces/west/configure", map[string]any{"config": map[string]any{"max_artifacts": 0}}},
		{http.MethodPost, "/v1/orgs/acme/workspaces/main/suspend", map[string]any{"reason": "x"}},
		{http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships", map[string]any{"actor": "wendy", "role": "admin"}},
		{http.MethodGet, "/v1/orgs/acme/workspaces/main/memberships", nil},
	} {
		if status, out := d.do(wendy, attempt.method, attempt.path, attempt.body); status != http.StatusForbidden {
			t.Fatalf("%s %s by a workspace administrator = %d %v, want 403", attempt.method, attempt.path, status, out)
		}
	}
	// Nor can she mint herself a key in the workspace that administers hers.
	d.want(admin, http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships",
		map[string]any{"actor": "wendy", "role": "viewer"}, http.StatusAccepted)
	if status, out := d.do(wendy, http.MethodPost, "/v1/api-keys", map[string]any{
		"name": "reach", "actor": "wendy", "workspace": "main", "role": "viewer", "scope": "*",
	}); status != http.StatusConflict {
		t.Fatalf("a workspace administrator issued a key for main: %d %v", status, out)
	}

	// Another organization's administrator reaches nothing here.
	gina := d.organization("initech", "gina")
	for _, attempt := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/v1/orgs/acme/workspaces", nil},
		{http.MethodPost, "/v1/orgs/acme/workspaces", map[string]any{"key": "hijack", "display": "x"}},
		{http.MethodPost, "/v1/orgs/acme/workspaces/main/memberships", map[string]any{"actor": "gina", "role": "admin"}},
		{http.MethodPost, "/v1/orgs/acme/workspaces/main/suspend", map[string]any{"reason": "x"}},
	} {
		if status, out := d.do(gina, attempt.method, attempt.path, attempt.body); status != http.StatusForbidden {
			t.Fatalf("%s %s by another organization = %d %v, want 403", attempt.method, attempt.path, status, out)
		}
	}
	// Nor does an organization's administrator reach the operator's surface.
	if status, out := d.do(admin, http.MethodGet, "/v1/platform/orgs", nil); status != http.StatusForbidden {
		t.Fatalf("org admin listed every organization: %d %v", status, out)
	}
	if status, out := d.do(admin, http.MethodPost, "/v1/platform/orgs/acme/configure",
		map[string]any{"config": map[string]any{"max_workspaces": 99}}); status != http.StatusForbidden {
		t.Fatalf("org admin raised its own quota: %d %v", status, out)
	}
}
