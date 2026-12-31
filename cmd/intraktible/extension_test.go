// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/context-layer/connectors"
)

const cliFixtures = `{"fixtures":[
  {"name":"known","params":{"subject":"a"},"expect":{"data_schema":{"type":"object","required":["score"]}}},
  {"name":"unknown","params":{"subject":"zz"},"expect":{"error":"not_found"}}]}`

// conformingExtension follows the contract and requires the header the
// operator passes on the command line.
func conformingExtension(t *testing.T) *httptest.Server {
	t.Helper()
	answer := func(w http.ResponseWriter, status int, body string) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Extension-Key") != "k-1" {
			answer(w, http.StatusUnauthorized, `{"error":{"code":"unauthorized","message":"missing key"}}`)
			return
		}
		var req connectors.ExtensionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			answer(w, http.StatusBadRequest, `{"error":{"code":"invalid_request","message":"not JSON"}}`)
			return
		}
		if req.ContractVersion != connectors.ExtensionContractVersion {
			answer(w, http.StatusBadRequest, `{"error":{"code":"unsupported_version","message":"version 1 only"}}`)
			return
		}
		if string(req.Params) != `{"subject":"a"}` {
			answer(w, http.StatusNotFound, `{"error":{"code":"not_found","message":"no such subject"}}`)
			return
		}
		answer(w, http.StatusOK, `{"data":{"score":700}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestExtensionConformanceCommand(t *testing.T) {
	srv := conformingExtension(t)
	fixtures := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(fixtures, []byte(cliFixtures), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := extensionCmd([]string{"conformance", "--url", srv.URL, "--fixtures", fixtures, "--allow-private", "--header", "X-Extension-Key: k-1"}, &out)
	if err != nil {
		t.Fatalf("a conforming extension failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "all 4 checks passed against contract version 1") {
		t.Fatalf("output:\n%s", out.String())
	}

	// Without the credential header every check meets the extension's refusal,
	// and the command fails and says which checks did.
	out.Reset()
	err = extensionCmd([]string{"conformance", "--url", srv.URL, "--fixtures", fixtures, "--allow-private"}, &out)
	if err == nil || !strings.Contains(err.Error(), "4 of 4 checks failed") {
		t.Fatalf("error = %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "FAIL  fixture   known") || !strings.Contains(out.String(), "got unauthorized") {
		t.Fatalf("output:\n%s", out.String())
	}

	// A loopback endpoint is refused unless the operator allows it.
	out.Reset()
	err = extensionCmd([]string{"conformance", "--url", srv.URL, "--fixtures", fixtures, "--header", "X-Extension-Key: k-1"}, &out)
	if err == nil || !strings.Contains(out.String(), "blocked egress") {
		t.Fatalf("a loopback endpoint was dialed without --allow-private: %v\n%s", err, out.String())
	}

	for _, args := range [][]string{
		{"conformance", "--url", srv.URL},
		{"conformance", "--fixtures", fixtures},
		{"conformance", "--url", srv.URL, "--fixtures", fixtures, "--header", "no-colon"},
		{"conformance", "--url", srv.URL, "--fixtures", filepath.Join(t.TempDir(), "absent.json")},
		{"unknown"},
		{},
	} {
		if err := extensionCmd(args, io.Discard); err == nil {
			t.Fatalf("extension %v succeeded", args)
		}
	}
}

func TestExtensionContractCommandPrintsTheContract(t *testing.T) {
	var out bytes.Buffer
	if err := extensionCmd([]string{"contract"}, &out); err != nil {
		t.Fatal(err)
	}
	var contract connectors.ExtensionContract
	if err := json.Unmarshal(out.Bytes(), &contract); err != nil {
		t.Fatal(err)
	}
	if contract.ContractVersion != 1 || len(contract.Failure.Errors) != 7 || len(contract.Conformance.Checks) != 2 {
		t.Fatalf("contract = %+v", contract)
	}
}
