// SPDX-License-Identifier: AGPL-3.0-or-later

package projection_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
)

// durableNonTx is a Store that is neither transactional nor ephemeral — the
// illegal combination the runtime must reject (it would double-count counters on
// crash recovery). Embedding the interface satisfies Store without Begin/Ephemeral.
type durableNonTx struct{ store.Store }

func TestNewRejectsDurableNonTxStore(t *testing.T) {
	log, _ := testutil.NewLogStore(t)
	defer func() {
		if recover() == nil {
			t.Fatal("New must panic on a durable, non-transactional store")
		}
	}()
	_ = projection.New(log, durableNonTx{})
}

func TestNewAcceptsEphemeralStore(t *testing.T) {
	log, _ := testutil.NewLogStore(t)
	if projection.New(log, store.NewMemory()) == nil {
		t.Fatal("an ephemeral store must be accepted")
	}
}

const countCollection = "proj_test_count"

// freshBuild names a build no earlier run has used. A runtime started as it on a
// database that outlives the test rebuilds its read models, whatever was left there.
func freshBuild(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("%s-%d", t.Name(), time.Now().UnixNano())
}

// counter folds every event into a per-tenant integer count.
type counter struct{}

func (counter) Name() string { return "counter" }

func (counter) Collections() []string { return []string{countCollection} }

func (counter) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	key := store.Key(e.Org, e.Workspace, "n")
	var n int
	if doc, ok, err := s.Get(ctx, countCollection, key); err != nil {
		return err
	} else if ok {
		if err := json.Unmarshal(doc, &n); err != nil {
			return err
		}
	}
	n++
	doc, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return s.Put(ctx, countCollection, key, doc)
}

// boomer fails on a specific event type, to exercise the fail-loudly path.
type boomer struct{}

func (boomer) Name() string { return "boomer" } // writes nothing, owns no collections

func (boomer) Collections() []string { return nil }

func (boomer) Apply(_ context.Context, e eventlog.Envelope, _ store.Store) error {
	if e.Type == "boom" {
		return errors.New("boom")
	}
	return nil
}

func appendEvent(t *testing.T, log eventlog.Log, typ string) {
	t.Helper()
	if _, err := log.Append(context.Background(), eventlog.Envelope{
		Org: "demo", Workspace: "main", Actor: "t", Stream: "s", Type: typ,
	}); err != nil {
		t.Fatal(err)
	}
}

// served is the store as a process running rt reads it: in a durable store, the
// read models of rt's own build.
func served(t *testing.T, rt *projection.Runtime) store.Store {
	t.Helper()
	st, err := rt.Store()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func readCount(t *testing.T, s store.Store) int {
	t.Helper()
	doc, ok, err := s.Get(context.Background(), countCollection, store.Key("demo", "main", "n"))
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return 0
	}
	var n int
	if err := json.Unmarshal(doc, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestCancelWaitStopsConsumerBeforeRebuild pins the shutdown contract the
// rebuild-into-shared-store tests rely on: after cancel+Wait the live consumer
// has exited, so no in-flight apply can interleave with a fresh rebuild.
func TestCancelWaitStopsConsumerBeforeRebuild(t *testing.T) {
	log, _ := testutil.NewLogStore(t)
	st := store.NewMemory()
	ctx, cancel := context.WithCancel(context.Background())
	rt := projection.New(log, st, counter{})
	appendEvent(t, log, "one")
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	appendEvent(t, log, "two")
	if !testutil.EventuallyWithin(t, 5*time.Second, func() bool {
		return rt.Applied() >= 2
	}) {
		t.Fatal("live consumer did not reach the head")
	}
	cancel()
	rt.Wait()
	if _, err := projection.New(log, st, counter{}).RebuildTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if got := readCount(t, st); got != 2 {
		t.Fatalf("count = %d, want 2 (no live apply raced the rebuild)", got)
	}
}

// TestMultiReplicaNoDoubleApply is the Phase 8 correctness point: two projection
// runtimes sharing ONE durable store and ONE log (the horizontal-scale / HA case)
// must apply each event to a non-idempotent counter EXACTLY once between them, not
// once per replica. Before the checkpoint-lock fix this counted to ~2N.
func TestMultiReplicaNoDoubleApply(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	log := eventlog.NewMemory()

	// Two replicas of the same module: both subscribe to the log and both apply into
	// the shared store.
	ctxA, cancelA := context.WithCancel(ctx)
	defer cancelA()
	ctxB, cancelB := context.WithCancel(ctx)
	defer cancelB()
	rtA := projection.New(log, st, counter{})
	rtB := projection.New(log, st, counter{})
	if err := rtA.Start(ctxA); err != nil {
		t.Fatal(err)
	}
	if err := rtB.Start(ctxB); err != nil {
		t.Fatal(err)
	}

	const n = 25
	for i := 0; i < n; i++ {
		appendEvent(t, log, "e")
	}
	// Both replicas observe the head (each skips or applies, but the checkpoint
	// advances once); wait for both to reach it.
	if !testutil.EventuallyWithin(t, 5*time.Second, func() bool {
		return rtA.Applied() >= n && rtB.Applied() >= n
	}) {
		t.Fatalf("replicas did not both reach head: A=%d B=%d", rtA.Applied(), rtB.Applied())
	}
	if got := readCount(t, served(t, rtA)); got != n {
		t.Fatalf("multi-replica double-apply: count=%d, want %d (each event applied once across both replicas)", got, n)
	}
}

// BenchmarkDurableApply measures the checkpoint-locked apply throughput on a durable
// (transactional) store — the path Phase 8 hardened. Each iteration appends an event
// and the benchmark waits for the runtime to fold it, so the number reflects
// end-to-end apply (SQLite tx commit + checkpoint advance) per event.
func BenchmarkDurableApply(b *testing.B) {
	st, err := store.NewSQLite(filepath.Join(b.TempDir(), "p.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	log := eventlog.NewMemory()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := projection.New(log, st, counter{})
	if err := rt.Start(ctx); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := log.Append(context.Background(), eventlog.Envelope{
			Org: "demo", Workspace: "main", Actor: "t", Stream: "s", Type: "e",
		}); err != nil {
			b.Fatal(err)
		}
	}
	for rt.Applied() < uint64(b.N) {
		// spin until the live consumer has folded every appended event
	}
	b.StopTimer()
}

// idle is a projector that folds nothing: most projectors ignore most events.
type idle struct{ name string }

func (i idle) Name() string          { return i.name }
func (i idle) Collections() []string { return nil }

func (idle) Apply(context.Context, eventlog.Envelope, store.Store) error { return nil }

// BenchmarkDurableApplyFullSet is BenchmarkDurableApply with as many projectors as
// the monolith runs, so the number includes what it costs to keep progress for
// each of them in the document every event rewrites.
func BenchmarkDurableApplyFullSet(b *testing.B) {
	st, err := store.NewSQLite(filepath.Join(b.TempDir(), "p.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	log := eventlog.NewMemory()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	projectors := []projection.Projector{counter{}}
	for i := 0; i < 47; i++ {
		projectors = append(projectors, idle{name: "idle-read-model-" + strconv.Itoa(i)})
	}
	rt := projection.New(log, st, projectors...)
	if err := rt.Start(ctx); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := log.Append(context.Background(), eventlog.Envelope{
			Org: "demo", Workspace: "main", Actor: "t", Stream: "s", Type: "e",
		}); err != nil {
			b.Fatal(err)
		}
	}
	for rt.Applied() < uint64(b.N) {
		// spin until the live consumer has folded every appended event
	}
	b.StopTimer()
}

// TestMultiReplicaNoDoubleApplyPostgres is the multi-replica correctness proof
// against a REAL Postgres — the store an HA deployment actually uses, where the
// single-writer guarantee rests on SELECT … FOR UPDATE row locking (SQLite's
// variant leans on its global writer mutex instead). Skipped without a DSN.
func TestMultiReplicaNoDoubleApplyPostgres(t *testing.T) {
	dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set INTRAKTIBLE_TEST_POSTGRES (a pgx DSN) to run the Postgres multi-replica test")
	}
	ctx := context.Background()
	st, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	// The tables persist across runs, and other packages' tests use the same
	// database at the same time: a build no earlier run has used makes this start
	// rebuild the counter, without clearing the progress the others rely on.
	build := freshBuild(t)
	log := eventlog.NewMemory()

	ctxA, cancelA := context.WithCancel(ctx)
	defer cancelA()
	ctxB, cancelB := context.WithCancel(ctx)
	defer cancelB()
	rtA := projection.New(log, st, counter{}).AsBuild(build)
	rtB := projection.New(log, st, counter{}).AsBuild(build)
	if err := rtA.Start(ctxA); err != nil {
		t.Fatal(err)
	}
	if err := rtB.Start(ctxB); err != nil {
		t.Fatal(err)
	}

	const n = 25
	for i := 0; i < n; i++ {
		appendEvent(t, log, "e")
	}
	if !testutil.EventuallyWithin(t, 5*time.Second, func() bool {
		return rtA.Applied() >= n && rtB.Applied() >= n
	}) {
		t.Fatalf("replicas did not both reach head: A=%d B=%d", rtA.Applied(), rtB.Applied())
	}
	if got := readCount(t, served(t, rtA)); got != n {
		t.Fatalf("multi-replica double-apply on Postgres: count=%d, want %d", got, n)
	}
}

// TestConcurrentBootstrapNoDoubleApply is the P8-4 cold-start case: two runtimes
// bootstrap a fresh, PRE-POPULATED durable store at the same time. Each would run a
// full rebuild from offset 0; without coordination they interleave and double-apply
// the counter. After the fix, exactly N applies survive between them.
func TestConcurrentBootstrapNoDoubleApply(t *testing.T) {
	st, err := store.NewSQLite(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	log := eventlog.NewMemory()
	const n = 600
	for i := 0; i < n; i++ {
		appendEvent(t, log, "e")
	}

	rtA := projection.New(log, st, counter{})
	rtB := projection.New(log, st, counter{})
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	var wg sync.WaitGroup
	wg.Add(2)
	var errA, errB error
	go func() { defer wg.Done(); errA = rtA.Start(ctxA) }()
	go func() { defer wg.Done(); errB = rtB.Start(ctxB) }()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("bootstrap errors: A=%v B=%v", errA, errB)
	}
	if got := readCount(t, served(t, rtA)); got != n {
		t.Fatalf("concurrent-bootstrap double-apply: count=%d, want %d", got, n)
	}
}

// TestConcurrentBootstrapNoDoubleApplyPostgres proves the bootstrap coordination on
// real Postgres, where two replicas' bootstrap transactions run concurrently and must
// serialize on the checkpoint row (created via INSERT … ON CONFLICT DO NOTHING, then
// locked FOR UPDATE). Skipped without a DSN.
func TestConcurrentBootstrapNoDoubleApplyPostgres(t *testing.T) {
	dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set INTRAKTIBLE_TEST_POSTGRES (a pgx DSN) to run the Postgres bootstrap test")
	}
	ctx := context.Background()
	st, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	build := freshBuild(t)
	log := eventlog.NewMemory()
	const n = 200
	for i := 0; i < n; i++ {
		appendEvent(t, log, "e")
	}

	rtA := projection.New(log, st, counter{}).AsBuild(build)
	rtB := projection.New(log, st, counter{}).AsBuild(build)
	ctxA, cancelA := context.WithCancel(ctx)
	defer cancelA()
	ctxB, cancelB := context.WithCancel(ctx)
	defer cancelB()
	var wg sync.WaitGroup
	wg.Add(2)
	var errA, errB error
	go func() { defer wg.Done(); errA = rtA.Start(ctxA) }()
	go func() { defer wg.Done(); errB = rtB.Start(ctxB) }()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("bootstrap errors: A=%v B=%v", errA, errB)
	}
	if got := readCount(t, served(t, rtA)); got != n {
		t.Fatalf("concurrent-bootstrap double-apply on Postgres: count=%d, want %d", got, n)
	}
}

func TestRebuildThenLive(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()

	appendEvent(t, log, "a")
	appendEvent(t, log, "b")

	st := store.NewMemory()
	rt := projection.New(log, st, counter{})
	if err := rt.Start(ctx); err != nil { // rebuilds from offset 0 synchronously
		t.Fatal(err)
	}
	if got := readCount(t, st); got != 2 {
		t.Fatalf("after rebuild: count=%d, want 2", got)
	}

	appendEvent(t, log, "c") // live, via the bus
	if !testutil.Eventually(t, func() bool { return readCount(t, st) == 3 }) {
		t.Fatal("live event did not reach the projection")
	}
	if err := rt.Err(); err != nil {
		t.Fatalf("unexpected runtime error: %v", err)
	}
}

func TestRebuildToSeqIsBounded(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()

	for _, typ := range []string{"a", "b", "c", "d"} { // seqs 1..4
		appendEvent(t, log, typ)
	}

	// Rebuild as of seq 2 (log-based rollback): only the first two events apply.
	st := store.NewMemory()
	applied, err := projection.New(log, st, counter{}).RebuildTo(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if applied != 2 || readCount(t, st) != 2 {
		t.Fatalf("as-of seq 2: applied=%d count=%d, want 2/2", applied, readCount(t, st))
	}

	// upTo 0 replays the whole log.
	full := store.NewMemory()
	applied, err = projection.New(log, full, counter{}).RebuildTo(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if applied != 4 || readCount(t, full) != 4 {
		t.Fatalf("full replay: applied=%d count=%d, want 4/4", applied, readCount(t, full))
	}
}

func TestRebuildIsIdempotent(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()

	appendEvent(t, log, "a")
	appendEvent(t, log, "b")

	// Rebuild twice into the SAME store: the runtime resets the projector's
	// collections first, so the second pass does not double-count.
	st := store.NewMemory()
	rt := projection.New(log, st, counter{})
	if _, err := rt.RebuildTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RebuildTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if got := readCount(t, st); got != 2 {
		t.Fatalf("after two rebuilds: count=%d, want 2 (reset makes rebuild idempotent)", got)
	}
}

// TestIncrementalResumeWithDurableStore is the point of D21b: a durable
// (transactional) store resumes from its recorded progress instead of fully rebuilding,
// so a non-idempotent projector (the counter) is not re-applied — and no reset
// wipes data the log did not produce.
func TestIncrementalResumeWithDurableStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	logDir := filepath.Join(dir, "log")
	dbPath := filepath.Join(dir, "p.db")

	log1, err := eventlog.OpenWAL(logDir)
	if err != nil {
		t.Fatal(err)
	}
	st1, err := store.NewSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	appendEvent(t, log1, "a")
	appendEvent(t, log1, "b")

	ctx1, cancel1 := context.WithCancel(ctx)
	rt1 := projection.New(log1, st1, counter{})
	if err := rt1.Start(ctx1); err != nil {
		t.Fatal(err)
	}
	if got := readCount(t, served(t, rt1)); got != 2 {
		t.Fatalf("after first build: count=%d, want 2", got)
	}
	appendEvent(t, log1, "c") // live → progress advances to 3
	if !testutil.Eventually(t, func() bool { return readCount(t, served(t, rt1)) == 3 }) {
		t.Fatal("live event did not reach the projection")
	}
	cancel1()
	rt1.Wait()
	_ = st1.Close()
	_ = log1.Close()

	// Restart against the SAME durable store + log. Seed a sentinel the log can
	// never produce: it survives a resume (no reset) but a full rebuild would wipe it.
	log2, err := eventlog.OpenWAL(logDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log2.Close() }()
	st2, err := store.NewSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.Close() }()
	rt2 := projection.New(log2, st2, counter{})
	view2 := served(t, rt2)
	sentinelKey := store.Key("demo", "main", "sentinel")
	if err := view2.Put(ctx, countCollection, sentinelKey, json.RawMessage(`true`)); err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(ctx)
	defer cancel2()
	if err := rt2.Start(ctx2); err != nil {
		t.Fatal(err)
	}
	// Resume applied nothing new (checkpoint == head): the count is unchanged
	// (not re-applied to 6, not reset to 0) and the sentinel survived (no reset).
	if got := readCount(t, view2); got != 3 {
		t.Fatalf("after resume: count=%d, want 3 (no re-apply, no reset)", got)
	}
	if _, ok, _ := view2.Get(ctx, countCollection, sentinelKey); !ok {
		t.Fatal("resume must NOT reset the collection (the sentinel was wiped → a full rebuild ran)")
	}

	// A new live event advances from the resumed state, counted exactly once.
	appendEvent(t, log2, "d")
	if !testutil.Eventually(t, func() bool { return readCount(t, view2) == 4 }) {
		t.Fatalf("new event after resume: count=%d, want 4", readCount(t, view2))
	}
}

func TestLiveApplyErrorSurfaced(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()

	st := store.NewMemory()
	rt := projection.New(log, st, boomer{})
	if err := rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	appendEvent(t, log, "boom")
	if !testutil.Eventually(t, func() bool { return rt.Err() != nil }) {
		t.Fatal("a live apply error must be surfaced via Err (fail loudly)")
	}
}

func TestRebuildErrorIsReturned(t *testing.T) {
	ctx := context.Background()
	log, err := eventlog.OpenWAL(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	appendEvent(t, log, "boom")

	rt := projection.New(log, store.NewMemory(), boomer{})
	if err := rt.Start(ctx); err == nil {
		t.Fatal("Start must return the error when rebuild fails")
	}
}
