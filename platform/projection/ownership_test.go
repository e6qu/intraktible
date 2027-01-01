// SPDX-License-Identifier: AGPL-3.0-or-later

package projection_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/projection"
	"github.com/e6qu/intraktible/platform/store"
	"github.com/e6qu/intraktible/platform/testutil"
)

// tally counts every event into a collection of its own: a second read model, for
// the tests where two projectors do not share a process or a release.
type tally struct{ collection string }

func (t tally) Name() string          { return "tally:" + t.collection }
func (t tally) Collections() []string { return []string{t.collection} }

func (t tally) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	key := store.Key(e.Org, e.Workspace, "n")
	n, _, err := store.GetDoc[int](ctx, s, t.collection, key)
	if err != nil {
		return err
	}
	return store.PutDoc(ctx, s, t.collection, key, n+1)
}

func readTally(t *testing.T, s store.Store, collection string) int {
	t.Helper()
	n, _, err := store.GetDoc[int](context.Background(), s, collection, store.Key("demo", "main", "n"))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// eachDurableStore runs a test on SQLite, and on Postgres when a DSN is set. open
// gives a new handle on the one store each time it is called, the way a second
// process would have its own; build is a name no earlier run has used, so what an
// earlier run left in a database that outlives it is rebuilt, not resumed.
func eachDurableStore(t *testing.T, test func(t *testing.T, open func() store.Store, build string)) {
	t.Helper()
	build := freshBuild(t)
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "p.db")
		test(t, func() store.Store {
			st, err := store.NewSQLite(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			return st
		}, build)
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES")
		if dsn == "" {
			t.Skip("set INTRAKTIBLE_TEST_POSTGRES (a pgx DSN) to run this on Postgres")
		}
		test(t, func() store.Store {
			st, err := store.NewPostgres(context.Background(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			return st
		}, build)
	})
}

// run starts a runtime and stops it when the test ends, or when stop is called.
func run(t *testing.T, rt *projection.Runtime) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	if err := rt.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	stop = func() {
		cancel()
		rt.Wait()
	}
	t.Cleanup(stop)
	return stop
}

// A release that adds a read model must fill it from the history before the
// release, not from the moment it first ran.
func TestAnAddedProjectorIsBuiltFromTheWholeLog(t *testing.T) {
	eachDurableStore(t, anAddedProjectorIsBuiltFromTheWholeLog)
}

func anAddedProjectorIsBuiltFromTheWholeLog(t *testing.T, open func() store.Store, build string) {
	ctx := context.Background()
	st := open()
	log := eventlog.NewMemory()
	for _, typ := range []string{"a", "b", "c"} {
		appendEvent(t, log, typ)
	}

	stop := run(t, projection.New(log, st, counter{}).AsBuild(build))
	stop()
	if got := readCount(t, st); got != 3 {
		t.Fatalf("before the release: count=%d, want 3", got)
	}
	// What the kept projector holds must not be rebuilt for the sake of the new one.
	sentinel := store.Key("demo", "main", "sentinel")
	if err := st.Put(ctx, countCollection, sentinel, json.RawMessage(`true`)); err != nil {
		t.Fatal(err)
	}

	run(t, projection.New(log, st, counter{}, tally{"proj_test_added"}).AsBuild(build))
	if got := readTally(t, st, "proj_test_added"); got != 3 {
		t.Fatalf("the added read model holds %d of the 3 events recorded before it existed", got)
	}
	if got := readCount(t, st); got != 3 {
		t.Fatalf("the kept read model: count=%d, want 3 (not applied again)", got)
	}
	if _, kept, _ := st.Get(ctx, countCollection, sentinel); !kept {
		t.Fatal("the kept read model was cleared and rebuilt, though its projector had not changed")
	}

	appendEvent(t, log, "d")
	if !testutil.Eventually(t, func() bool {
		return readCount(t, st) == 4 && readTally(t, st, "proj_test_added") == 4
	}) {
		t.Fatalf("after one more event: count=%d, added=%d, want 4 and 4", readCount(t, st), readTally(t, st, "proj_test_added"))
	}
}

// A different build may fold the same events differently, so nothing an earlier
// build wrote is kept: every read model is cleared and replayed, once.
func TestAnotherBuildRebuildsEveryReadModel(t *testing.T) {
	eachDurableStore(t, anotherBuildRebuildsEveryReadModel)
}

func anotherBuildRebuildsEveryReadModel(t *testing.T, open func() store.Store, build string) {
	ctx := context.Background()
	st := open()
	log := eventlog.NewMemory()
	for i := 0; i < 5; i++ {
		appendEvent(t, log, "e")
	}

	stop := run(t, projection.New(log, st, counter{}).AsBuild(build+"-1"))
	stop()
	sentinel := store.Key("demo", "main", "sentinel")
	if err := st.Put(ctx, countCollection, sentinel, json.RawMessage(`true`)); err != nil {
		t.Fatal(err)
	}

	// The same build again resumes: nothing is cleared, nothing applied twice.
	stop = run(t, projection.New(log, st, counter{}).AsBuild(build+"-1"))
	stop()
	if _, kept, _ := st.Get(ctx, countCollection, sentinel); !kept {
		t.Fatal("a restart of the same build rebuilt the read model")
	}
	if got := readCount(t, st); got != 5 {
		t.Fatalf("after a restart of the same build: count=%d, want 5", got)
	}

	run(t, projection.New(log, st, counter{}).AsBuild(build+"-2"))
	if _, kept, _ := st.Get(ctx, countCollection, sentinel); kept {
		t.Fatal("another build kept what the earlier build wrote")
	}
	if got := readCount(t, st); got != 5 {
		t.Fatalf("after the rebuild: count=%d, want 5 (each event once)", got)
	}
}

// Processes split by module run different projectors on one store. Each must hold
// every event, whichever process reached the event first, and a projector two
// processes share must count it once.
func TestProcessesWithDifferentProjectorsShareAStore(t *testing.T) {
	eachDurableStore(t, processesWithDifferentProjectorsShareAStore)
}

func processesWithDifferentProjectorsShareAStore(t *testing.T, open func() store.Store, build string) {
	one, two := open(), open()
	log := eventlog.NewMemory()
	appendEvent(t, log, "before")

	shared := tally{"proj_test_shared"}
	rtOne := projection.New(log, one, shared, counter{}).AsBuild(build)
	rtTwo := projection.New(log, two, shared, tally{"proj_test_other"}).AsBuild(build)
	run(t, rtOne)
	run(t, rtTwo)

	const n = 40
	for i := 0; i < n; i++ {
		appendEvent(t, log, "e")
	}
	want := n + 1
	if !testutil.EventuallyWithin(t, 10*time.Second, func() bool {
		return rtOne.Applied() >= uint64(want) && rtTwo.Applied() >= uint64(want)
	}) {
		t.Fatalf("the processes did not both reach the head: one=%d two=%d (errors: %v, %v)",
			rtOne.Applied(), rtTwo.Applied(), rtOne.Err(), rtTwo.Err())
	}
	if got := readCount(t, one); got != want {
		t.Errorf("the first process's own read model holds %d of %d events", got, want)
	}
	if got := readTally(t, two, "proj_test_other"); got != want {
		t.Errorf("the second process's own read model holds %d of %d events", got, want)
	}
	if got := readTally(t, one, "proj_test_shared"); got != want {
		t.Errorf("the read model both processes keep holds %d, want %d (each event once between them)", got, want)
	}
	if err := errors.Join(rtOne.Err(), rtTwo.Err(), rtOne.Replaced(), rtTwo.Replaced()); err != nil {
		t.Fatalf("a process stopped projecting: %v", err)
	}
}

// When another build takes the store over, a process still running must stop
// writing to it and say why. It has not failed: Err stays nil, so nothing restarts
// it into rebuilding the store back.
func TestAReplacedProcessStopsProjectingAndSaysWhy(t *testing.T) {
	eachDurableStore(t, aReplacedProcessStopsProjectingAndSaysWhy)
}

func aReplacedProcessStopsProjectingAndSaysWhy(t *testing.T, open func() store.Store, build string) {
	old, next := open(), open()
	log := eventlog.NewMemory()
	appendEvent(t, log, "a")
	appendEvent(t, log, "b")

	rtOld := projection.New(log, old, counter{}).AsBuild(build + "-1")
	run(t, rtOld)
	rtNext := projection.New(log, next, counter{}).AsBuild(build + "-2")
	run(t, rtNext)

	appendEvent(t, log, "c")
	if !testutil.EventuallyWithin(t, 5*time.Second, func() bool {
		return rtOld.Replaced() != nil && rtNext.Applied() >= 3
	}) {
		t.Fatalf("old replaced=%v, new applied=%d", rtOld.Replaced(), rtNext.Applied())
	}
	var replaced *projection.Replaced
	if !errors.As(rtOld.Replaced(), &replaced) || replaced.Build != build+"-2" || replaced.Projector != "counter" {
		t.Fatalf("the replaced process reports %v, want the read model and the build that owns it now", rtOld.Replaced())
	}
	if err := rtOld.Err(); err != nil {
		t.Fatalf("being replaced was reported as a failure, which a supervisor answers with a restart: %v", err)
	}
	if got := readCount(t, next); got != 3 {
		t.Fatalf("count=%d, want 3: each event once, applied by the build that owns the store", got)
	}

	// It stays stopped: a later event is the new build's alone.
	appendEvent(t, log, "d")
	if !testutil.Eventually(t, func() bool { return readCount(t, next) == 4 }) {
		t.Fatalf("count=%d, want 4", readCount(t, next))
	}
	if rtOld.Applied() > 2 {
		t.Fatalf("the replaced process applied up to %d after it was replaced at 2", rtOld.Applied())
	}
}

// A release from before progress was kept for each projector reads one checkpoint
// with a number in it. On a store this release has written, that document must not
// decode, so such a process fails at its next event instead of applying events a
// second time with the logic it carries.
func TestAnEarlierReleaseCannotReadTheRetiredCheckpoint(t *testing.T) {
	eachDurableStore(t, anEarlierReleaseCannotReadTheRetiredCheckpoint)
}

func anEarlierReleaseCannotReadTheRetiredCheckpoint(t *testing.T, open func() store.Store, build string) {
	st := open()
	log := eventlog.NewMemory()
	appendEvent(t, log, "a")
	run(t, projection.New(log, st, counter{}).AsBuild(build))

	raw, found, err := st.Get(context.Background(), "_projection", "applied_head")
	if err != nil || !found {
		t.Fatalf("the earlier checkpoint was not replaced: found=%v err=%v", found, err)
	}
	// What that release decodes it into.
	var earlier struct {
		Seq uint64 `json:"seq"`
	}
	if err := json.Unmarshal(raw, &earlier); err == nil {
		t.Fatalf("an earlier release would read %s as checkpoint %d and go on writing", raw, earlier.Seq)
	}
}

// meddler writes one document into a collection it does not list.
type meddler struct{ into string }

func (meddler) Name() string          { return "meddler" }
func (meddler) Collections() []string { return []string{"proj_test_meddler"} }

func (m meddler) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	return s.Put(ctx, m.into, "k", json.RawMessage(`1`))
}

// disposer deletes from a collection it declares it disposes of, then, when asked
// to overstep, reads from it.
type disposer struct{ overstep bool }

func (disposer) Name() string          { return "disposer" }
func (disposer) Collections() []string { return []string{"proj_test_disposer"} }
func (disposer) Disposes() []string    { return []string{"proj_test_content"} }

func (d disposer) Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error {
	if d.overstep {
		_, _, err := s.Get(ctx, "proj_test_content", "k")
		return err
	}
	return s.Delete(ctx, "proj_test_content", "k")
}

func TestAProjectorIsHeldToItsOwnCollections(t *testing.T) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	appendEvent(t, log, "a")

	st := store.NewMemory()
	_, err := projection.New(log, st, meddler{into: countCollection}).RebuildTo(ctx, 0)
	if err == nil || !strings.Contains(err.Error(), countCollection) || !strings.Contains(err.Error(), "meddler") {
		t.Fatalf("a write outside the projector's collections was let through: %v", err)
	}
	if _, wrote, _ := st.Get(ctx, countCollection, "k"); wrote {
		t.Fatal("the refused write reached the store")
	}
	if _, err := projection.New(log, store.NewMemory(), meddler{into: "proj_test_meddler"}).RebuildTo(ctx, 0); err != nil {
		t.Fatalf("a write to the projector's own collection was refused: %v", err)
	}

	// Content an event says to stop holding may be deleted, and only deleted.
	st = store.NewMemory()
	if err := st.Put(ctx, "proj_test_content", "k", json.RawMessage(`"rows"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := projection.New(log, st, disposer{}).RebuildTo(ctx, 0); err != nil {
		t.Fatalf("a declared disposal was refused: %v", err)
	}
	if _, held, _ := st.Get(ctx, "proj_test_content", "k"); held {
		t.Fatal("the content was not disposed of")
	}
	if _, err := projection.New(log, st, disposer{overstep: true}).RebuildTo(ctx, 0); err == nil {
		t.Fatal("a projector read what it may only dispose of")
	}
}

func TestNewRefusesProjectorsThatWouldShareProgressOrDocuments(t *testing.T) {
	log, st := eventlog.NewMemory(), store.NewMemory()
	for name, projectors := range map[string][]projection.Projector{
		"one name twice":                 {counter{}, counter{}},
		"one collection, two owners":     {tally{"proj_test_same"}, meddler{}, renamed{tally{"proj_test_same"}}},
		"disposing of an owned document": {disposer{}, tally{"proj_test_content"}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: accepted", name)
				}
			}()
			projection.New(log, st, projectors...)
		}()
	}
}

// renamed gives a projector another name, so two can claim one collection without
// also sharing a name.
type renamed struct{ tally }

func (renamed) Name() string { return "renamed" }
