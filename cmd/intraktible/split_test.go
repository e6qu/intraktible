// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/testutil"
)

var (
	builtOnce   sync.Once
	builtBinary string
	errBuilt    error
)

// builtProgram compiles this command once for the tests that run it as a process.
func builtProgram(t *testing.T) string {
	t.Helper()
	builtOnce.Do(func() {
		dir, err := os.MkdirTemp("", "intraktible-test-")
		if err != nil {
			errBuilt = err
			return
		}
		builtBinary = filepath.Join(dir, "intraktible-test")
		cmd := exec.Command("go", "build", "-o", builtBinary, ".")
		cmd.Stderr = os.Stderr
		errBuilt = cmd.Run()
	})
	if errBuilt != nil {
		t.Fatalf("go build: %v", errBuilt)
	}
	return builtBinary
}

// TestMain removes the compiled program, which outlives any one test.
func TestMain(m *testing.M) {
	code := m.Run()
	if builtBinary != "" {
		_ = os.RemoveAll(filepath.Dir(builtBinary))
	}
	os.Exit(code)
}

const splitKey = "split-test-bootstrap-key"

// module is one `serve` process of the split profile.
type module struct {
	t    *testing.T
	base string
	out  *bytes.Buffer
}

// serveModule starts `serve --modules=<name>` on the shared data directory, the
// way the split profile's compose file does, and waits until it is ready.
func serveModule(t *testing.T, dataDir, name string) *module {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	out := &bytes.Buffer{}
	cmd := exec.Command(builtProgram(t), "serve", "--addr="+addr, "--data-dir="+dataDir, // #nosec G204 -- the program this test compiled
		"--modules="+name, "--log=sqlite", "--store=sqlite")
	cmd.Env = append(os.Environ(), "INTRAKTIBLE_BOOTSTRAP_API_KEY="+splitKey)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	m := &module{t: t, base: "http://" + addr, out: out}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("--modules=%s output:\n%s", name, out.String())
		}
	})
	if !testutil.EventuallyWithin(t, 30*time.Second, func() bool {
		res, err := http.Get(m.base + "/readyz") // #nosec G107 -- a process this test started on loopback
		if err != nil {
			return false
		}
		defer func() { _ = res.Body.Close() }()
		return res.StatusCode == http.StatusOK
	}) {
		t.Fatalf("--modules=%s never became ready", name)
	}
	return m
}

// call sends one request as the bootstrap operator and decodes a JSON answer.
func (m *module) call(method, path string, body, out any) int {
	m.t.Helper()
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			m.t.Fatal(err)
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, m.base+path, payload) // #nosec G107 -- a process this test started on loopback
	if err != nil {
		m.t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", splitKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		m.t.Fatal(err)
	}
	if out != nil && res.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			m.t.Fatalf("%s %s: %v: %s", method, path, err, raw)
		}
	}
	if res.StatusCode >= 300 {
		m.t.Logf("%s %s -> %d %s", method, path, res.StatusCode, raw)
	}
	return res.StatusCode
}

// The split profile runs one process per module on a shared SQLite log and store.
// A decision that stops for a manual review is recorded by the decision engine's
// process and becomes a case in the case manager's: the event crosses from one
// process's projectors to the other's. Each process reaches its own events first,
// so a store that tracks progress once for all of them loses exactly this.
func TestProcessesSplitByModuleEachServeWhatTheOtherRecorded(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the compiled program as two processes")
	}
	dataDir := t.TempDir()
	engine := serveModule(t, dataDir, "decision-engine")
	caseManager := serveModule(t, dataDir, "case-manager")

	var created struct {
		FlowID string `json:"flow_id"`
	}
	if code := engine.call(http.MethodPost, "/v1/flows", map[string]any{"slug": "split-review", "name": "Split review"}, &created); code != http.StatusCreated {
		t.Fatalf("create flow: %d", code)
	}
	if code := engine.call(http.MethodPost, "/v1/flows/"+created.FlowID+"/versions", map[string]any{
		"graph": map[string]any{
			"nodes": []map[string]any{
				{"id": "in", "type": "input"},
				{"id": "review", "type": "manual_review", "config": map[string]any{
					"company_name": "'Acme'", "case_type": "'underwriting'", "suspend": true, "output_key": "review",
				}},
				{"id": "out", "type": "output", "config": map[string]any{"fields": []string{"review"}}},
			},
			"edges": []map[string]any{{"from": "in", "to": "review"}, {"from": "review", "to": "out"}},
		},
	}, nil); code != http.StatusCreated {
		t.Fatalf("publish version: %d", code)
	}

	const reviews = 6
	decisions := map[string]bool{}
	for i := 0; i < reviews; i++ {
		var decision struct {
			DecisionID string `json:"decision_id"`
			Status     string `json:"status"`
		}
		if !testutil.EventuallyWithin(t, 10*time.Second, func() bool {
			return engine.call(http.MethodPost, "/v1/flows/split-review/sandbox/decide",
				map[string]any{"data": map[string]any{"applicant": fmt.Sprintf("A-%d", i)}}, &decision) == http.StatusOK
		}) {
			t.Fatalf("decision %d was not accepted", i)
		}
		if decision.Status != "suspended" {
			t.Fatalf("decision %d: status %q, want suspended for review", i, decision.Status)
		}
		decisions[decision.DecisionID] = true
	}

	// The case manager's process holds a case for every one of them.
	var listed struct {
		Cases []struct {
			CaseID   string `json:"case_id"`
			SourceID string `json:"source_decision_id"`
		} `json:"cases"`
	}
	found := func() int {
		listed.Cases = nil
		caseManager.call(http.MethodGet, "/v1/cases", nil, &listed)
		n := 0
		for _, c := range listed.Cases {
			if decisions[c.SourceID] {
				n++
			}
		}
		return n
	}
	if !testutil.EventuallyWithin(t, 20*time.Second, func() bool { return found() == reviews }) {
		t.Fatalf("the case manager's process holds a case for %d of the %d decisions the engine's process sent to review", found(), reviews)
	}
	if len(listed.Cases) != reviews {
		t.Fatalf("the case manager's process lists %d cases for %d reviews", len(listed.Cases), reviews)
	}

	// Both processes keep the audit index. Each event is in it once, whichever
	// process indexed it, and each process reads the same index.
	for name, process := range map[string]*module{"decision-engine": engine, "case-manager": caseManager} {
		var audit struct {
			Entries []json.RawMessage `json:"entries"`
		}
		if !testutil.EventuallyWithin(t, 20*time.Second, func() bool {
			audit.Entries = nil
			process.call(http.MethodGet, "/v1/audit?type=decision.manual_review_requested&limit=100", nil, &audit)
			return len(audit.Entries) == reviews
		}) {
			t.Fatalf("--modules=%s lists %d audit entries for %d review requests", name, len(audit.Entries), reviews)
		}
	}
}
