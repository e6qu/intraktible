// SPDX-License-Identifier: AGPL-3.0-or-later

package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
	"github.com/e6qu/intraktible/server"
)

// postgresOfItsOwn opens the projection store in a schema this test creates and
// drops. The database is shared with other packages' tests running at the same
// time, and a server rebuilds every read model it has.
func postgresOfItsOwn(t *testing.T) *store.Postgres {
	t.Helper()
	dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set INTRAKTIBLE_TEST_POSTGRES (a pgx DSN) to run the server on Postgres")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("server_test_%d", time.Now().UnixNano())
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		_ = admin.Close(ctx)
	})
	scoped, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := scoped.Query()
	query.Set("search_path", schema)
	scoped.RawQuery = query.Encode()
	st, err := store.NewPostgres(ctx, scoped.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// onPostgres is a whole server whose read models are in Postgres, reached through
// its HTTP handler as the bootstrap operator.
type onPostgres struct {
	t   *testing.T
	srv *server.Server
}

const postgresServerKey = "postgres-server-test-key"

func serverOnPostgres(t *testing.T) *onPostgres {
	t.Helper()
	st := postgresOfItsOwn(t)
	t.Setenv("INTRAKTIBLE_BOOTSTRAP_API_KEY", postgresServerKey)
	ctx, cancel := context.WithCancel(context.Background())
	srv, err := server.New(ctx, server.Config{Modules: "all", StoreKind: "postgres"}, eventlog.NewMemory(), st)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	// Cancel before Close: the workers stop on cancellation, and Close waits for them.
	t.Cleanup(func() {
		cancel()
		srv.Close()
	})
	return &onPostgres{t: t, srv: srv}
}

func (p *onPostgres) call(method, path, body string, out any) (int, string) {
	p.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Api-Key", postgresServerKey)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	p.srv.Handler.ServeHTTP(w, req)
	if out != nil && w.Code < 300 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			p.t.Fatalf("%s %s: %v: %s", method, path, err, w.Body.String())
		}
	}
	return w.Code, w.Body.String()
}

// projecting fails the test if the server has stopped keeping its read models.
func (p *onPostgres) projecting(after string) {
	p.t.Helper()
	if code, body := p.call(http.MethodGet, "/healthz", "", nil); code != http.StatusOK {
		p.t.Fatalf("after %s the server reports %d %s", after, code, body)
	}
}

// The production profile keeps read models in Postgres. Consent is keyed by subject
// and purpose joined with a NUL byte, which a Postgres key cannot hold as it is, so
// the first consent recorded used to stop every read model for good.
func TestAServerOnPostgresKeepsConsent(t *testing.T) {
	p := serverOnPostgres(t)
	if code, body := p.call(http.MethodPost, "/v1/consent/grant",
		`{"subject":"applicant/APP-1","purpose":"credit_underwriting","basis":"consent"}`, nil); code != http.StatusOK {
		t.Fatalf("grant consent: %d %s", code, body)
	}
	var consent struct {
		InForce bool `json:"active"`
	}
	if !testutil.EventuallyWithin(t, 10*time.Second, func() bool {
		code, _ := p.call(http.MethodGet, "/v1/consent/status?subject=applicant/APP-1&purpose=credit_underwriting", "", &consent)
		return code == http.StatusOK && consent.InForce
	}) {
		p.projecting("a consent grant")
		t.Fatal("the consent that was granted is not in force")
	}
	p.projecting("a consent grant")
}

// A decision's read model keeps the data the request sent, which may be any valid
// JSON, including strings a JSONB document cannot hold. One such request used to
// stop every read model for good, because its event stays in the log.
func TestAServerOnPostgresKeepsWhateverJSONADecisionWasGiven(t *testing.T) {
	p := serverOnPostgres(t)
	var flow struct {
		FlowID string `json:"flow_id"`
	}
	if code, body := p.call(http.MethodPost, "/v1/flows", `{"slug":"held","name":"Held"}`, &flow); code != http.StatusCreated {
		t.Fatalf("create flow: %d %s", code, body)
	}
	if code, body := p.call(http.MethodPost, "/v1/flows/"+flow.FlowID+"/versions", `{"graph":{
		"nodes":[{"id":"in","type":"input"},
			{"id":"a","type":"assignment","config":{"assignments":[{"target":"echo","expr":"note"}]}},
			{"id":"out","type":"output","config":{"fields":["echo"]}}],
		"edges":[{"from":"in","to":"a"},{"from":"a","to":"out"}]}}`, nil); code != http.StatusCreated {
		t.Fatalf("publish version: %d %s", code, body)
	}
	var decision struct {
		DecisionID string `json:"decision_id"`
	}
	if !testutil.EventuallyWithin(t, 10*time.Second, func() bool {
		code, _ := p.call(http.MethodPost, "/v1/flows/held/sandbox/decide",
			`{"data":{"note":"before\u0000after","half":"\ud83d","amount":12}}`, &decision)
		return code == http.StatusOK
	}) {
		t.Fatal("the decision was not accepted")
	}
	var recorded json.RawMessage
	if !testutil.EventuallyWithin(t, 10*time.Second, func() bool {
		code, _ := p.call(http.MethodGet, "/v1/decisions/"+decision.DecisionID, "", &recorded)
		return code == http.StatusOK
	}) {
		p.projecting("a decision whose data holds a NUL")
		t.Fatalf("the decision %s cannot be read back", decision.DecisionID)
	}
	p.projecting("a decision whose data holds a NUL")
	if !bytes.Contains(recorded, []byte(`before\u0000after`)) {
		t.Fatalf("the decision was read back without the data it was given: %.400s", recorded)
	}
}
