// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	modelingservice "github.com/e6qu/intraktible/modeling/service"
	"github.com/e6qu/intraktible/platform/erasure"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/server"
)

// TestSeedAssetReplays boots the generated demo seed through the exact wasm
// path — restore operational keys, then NewMemoryFrom + server.New over a fresh
// in-memory store — and spot-checks the rebuilt projections. Drift between the
// assets and replay/projection code fails loudly; regenerate with
// `make demo-seed`.
func TestSeedAssetReplays(t *testing.T) {
	path := filepath.Join("..", "..", "web", "static", "demo-seed.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("demo seed asset not present (%v) — generate it with `make demo-seed`", err)
	}
	var events []eventlog.Envelope
	if err := json.Unmarshal(b, &events); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	statePath := filepath.Join("..", "..", "web", "static", "demo-state.json")
	stateJSON, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read %s: %v — regenerate with `make demo-seed`", statePath, err)
	}
	var operationalState demoOperationalState
	if err := json.Unmarshal(stateJSON, &operationalState); err != nil {
		t.Fatalf("decode %s: %v", statePath, err)
	}
	log, err := eventlog.NewMemoryFrom(events)
	if err != nil {
		t.Fatalf("replay %s: %v", path, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	st := store.NewMemory()
	if err := erasure.RestoreOperationalState(ctx, st, operationalState.Erasure); err != nil {
		cancel()
		t.Fatalf("restore demo erasure state: %v", err)
	}
	if err := modelingservice.RestoreOperationalState(ctx, st, operationalState.Modeling); err != nil {
		cancel()
		t.Fatalf("restore demo modeling state: %v", err)
	}
	srv, err := server.New(ctx, server.Config{Modules: "all", DevAPIKey: devAPIKey, StoreKind: "memory"},
		log, st)
	if err != nil {
		cancel()
		t.Fatalf("assemble over the seed: %v", err)
	}
	// Cancel before Close: the async-run workers stop on ctx cancellation, and
	// Close waits for them (the recovered "running" run drains here).
	defer func() {
		cancel()
		srv.Close()
	}()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("seed drift: %v", r)
		}
	}()
	unlabelled, err := unlabelledAI(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(unlabelled) > 0 {
		t.Fatalf("%d seeded AI record(s) are not labelled simulated, first: %s", len(unlabelled), unlabelled[0])
	}
	t.Logf("replayed %d events: %s", len(events), spotCheck(srv))
}

func TestUnlabelledAIFindsEveryUnmarkedRecord(t *testing.T) {
	event := func(stream, payload string) eventlog.Envelope {
		return eventlog.Envelope{Stream: stream, Type: stream + ".recorded", Payload: json.RawMessage(payload)}
	}
	found, err := unlabelledAI([]eventlog.Envelope{
		event("agents", `{"provider":"simulated","model":"simulated-medium","result":{"trials":[{"model":"simulated-medium-r1"}]}}`),
		// A predictive model on another stream is not an AI model name.
		event("decisions", `{"output":{"predict":{"pd":{"model":"credit_pd"}}}}`),
		event("agents", `{"provider":"vendor-x"}`),
		event("agents", `{"result":{"trials":[{"grade":{"model":"medium"}}]}}`),
		event("cases", `{"note":"Drafted with Claude"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`is provider "vendor-x"`, `.result.trials[].grade.model is model "medium"`, `.note names "claude"`}
	if len(found) != len(want) {
		t.Fatalf("found %q, want %d findings", found, len(want))
	}
	for i, fragment := range want {
		if !strings.Contains(found[i], fragment) {
			t.Errorf("finding %d = %q, want it to contain %q", i, found[i], fragment)
		}
	}
}
