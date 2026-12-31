// SPDX-License-Identifier: AGPL-3.0-or-later

package connectors_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/e6qu/intraktible/context-layer/connectors"
	"github.com/e6qu/intraktible/context-layer/domain"
	"github.com/e6qu/intraktible/platform/effect"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/schema"
	"github.com/e6qu/intraktible/platform/store"
)

var extensionTenant = identity.Identity{Org: "acme", Workspace: "lending", Actor: "dev"}

// referenceExtension is an extension that follows the contract: it reads the
// published request, serves one known subject, and speaks the taxonomy for
// everything else. seen receives every request body it could decode.
func referenceExtension(t *testing.T, seen func(*http.Request, connectors.ExtensionRequest)) *httptest.Server {
	t.Helper()
	fail := func(w http.ResponseWriter, status int, code connectors.ExtensionErrorCode, message string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req connectors.ExtensionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, connectors.ExtensionInvalidRequest, "the body is not JSON")
			return
		}
		if req.ContractVersion != connectors.ExtensionContractVersion {
			fail(w, http.StatusBadRequest, connectors.ExtensionUnsupportedVersion, "this extension speaks contract version 1")
			return
		}
		if seen != nil {
			seen(r, req)
		}
		var params struct {
			Subject string `json:"subject"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Subject == "" {
			fail(w, http.StatusBadRequest, connectors.ExtensionInvalidRequest, "params need a subject")
			return
		}
		if params.Subject != "applicant/1" {
			fail(w, http.StatusNotFound, connectors.ExtensionNotFound, "no record for "+params.Subject)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"score": 712, "tenant": req.Org + "/" + req.Workspace}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func defineExtension(ctx context.Context, t *testing.T, s store.Store, name, config string) {
	t.Helper()
	define(ctx, t, s, extensionTenant, connectors.ConnectorView{Name: name, Type: domain.ConnectorExtension, Config: json.RawMessage(config)})
}

func extensionPolicy(attempts int) connectors.Policy {
	return connectors.Policy{Timeout: 2 * time.Second, MaxAttempts: attempts}
}

var allowPrivate = connectors.EgressPolicy{AllowPrivate: true}

// The connector sends the published request, as the definition's tenant, with
// the definition's headers and the idempotency key of the effect it belongs to.
func TestExtensionSendsThePublishedRequest(t *testing.T) {
	ctx := context.Background()
	var got connectors.ExtensionRequest
	var header http.Header
	srv := referenceExtension(t, func(r *http.Request, req connectors.ExtensionRequest) {
		got, header = req, r.Header.Clone()
	})
	s := store.NewMemory()
	defineExtension(ctx, t, s, "scores", `{"url":"`+srv.URL+`","headers":{"X-Extension-Key":"k-1"}}`)

	// The caller's context names another tenant; the fetch runs as the
	// definition's.
	ctx = identity.With(ctx, identity.Identity{Org: "other", Workspace: "elsewhere", Actor: "x"})
	ctx, err := effect.WithRequest(ctx, effect.Request{Key: "effect-key-9", Attempt: 1})
	if err != nil {
		t.Fatal(err)
	}
	policy := extensionPolicy(1)
	policy.IdempotencyHeader = "Idempotency-Key"
	result, err := connectors.InvokeUnder(ctx, s, extensionTenant, "scores", json.RawMessage(`{"subject":"applicant/1"}`), allowPrivate, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Response) != `{"score":712,"tenant":"acme/lending"}` {
		t.Fatalf("response = %s", result.Response)
	}
	if got.Org != "acme" || got.Workspace != "lending" || got.ContractVersion != 1 || string(got.Params) != `{"subject":"applicant/1"}` {
		t.Fatalf("request = %+v", got)
	}
	if header.Get(connectors.ExtensionContractHeader) != "1" || header.Get("X-Extension-Key") != "k-1" ||
		header.Get("Idempotency-Key") != "effect-key-9" || header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers = %v", header)
	}

	// What was sent is what the contract publishes.
	sent, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(sent, &value); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(connectors.ExtensionContractDocument().Request.Schema, value); err != nil {
		t.Fatalf("the request does not satisfy the published schema: %v", err)
	}
}

// Every error of the taxonomy is treated as published: retried codes are
// tried again up to the policy's bound, the others fail at once.
func TestExtensionErrorTaxonomyDrivesRetries(t *testing.T) {
	for _, rule := range connectors.ExtensionErrorTaxonomy() {
		t.Run(string(rule.Code), func(t *testing.T) {
			ctx := context.Background()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(rule.Status)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": rule.Code, "message": "as declared"}})
			}))
			defer srv.Close()
			s := store.NewMemory()
			defineExtension(ctx, t, s, "ext", `{"url":"`+srv.URL+`"}`)

			_, err := connectors.InvokeUnder(ctx, s, extensionTenant, "ext", nil, allowPrivate, nil, extensionPolicy(3))
			var reported connectors.ExtensionError
			if !errors.As(err, &reported) || reported.Code != rule.Code || reported.Message != "as declared" {
				t.Fatalf("error = %v", err)
			}
			want := int32(1)
			if rule.Retried {
				want = 3
			}
			if calls.Load() != want {
				t.Fatalf("%s: %d calls, want %d", rule.Code, calls.Load(), want)
			}
			wantClass := "failed"
			if rule.Retried {
				wantClass = "unavailable"
			}
			if class := connectors.FailureClass(err); class != wantClass {
				t.Fatalf("%s: failure class %q, want %q", rule.Code, class, wantClass)
			}

			// The answer is one the published failure schema accepts.
			var value any
			if err := json.Unmarshal([]byte(`{"error":{"code":"`+string(rule.Code)+`","message":"as declared"}}`), &value); err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(connectors.ExtensionContractDocument().Failure.Schema, value); err != nil {
				t.Fatalf("published failure schema refuses %s: %v", rule.Code, err)
			}
		})
	}
}

// An answer outside the contract is refused, whatever it says.
func TestExtensionRefusesAnswersOutsideTheContract(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
		calls  int32
	}{
		{"a 200 without data", 200, `{}`, `must carry "data"`, 1},
		{"a 200 with null data", 200, `{"data":null}`, `must carry "data"`, 1},
		{"a 200 that also reports an error", 200, `{"data":{"a":1},"error":{"code":"internal","message":"x"}}`, "unknown field", 1},
		{"a 200 that is not JSON", 200, `<html>ok</html>`, "a 200 answer must be", 1},
		{"the old string error", 400, `{"error":"bad"}`, "an answer other than 200 must be", 1},
		{"a code that is not in the taxonomy", 400, `{"error":{"code":"teapot","message":"x"}}`, "not in the taxonomy", 1},
		{"a code sent with the wrong status", 500, `{"error":{"code":"not_found","message":"x"}}`, "is sent with status 404, not 500", 3},
		{"an error without a message", 404, `{"error":{"code":"not_found","message":""}}`, "needs a message", 1},
		{"a bare 502 from something in front", 502, `<html>Bad Gateway</html>`, "an answer other than 200 must be", 3},
		{"a redirect-less 204", 204, ``, "an answer other than 200 must be", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			s := store.NewMemory()
			defineExtension(ctx, t, s, "ext", `{"url":"`+srv.URL+`"}`)

			_, err := connectors.InvokeUnder(ctx, s, extensionTenant, "ext", nil, allowPrivate, nil, extensionPolicy(3))
			var violation connectors.ExtensionContractViolation
			if !errors.As(err, &violation) || violation.Status != tc.status || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want a contract violation containing %q", err, tc.want)
			}
			if calls.Load() != tc.calls {
				t.Fatalf("%d calls, want %d", calls.Load(), tc.calls)
			}
		})
	}
}

// A definition's own timeout shortens the attempt the policy allows, and never
// lengthens it.
func TestExtensionDefinitionTimeoutCapsTheAttempt(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, `{"data":{"late":true}}`)
	}))
	defer srv.Close()
	defer close(release)
	s := store.NewMemory()
	defineExtension(ctx, t, s, "slow", `{"url":"`+srv.URL+`","timeout_seconds":1}`)

	started := time.Now()
	policy := connectors.Policy{Timeout: 30 * time.Second, MaxAttempts: 1}
	_, err := connectors.InvokeUnder(ctx, s, extensionTenant, "slow", nil, allowPrivate, nil, policy)
	if err == nil {
		t.Fatal("a slow extension answered within a one-second definition timeout")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the attempt ran %s; the definition allows one second", elapsed)
	}

	if err := connectors.ValidateConfig("extension", json.RawMessage(`{"url":"https://x.example","timeout_seconds":-1}`)); err == nil {
		t.Fatal("a negative timeout was accepted")
	}
	if err := connectors.ValidateConfig("extension", json.RawMessage(`{"url":"https://x.example","headers":{"intraktible-extension-contract":"2"}}`)); err == nil {
		t.Fatal("a definition overrode the contract header")
	}
}

const referenceFixtures = `{
  "fixtures": [
    {"name": "a known applicant", "params": {"subject": "applicant/1"},
     "expect": {"data_schema": {"type": "object", "required": ["score"], "properties": {"score": {"type": "number"}}}}},
    {"name": "an unknown applicant", "params": {"subject": "applicant/404"}, "expect": {"error": "not_found"}},
    {"name": "params without a subject", "params": {}, "expect": {"error": "invalid_request"}}
  ]
}`

func runConformance(t *testing.T, url, fixtures string) connectors.ExtensionReport {
	t.Helper()
	set, err := connectors.ParseExtensionFixtures([]byte(fixtures))
	if err != nil {
		t.Fatal(err)
	}
	report, err := connectors.ExtensionConformance(context.Background(), extensionTenant, json.RawMessage(`{"url":"`+url+`"}`), allowPrivate, 2*time.Second, set)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func failedChecks(report connectors.ExtensionReport) map[string]string {
	failed := map[string]string{}
	for _, check := range report.Checks {
		if !check.Passed {
			failed[check.Name] = check.Detail
		}
	}
	return failed
}

// The reference extension passes the platform's fixtures and its own.
func TestExtensionConformancePassesAReferenceExtension(t *testing.T) {
	report := runConformance(t, referenceExtension(t, nil).URL, referenceFixtures)
	if !report.Passed || len(report.Checks) != 5 {
		t.Fatalf("report = %+v", report)
	}
	origins := map[string]int{}
	for _, check := range report.Checks {
		origins[check.Origin]++
	}
	if origins["contract"] != 2 || origins["fixture"] != 3 {
		t.Fatalf("origins = %v", origins)
	}

	// The fixture file is one the published fixture schema accepts.
	var value any
	if err := json.Unmarshal([]byte(referenceFixtures), &value); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(connectors.ExtensionContractDocument().Conformance.FixtureSchema, value); err != nil {
		t.Fatalf("the published fixture schema refuses the reference fixtures: %v", err)
	}
}

// An extension that answers every request with data, whatever was sent, fails
// exactly the checks it breaks: both of the platform's and its own error cases.
func TestExtensionConformanceCatchesAnExtensionThatIgnoresTheContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"score":"high"}}`)
	}))
	defer srv.Close()
	report := runConformance(t, srv.URL, referenceFixtures)
	if report.Passed {
		t.Fatal("an extension that ignores its input passed conformance")
	}
	failed := failedChecks(report)
	for name, want := range map[string]string{
		"refuses a body that is not JSON":              "expected error invalid_request",
		"refuses a contract version it does not speak": "expected error unsupported_version",
		"a known applicant":                            "does not satisfy data_schema",
		"an unknown applicant":                         "expected error not_found",
		"params without a subject":                     "expected error invalid_request",
	} {
		if !strings.Contains(failed[name], want) {
			t.Fatalf("check %q: detail %q, want it to contain %q (all failures: %v)", name, failed[name], want, failed)
		}
	}
}

// A wrong error code fails the one fixture that names another.
func TestExtensionConformanceComparesErrorCodes(t *testing.T) {
	fixtures := `{"fixtures":[
	  {"name":"known","params":{"subject":"applicant/1"},"expect":{"data_schema":{"type":"object"}}},
	  {"name":"unknown is unavailable","params":{"subject":"applicant/404"},"expect":{"error":"unavailable"}}]}`
	report := runConformance(t, referenceExtension(t, nil).URL, fixtures)
	failed := failedChecks(report)
	if report.Passed || len(failed) != 1 || !strings.Contains(failed["unknown is unavailable"], "expected error unavailable, got not_found") {
		t.Fatalf("failed = %v", failed)
	}
}

func TestExtensionFixtureFilesAreValidated(t *testing.T) {
	for name, tc := range map[string]struct{ raw, want string }{
		"no fixtures":           {`{"fixtures":[]}`, "at least one fixture"},
		"unknown field":         {`{"fixtures":[],"extra":1}`, "unknown field"},
		"no name":               {`{"fixtures":[{"name":" ","params":{},"expect":{"error":"not_found"}}]}`, "has no name"},
		"duplicate name":        {`{"fixtures":[{"name":"a","params":{},"expect":{"data_schema":{}}},{"name":"a","params":{},"expect":{"data_schema":{}}}]}`, "used twice"},
		"no params":             {`{"fixtures":[{"name":"a","expect":{"data_schema":{}}}]}`, "has no params"},
		"both expectations":     {`{"fixtures":[{"name":"a","params":{},"expect":{"data_schema":{},"error":"not_found"}}]}`, "exactly one"},
		"neither expectation":   {`{"fixtures":[{"name":"a","params":{},"expect":{}}]}`, "exactly one"},
		"unknown error code":    {`{"fixtures":[{"name":"a","params":{},"expect":{"error":"teapot"}}]}`, "not in the taxonomy"},
		"schema not a schema":   {`{"fixtures":[{"name":"a","params":{},"expect":{"data_schema":"object"}}]}`, "data_schema"},
		"only error fixtures":   {`{"fixtures":[{"name":"a","params":{},"expect":{"error":"not_found"}}]}`, "must expect data"},
		"not a JSON document":   {`fixtures`, "extension fixtures"},
		"trailing second value": {`{"fixtures":[{"name":"a","params":{},"expect":{"data_schema":{}}}]} {}`, "trailing data"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := connectors.ParseExtensionFixtures([]byte(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// The prose contract names everything the machine-readable one publishes, so
// the document an author reads cannot fall behind the connector.
func TestExtensionDocumentMatchesThePublishedContract(t *testing.T) {
	raw, err := os.ReadFile("../../docs/EXTENSIONS.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	contract := connectors.ExtensionContractDocument()
	for _, rule := range contract.Failure.Errors {
		row := "| `" + string(rule.Code) + "` | " + http.StatusText(rule.Status)
		if !strings.Contains(doc, row) {
			t.Errorf("docs/EXTENSIONS.md has no taxonomy row starting %q", row)
		}
		retried := "| no |"
		if rule.Retried {
			retried = "| yes |"
		}
		for _, line := range strings.Split(doc, "\n") {
			if strings.HasPrefix(line, "| `"+string(rule.Code)+"` |") && !strings.Contains(line, retried) {
				t.Errorf("docs/EXTENSIONS.md row for %s does not say retried %s", rule.Code, retried)
			}
		}
	}
	for _, check := range contract.Conformance.Checks {
		if !strings.Contains(doc, check.Name) {
			t.Errorf("docs/EXTENSIONS.md does not name the check %q", check.Name)
		}
	}
	for header := range contract.Request.Headers {
		if !strings.Contains(doc, header) {
			t.Errorf("docs/EXTENSIONS.md does not name the header %s", header)
		}
	}
}
