// SPDX-License-Identifier: AGPL-3.0-or-later

package command_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/e6qu/intraktible/agent-manager/agents"
	"github.com/e6qu/intraktible/agent-manager/command"
	"github.com/e6qu/intraktible/agent-manager/events"
	"github.com/e6qu/intraktible/platform/ai"
	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/identity"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
)

func seedAgent(t *testing.T, st store.Store, id identity.Identity, name string) {
	t.Helper()
	v := agents.AgentView{Org: id.Org, Workspace: id.Workspace, Name: name, Provider: "stub"}
	if err := store.PutDoc(context.Background(), st, agents.CollectionAgents, store.Key(id.Org, id.Workspace, name), v); err != nil {
		t.Fatal(err)
	}
}

// terminalStatus folds the log for a run's recorded outcome (the projection is
// not running in these command-level tests).
func terminalStatus(t *testing.T, log eventlog.Log, runID string) (string, bool) {
	t.Helper()
	evs, err := log.Read(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Type != events.TypeAgentRunRecorded {
			continue
		}
		var p events.AgentRunRecorded
		if err := json.Unmarshal(e.Payload, &p); err == nil && p.RunID == runID {
			return p.Status, true
		}
	}
	return "", false
}

func newAsyncHandler(t *testing.T) (*command.Handler, eventlog.Log, store.Store, identity.Identity, context.CancelFunc) {
	t.Helper()
	log, st := testutil.NewLogStore(t)
	reg := ai.NewRegistry()
	reg.Register(ai.Stub{})
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	h := command.NewHandler(log, st, reg)
	ctx, cancel := context.WithCancel(context.Background())
	h.StartWorkers(ctx, 2)
	return h, log, st, id, cancel
}

func TestStartRunCompletesAsynchronously(t *testing.T) {
	h, log, st, id, cancel := newAsyncHandler(t)
	defer func() { cancel(); h.DrainWorkers() }()
	seedAgent(t, st, id, "echo")

	runID, err := h.StartRun(context.Background(), id, "echo", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if runID == "" {
		t.Fatal("no run id")
	}
	if !testutil.Eventually(t, func() bool {
		s, ok := terminalStatus(t, log, runID)
		return ok && s == "completed"
	}) {
		t.Fatal("async run never reached a recorded completed state")
	}
}

func TestASuspendedWorkspacesRunStaysQueuedUntilItIsResumed(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	reg := ai.NewRegistry()
	reg.Register(ai.Stub{})
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	tenants := &testutil.TenantSwitch{}
	h := command.NewHandler(log, st, reg, command.WithTenants(tenants))
	ctx, cancel := context.WithCancel(context.Background())
	h.StartWorkers(ctx, 2)
	defer func() { cancel(); h.DrainWorkers() }()
	seedAgent(t, st, id, "echo")

	tenants.Refuse(id.Org, id.Workspace, "workspace_suspended")
	runID, err := h.StartRun(context.Background(), id, "echo", "hello")
	if err != nil {
		t.Fatal(err)
	}
	accepted := log.Head()
	if !testutil.Eventually(t, func() bool { return tenants.Asked() > 0 }) {
		t.Fatal("no worker picked the run up to ask whether its workspace may run")
	}
	time.Sleep(50 * time.Millisecond)
	if _, done := terminalStatus(t, log, runID); done || log.Head() != accepted {
		t.Fatalf("a suspended workspace's run was worked: head %d -> %d", accepted, log.Head())
	}

	tenants.Allow(id.Org, id.Workspace)
	if _, err := h.RecoverRunning(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !testutil.Eventually(t, func() bool {
		s, ok := terminalStatus(t, log, runID)
		return ok && s == "completed"
	}) {
		t.Fatal("the resumed workspace's run never completed")
	}
}

// TestStartRunPersistsBeyondLocalWakeQueue proves the local bounded channel is
// only a wake-up optimization. Durable acceptance must not depend on which API
// replica happens to receive the request; a worker poller can discover every
// recorded run even after this process's queue fills.
func TestStartRunPersistsBeyondLocalWakeQueue(t *testing.T) {
	log, st := testutil.NewLogStore(t)
	reg := ai.NewRegistry()
	reg.Register(ai.Stub{})
	id := identity.Identity{Org: "demo", Workspace: "main", Actor: "dev"}
	h := command.NewHandler(log, st, reg)
	// Deliberately start NO workers, so the local wake-up queue fills.
	seedAgent(t, st, id, "echo")

	// Fill the buffered queue (asyncQueueSize = 256) so the next call overflows.
	const queueSize = 256
	for i := 0; i < queueSize; i++ {
		if _, err := h.StartRun(context.Background(), id, "echo", "fill"); err != nil {
			t.Fatal(err)
		}
	}

	if runID, err := h.StartRun(context.Background(), id, "echo", "overflow"); err != nil || runID == "" {
		t.Fatalf("durable run was coupled to full local queue: id=%q err=%v", runID, err)
	}
	evs, err := log.Read(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var started int
	for _, e := range evs {
		if e.Type == events.TypeAgentRunStarted {
			started++
		}
	}
	if started != queueSize+1 {
		t.Fatalf("recorded %d accepted runs, want %d", started, queueSize+1)
	}
}

func TestStartRunRejectsUnknownAgent(t *testing.T) {
	h, _, _, id, cancel := newAsyncHandler(t)
	defer func() { cancel(); h.DrainWorkers() }()
	if _, err := h.StartRun(context.Background(), id, "ghost", "x"); err == nil {
		t.Fatal("an unknown agent should be rejected up front")
	}
}

func TestRecoverRunningReEnqueuesInterruptedRuns(t *testing.T) {
	h, log, st, id, cancel := newAsyncHandler(t)
	defer func() { cancel(); h.DrainWorkers() }()
	seedAgent(t, st, id, "echo")

	// Simulate a crash: an AgentRunStarted with no terminal AgentRunRecorded.
	if _, err := eventlog.AppendJSON(context.Background(), log, id.Org, id.Workspace, id.Actor,
		events.StreamAgents, events.TypeAgentRunStarted, time.Unix(0, 0).UTC(),
		events.AgentRunStarted{RunID: "interrupted", Agent: "echo", Prompt: "resume me"}); err != nil {
		t.Fatal(err)
	}

	n, err := h.RecoverRunning(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("recovered %d runs, want 1", n)
	}
	if !testutil.Eventually(t, func() bool {
		s, ok := terminalStatus(t, log, "interrupted")
		return ok && s == "completed"
	}) {
		t.Fatal("recovered run never completed")
	}
}

func TestRecoverRunningSkipsFinishedRuns(t *testing.T) {
	h, log, st, id, cancel := newAsyncHandler(t)
	defer func() { cancel(); h.DrainWorkers() }()
	seedAgent(t, st, id, "echo")

	// A run that already reached its terminal event must not be re-enqueued.
	for _, ev := range []struct {
		typ string
		p   any
	}{
		{events.TypeAgentRunStarted, events.AgentRunStarted{RunID: "done", Agent: "echo", Prompt: "p"}},
		{events.TypeAgentRunRecorded, events.AgentRunRecorded{RunID: "done", Agent: "echo", Status: "completed"}},
	} {
		if _, err := eventlog.AppendJSON(context.Background(), log, id.Org, id.Workspace, id.Actor,
			events.StreamAgents, ev.typ, time.Unix(0, 0).UTC(), ev.p); err != nil {
			t.Fatal(err)
		}
	}

	n, err := h.RecoverRunning(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("recovered %d runs, want 0 (already finished)", n)
	}
}
