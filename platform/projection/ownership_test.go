// SPDX-License-Identifier: AGPL-3.0-or-later

package projection_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
		dsn := testutil.PostgresSchema(t)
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

	first := projection.New(log, st, counter{}).AsBuild(build)
	stop := run(t, first)
	stop()
	if got := readCount(t, served(t, first)); got != 3 {
		t.Fatalf("before the projector is added: count=%d, want 3", got)
	}
	// What the kept projector holds must not be rebuilt for the sake of the new one.
	sentinel := store.Key("demo", "main", "sentinel")
	if err := served(t, first).Put(ctx, countCollection, sentinel, json.RawMessage(`true`)); err != nil {
		t.Fatal(err)
	}

	second := projection.New(log, st, counter{}, tally{"proj_test_added"}).AsBuild(build)
	run(t, second)
	view := served(t, second)
	if got := readTally(t, view, "proj_test_added"); got != 3 {
		t.Fatalf("the added read model holds %d of the 3 events recorded before it existed", got)
	}
	if got := readCount(t, view); got != 3 {
		t.Fatalf("the kept read model: count=%d, want 3 (not applied again)", got)
	}
	if _, kept, _ := view.Get(ctx, countCollection, sentinel); !kept {
		t.Fatal("the kept read model was cleared and rebuilt, though its projector had not changed")
	}

	appendEvent(t, log, "d")
	if !testutil.Eventually(t, func() bool {
		return readCount(t, view) == 4 && readTally(t, view, "proj_test_added") == 4
	}) {
		t.Fatalf("after one more event: count=%d, added=%d, want 4 and 4", readCount(t, view), readTally(t, view, "proj_test_added"))
	}
}

// A different build may fold the same events differently, so it keeps read models
// of its own, built from the whole log, and touches nothing an earlier build wrote:
// the earlier build's are still there for a rollback.
func TestAnotherBuildKeepsReadModelsOfItsOwn(t *testing.T) {
	eachDurableStore(t, anotherBuildKeepsReadModelsOfItsOwn)
}

func anotherBuildKeepsReadModelsOfItsOwn(t *testing.T, open func() store.Store, build string) {
	ctx := context.Background()
	st := open()
	log := eventlog.NewMemory()
	for i := 0; i < 5; i++ {
		appendEvent(t, log, "e")
	}

	one := projection.New(log, st, counter{}).AsBuild(build + "-1")
	stop := run(t, one)
	stop()
	sentinel := store.Key("demo", "main", "sentinel")
	if err := served(t, one).Put(ctx, countCollection, sentinel, json.RawMessage(`true`)); err != nil {
		t.Fatal(err)
	}

	// The same build again resumes: nothing is cleared, nothing applied twice.
	again := projection.New(log, st, counter{}).AsBuild(build + "-1")
	stop = run(t, again)
	stop()
	if _, kept, _ := served(t, again).Get(ctx, countCollection, sentinel); !kept {
		t.Fatal("a restart of the same build rebuilt the read model")
	}
	if got := readCount(t, served(t, again)); got != 5 {
		t.Fatalf("after a restart of the same build: count=%d, want 5", got)
	}

	two := projection.New(log, st, counter{}).AsBuild(build + "-2")
	run(t, two)
	if _, kept, _ := served(t, two).Get(ctx, countCollection, sentinel); kept {
		t.Fatal("another build serves what the earlier build wrote")
	}
	if got := readCount(t, served(t, two)); got != 5 {
		t.Fatalf("the other build's read model: count=%d, want 5 (each event once)", got)
	}
	if _, kept, _ := served(t, one).Get(ctx, countCollection, sentinel); !kept {
		t.Fatal("starting another build cleared the read models of the build before it")
	}
	if got := readCount(t, served(t, one)); got != 5 {
		t.Fatalf("the earlier build's read model after another started: count=%d, want 5", got)
	}
}

// Processes split by module run different projectors on one store. Each must hold
// every event, whichever process reached the event first, a projector two processes
// share must count it once, and each must read what the other keeps.
func TestProcessesWithDifferentProjectorsShareAStore(t *testing.T) {
	eachDurableStore(t, processesWithDifferentProjectorsShareAStore)
}

func processesWithDifferentProjectorsShareAStore(t *testing.T, open func() store.Store, build string) {
	one, two := open(), open()
	log := eventlog.NewMemory()
	appendEvent(t, log, "before")

	shared, other := tally{"proj_test_shared"}, tally{"proj_test_other"}
	rtOne := projection.New(log, one, shared, counter{}).Reading(other).AsBuild(build)
	rtTwo := projection.New(log, two, shared, other).Reading(counter{}).AsBuild(build)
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
	if got := readCount(t, served(t, rtOne)); got != want {
		t.Errorf("the first process's own read model holds %d of %d events", got, want)
	}
	if got := readTally(t, served(t, rtTwo), "proj_test_other"); got != want {
		t.Errorf("the second process's own read model holds %d of %d events", got, want)
	}
	if got := readTally(t, served(t, rtOne), "proj_test_shared"); got != want {
		t.Errorf("the read model both processes keep holds %d, want %d (each event once between them)", got, want)
	}
	if got := readCount(t, served(t, rtTwo)); got != want {
		t.Errorf("the second process reads %d of %d events in the read model the first keeps", got, want)
	}
	if got := readTally(t, served(t, rtOne), "proj_test_other"); got != want {
		t.Errorf("the first process reads %d of %d events in the read model the second keeps", got, want)
	}
	if err := errors.Join(rtOne.Err(), rtTwo.Err()); err != nil {
		t.Fatalf("a process stopped projecting: %v", err)
	}
}

// watched is a log that notes how it is read: the largest page asked for, where
// each page began, and whether it was ever read whole.
type watched struct {
	eventlog.Log
	mu      sync.Mutex
	whole   int
	largest int
	from    []uint64
}

func (w *watched) Read(ctx context.Context, fromSeq uint64) ([]eventlog.Envelope, error) {
	w.mu.Lock()
	w.whole++
	w.mu.Unlock()
	return w.Log.Read(ctx, fromSeq)
}

func (w *watched) ReadPage(ctx context.Context, fromSeq uint64, limit int) ([]eventlog.Envelope, error) {
	page, err := w.Log.ReadPage(ctx, fromSeq, limit)
	w.mu.Lock()
	w.largest = max(w.largest, len(page))
	w.from = append(w.from, fromSeq)
	w.mu.Unlock()
	return page, err
}

func (w *watched) reads() (whole, largest int, from []uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.whole, w.largest, append([]uint64(nil), w.from...)
}

// A rebuild must not hold the history: it asks the log for a page at a time, on a
// store that is rebuilt at every start as on one that is kept.
func TestARebuildReadsTheLogAPageAtATime(t *testing.T) {
	const history = 3*eventlog.PageSize + 500
	inner := eventlog.NewMemory()
	for i := 0; i < history; i++ {
		appendEvent(t, inner, "e")
	}
	check := func(t *testing.T, st store.Store, build string) {
		log := &watched{Log: inner}
		rt := projection.New(log, st, counter{})
		if build != "" {
			rt = rt.AsBuild(build)
		}
		run(t, rt)
		whole, largest, from := log.reads()
		if whole != 0 {
			t.Errorf("the log was read whole %d times", whole)
		}
		if largest > eventlog.PageSize || len(from) < history/eventlog.PageSize {
			t.Errorf("%d events were read in %d pages, the largest of %d; want pages of at most %d",
				history, len(from), largest, eventlog.PageSize)
		}
		if got := readCount(t, served(t, rt)); got != history {
			t.Fatalf("count=%d, want %d", got, history)
		}
	}
	t.Run("memory", func(t *testing.T) { check(t, store.NewMemory(), "") })
	eachDurableStore(t, func(t *testing.T, open func() store.Store, build string) { check(t, open(), build) })
}

// faulty fails at one event for as long as it is told to.
type faulty struct {
	at      uint64
	failing *atomic.Bool
}

func (faulty) Name() string          { return "faulty" }
func (faulty) Collections() []string { return nil }

func (f faulty) Apply(_ context.Context, e eventlog.Envelope, _ store.Store) error {
	if f.failing.Load() && e.Seq == f.at {
		return errors.New("stopped partway")
	}
	return nil
}

// A rebuild that is stopped partway — the process killed, the store gone for a
// moment — resumes at the page it had reached, and no event is applied twice.
func TestAnInterruptedRebuildResumesWhereItStopped(t *testing.T) {
	eachDurableStore(t, anInterruptedRebuildResumesWhereItStopped)
}

func anInterruptedRebuildResumesWhereItStopped(t *testing.T, open func() store.Store, build string) {
	const history = 3*eventlog.PageSize + 500
	inner := eventlog.NewMemory()
	for i := 0; i < history; i++ {
		appendEvent(t, inner, "e")
	}
	failing := &atomic.Bool{}
	failing.Store(true)
	stopAt := faulty{at: 2*eventlog.PageSize + 500, failing: failing}

	first := projection.New(inner, open(), counter{}, stopAt).AsBuild(build)
	if err := first.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "stopped partway") {
		t.Fatalf("the rebuild was not stopped: %v", err)
	}
	if got := readCount(t, served(t, first)); got != 2*eventlog.PageSize {
		t.Fatalf("the stopped rebuild left count=%d, want the %d events of the pages it finished", got, 2*eventlog.PageSize)
	}

	failing.Store(false)
	log := &watched{Log: inner}
	second := projection.New(log, open(), counter{}, stopAt).AsBuild(build)
	run(t, second)
	if got := readCount(t, served(t, second)); got != history {
		t.Fatalf("after resuming: count=%d, want %d (each event once)", got, history)
	}
	if _, _, from := log.reads(); len(from) == 0 || from[0] != 2*eventlog.PageSize+1 {
		t.Fatalf("the resumed rebuild read the log from %v; want it to begin at %d, where the first stopped", from, 2*eventlog.PageSize+1)
	}
}

// slowed takes a moment over every event, so that a rebuild lasts long enough for
// something to happen beside it.
type slowed struct{ each time.Duration }

func (slowed) Name() string          { return "slowed" }
func (slowed) Collections() []string { return nil }

func (s slowed) Apply(context.Context, eventlog.Envelope, store.Store) error {
	time.Sleep(s.each)
	return nil
}

// A release starts beside the one it replaces. While it rebuilds, the process
// still serving applies new events and serves them; afterwards each holds every
// event once, and neither has stopped.
func TestABuildGoesOnServingWhileAnotherRebuilds(t *testing.T) {
	eachDurableStore(t, aBuildGoesOnServingWhileAnotherRebuilds)
}

func aBuildGoesOnServingWhileAnotherRebuilds(t *testing.T, open func() store.Store, build string) {
	const history = 3 * eventlog.PageSize
	log := eventlog.NewMemory()
	for i := 0; i < history; i++ {
		appendEvent(t, log, "e")
	}
	serving := projection.New(log, open(), counter{}).AsBuild(build + "-1")
	run(t, serving)

	next := projection.New(log, open(), counter{}, slowed{each: 300 * time.Microsecond}).AsBuild(build + "-2")
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan error, 1)
	go func() { started <- next.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		next.Wait()
	})

	// Events recorded while the next build rebuilds, each awaited in the read model
	// of the build still serving.
	during, total := 0, history
	var startErr error
	for rebuilding := true; rebuilding; {
		appendEvent(t, log, "during")
		total++
		if !testutil.EventuallyWithin(t, 20*time.Second, func() bool { return readCount(t, served(t, serving)) == total }) {
			t.Fatalf("the serving build holds %d of %d events while another rebuilds (err %v)", readCount(t, served(t, serving)), total, serving.Err())
		}
		select {
		case startErr = <-started:
			rebuilding = false
		default:
			during++
		}
	}
	if startErr != nil {
		t.Fatalf("the next build did not start: %v", startErr)
	}
	if during == 0 {
		t.Fatal("no event reached the serving build's read model before the next build had finished rebuilding")
	}

	appendEvent(t, log, "after")
	total++
	if !testutil.EventuallyWithin(t, 20*time.Second, func() bool {
		return readCount(t, served(t, serving)) == total && readCount(t, served(t, next)) == total
	}) {
		t.Fatalf("of %d events the serving build holds %d and the next %d", total, readCount(t, served(t, serving)), readCount(t, served(t, next)))
	}
	if err := errors.Join(serving.Err(), next.Err()); err != nil {
		t.Fatalf("a build stopped projecting: %v", err)
	}
}

// documents counts what a collection holds under the name a build keeps it by.
func documents(t *testing.T, st store.Store, collection, build string) int {
	t.Helper()
	recs, err := st.List(context.Background(), projection.KeptAs(collection, build), "")
	if err != nil {
		t.Fatal(err)
	}
	return len(recs)
}

func recorded(t *testing.T, st store.Store, build string) bool {
	t.Helper()
	_, found, err := st.Get(context.Background(), "_projection", projection.RecordOf(build))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Read models no process runs are deleted once the retention window has passed,
// or every release would leave a copy of them in the store.
func TestReadModelsNoProcessRunsAreRetired(t *testing.T) {
	eachDurableStore(t, readModelsNoProcessRunsAreRetired)
}

func readModelsNoProcessRunsAreRetired(t *testing.T, open func() store.Store, build string) {
	st := open()
	log := eventlog.NewMemory()
	for i := 0; i < 4; i++ {
		appendEvent(t, log, "e")
	}
	gone := projection.New(log, st, counter{}, tally{"proj_test_gone"}).AsBuild(build + "-1")
	stop := run(t, gone)
	stop()
	if documents(t, st, countCollection, build+"-1") == 0 || !recorded(t, st, build+"-1") {
		t.Fatal("the first build left no read models to retire")
	}

	running := projection.New(log, st, counter{}).AsBuild(build + "-2").Pacing(10 * time.Millisecond).Keeping(300 * time.Millisecond)
	run(t, running)
	if !recorded(t, st, build+"-1") {
		t.Fatal("the first build was retired the moment another started, with no time for a rollback")
	}
	if !testutil.EventuallyWithin(t, 15*time.Second, func() bool { return !recorded(t, st, build+"-1") }) {
		t.Fatal("the read models of a build no process runs were never retired")
	}
	for _, collection := range []string{countCollection, "proj_test_gone"} {
		if left := documents(t, st, collection, build+"-1"); left != 0 {
			t.Errorf("%d documents of the retired build's %s are still in the store", left, collection)
		}
	}
	if got := readCount(t, served(t, running)); got != 4 {
		t.Fatalf("the running build's read model: count=%d, want 4", got)
	}
	if err := running.Err(); err != nil {
		t.Fatal(err)
	}
}

// A build with a process running is never retired, even when that process's clock
// is so wrong that its signs of life look older than the retention window: what
// tells a live build from a dead one is that its record moves.
func TestALiveBuildIsNotRetiredWhateverTheClocksSay(t *testing.T) {
	eachDurableStore(t, aLiveBuildIsNotRetiredWhateverTheClocksSay)
}

func aLiveBuildIsNotRetiredWhateverTheClocksSay(t *testing.T, open func() store.Store, build string) {
	log := eventlog.NewMemory()
	appendEvent(t, log, "a")
	yesterday := func() time.Time { return time.Now().Add(-24 * time.Hour) }
	// The pace is what a live build may let pass without marking itself. It is long
	// enough here that a machine busy with other tests does not hold the build up
	// for longer, which would make it, by its own contract, not alive.
	const pace = 250 * time.Millisecond
	slow := projection.New(log, open(), counter{}).AsBuild(build + "-1").Pacing(pace).Clocked(yesterday)
	run(t, slow)
	other := projection.New(log, open(), counter{}).AsBuild(build + "-2").Pacing(pace).Keeping(time.Hour)
	run(t, other)

	// Long enough for the other build to look several times.
	time.Sleep(10 * pace)
	appendEvent(t, log, "b")
	if !testutil.EventuallyWithin(t, 10*time.Second, func() bool { return readCount(t, served(t, slow)) == 2 }) {
		t.Fatalf("the live build holds %d of 2 events (err %v)", readCount(t, served(t, slow)), slow.Err())
	}
	if err := errors.Join(slow.Err(), other.Err()); err != nil {
		t.Fatalf("a live build was stopped: %v", err)
	}
}

// A rollback inside the retention window finds the build's read models where it
// left them and replays only the events recorded since.
func TestARollbackInsideTheWindowReplaysOnlyWhatItMissed(t *testing.T) {
	eachDurableStore(t, aRollbackInsideTheWindowReplaysOnlyWhatItMissed)
}

func aRollbackInsideTheWindowReplaysOnlyWhatItMissed(t *testing.T, open func() store.Store, build string) {
	ctx := context.Background()
	inner := eventlog.NewMemory()
	for i := 0; i < 5; i++ {
		appendEvent(t, inner, "e")
	}
	before := projection.New(inner, open(), counter{}).AsBuild(build + "-1")
	stop := run(t, before)
	stop()
	sentinel := store.Key("demo", "main", "sentinel")
	if err := served(t, before).Put(ctx, countCollection, sentinel, json.RawMessage(`true`)); err != nil {
		t.Fatal(err)
	}

	release := projection.New(inner, open(), counter{}).AsBuild(build + "-2").Pacing(10 * time.Millisecond)
	run(t, release)
	for i := 0; i < 3; i++ {
		appendEvent(t, inner, "e")
	}
	if !testutil.Eventually(t, func() bool { return readCount(t, served(t, release)) == 8 }) {
		t.Fatalf("the release holds %d of 8 events", readCount(t, served(t, release)))
	}
	// Several looks by the release, none of which may retire the build before it.
	time.Sleep(200 * time.Millisecond)

	log := &watched{Log: inner}
	rolledBack := projection.New(log, open(), counter{}).AsBuild(build + "-1")
	run(t, rolledBack)
	if _, kept, _ := served(t, rolledBack).Get(ctx, countCollection, sentinel); !kept {
		t.Fatal("the rollback rebuilt read models it still had")
	}
	if got := readCount(t, served(t, rolledBack)); got != 8 {
		t.Fatalf("after the rollback: count=%d, want 8 (each event once)", got)
	}
	if _, _, from := log.reads(); len(from) == 0 || from[0] != 6 {
		t.Fatalf("the rollback read the log from %v; want it to begin at 6, the first event it missed", from)
	}
}

// A process whose read models are retired while it runs has shown no sign of life
// for the whole retention window. It must fail, so that something restarts it, and
// the restart must rebuild what was deleted.
func TestAProcessWhoseReadModelsWereRetiredFailsAndARestartRebuilds(t *testing.T) {
	eachDurableStore(t, aProcessWhoseReadModelsWereRetiredFailsAndARestartRebuilds)
}

func aProcessWhoseReadModelsWereRetiredFailsAndARestartRebuilds(t *testing.T, open func() store.Store, build string) {
	st := open()
	log := eventlog.NewMemory()
	appendEvent(t, log, "a")
	appendEvent(t, log, "b")
	// A process that marks itself alive once an hour is, to any other build, one
	// that has stopped.
	silent := projection.New(log, open(), counter{}).AsBuild(build + "-1").Pacing(time.Hour)
	stop := run(t, silent)
	other := projection.New(log, open(), counter{}).AsBuild(build + "-2").Pacing(10 * time.Millisecond).Keeping(100 * time.Millisecond)
	run(t, other)
	if !testutil.EventuallyWithin(t, 15*time.Second, func() bool { return !recorded(t, st, build+"-1") }) {
		t.Fatal("the silent build was never retired")
	}

	appendEvent(t, log, "c")
	if !testutil.EventuallyWithin(t, 10*time.Second, func() bool { return silent.Err() != nil }) {
		t.Fatal("a process went on as if it still had the read models another build deleted")
	}
	if err := silent.Err(); !strings.Contains(err.Error(), "retired") || !strings.Contains(err.Error(), build+"-1") {
		t.Fatalf("the failure does not say what happened: %v", err)
	}
	stop()

	restarted := projection.New(log, open(), counter{}).AsBuild(build + "-1")
	run(t, restarted)
	if got := readCount(t, served(t, restarted)); got != 3 {
		t.Fatalf("after the restart: count=%d, want 3 (rebuilt from the log)", got)
	}
	if err := errors.Join(restarted.Err(), other.Err()); err != nil {
		t.Fatal(err)
	}
}

// Releases before this one kept a single set of read models under bare collection
// names. A store in that layout is served through the upgrade — the earlier
// release's documents stay while its progress still moves — and is cleared once it
// has stood still for the retention window, leaving a progress document the earlier
// release cannot use.
func TestAStoreInAnEarlierLayoutIsServedThroughTheUpgradeAndThenCleared(t *testing.T) {
	layouts := map[string]map[string]string{
		// Progress for each projector with the build that wrote it, and the single
		// checkpoint before it already replaced.
		"progress for each projector": {
			"progress":     `{"projectors":{"counter":{"seq":3,"build":"earlier"}}}`,
			"applied_head": `{"seq":"retired","retired":"progress is kept for each projector"}`,
		},
		// One sequence number for every projector at once.
		"a single checkpoint": {
			"applied_head": `{"seq":3}`,
		},
	}
	for name, layout := range layouts {
		t.Run(name, func(t *testing.T) {
			eachDurableStore(t, func(t *testing.T, open func() store.Store, build string) {
				aStoreInAnEarlierLayoutIsServedThenCleared(t, open(), build, layout)
			})
		})
	}
}

func aStoreInAnEarlierLayoutIsServedThenCleared(t *testing.T, st store.Store, build string, layout map[string]string) {
	ctx := context.Background()
	log := eventlog.NewMemory()
	for i := 0; i < 3; i++ {
		appendEvent(t, log, "e")
	}
	// What the earlier release left: its read model under the bare name, and its
	// progress. Other tests share a database that outlives them, so start from what
	// this one writes.
	if err := st.Reset(ctx, countCollection); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"progress", "applied_head", "earlier_seen"} {
		if err := st.Delete(ctx, "_projection", key); err != nil {
			t.Fatal(err)
		}
	}
	earlierCount := store.Key("demo", "main", "n")
	if err := st.Put(ctx, countCollection, earlierCount, json.RawMessage(`3`)); err != nil {
		t.Fatal(err)
	}
	for key, doc := range layout {
		if err := st.Put(ctx, "_projection", key, json.RawMessage(doc)); err != nil {
			t.Fatal(err)
		}
	}
	bare := func() bool {
		_, found, err := st.Get(ctx, countCollection, earlierCount)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}

	rt := projection.New(log, st, counter{}).AsBuild(build).Pacing(10 * time.Millisecond).Keeping(400 * time.Millisecond)
	run(t, rt)
	if got := readCount(t, served(t, rt)); got != 3 {
		t.Fatalf("this release's read model: count=%d, want 3, built from the log", got)
	}
	if !bare() {
		t.Fatal("the earlier release's read model was deleted as this release started, under replicas that may still serve it")
	}

	// A replica of the earlier release that is still applying events moves its
	// progress; while it does, its read models are left alone.
	moving := "progress"
	if _, has := layout[moving]; !has {
		moving = "applied_head"
	}
	for seq := 4; seq < 12; seq++ {
		doc := `{"seq":` + strconv.Itoa(seq) + `}`
		if moving == "progress" {
			doc = `{"projectors":{"counter":{"seq":` + strconv.Itoa(seq) + `,"build":"earlier"}}}`
		}
		if err := st.Put(ctx, "_projection", moving, json.RawMessage(doc)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if !bare() {
			t.Fatalf("the earlier release's read model was deleted while its progress was still moving (at %d)", seq)
		}
	}

	if !testutil.EventuallyWithin(t, 15*time.Second, func() bool { return !bare() }) {
		t.Fatal("the earlier release's read model was never cleared")
	}
	// What each earlier release makes of the documents it reads.
	var perProjector struct {
		Projectors map[string]struct {
			Seq   uint64 `json:"seq"`
			Build string `json:"build"`
		} `json:"projectors"`
	}
	raw, found, err := st.Get(ctx, "_projection", "progress")
	if err != nil || !found {
		t.Fatalf("no progress document was left for the earlier release to find: found=%v err=%v", found, err)
	}
	if err := json.Unmarshal(raw, &perProjector); err != nil {
		t.Fatalf("the earlier release cannot decode %s: %v", raw, err)
	}
	if _, kept := perProjector.Projectors["counter"]; kept {
		t.Fatalf("the earlier release still finds its projector in %s and would go on writing", raw)
	}
	var single struct {
		Seq uint64 `json:"seq"`
	}
	raw, found, err = st.Get(ctx, "_projection", "applied_head")
	if err != nil || !found {
		t.Fatalf("no checkpoint was left for the release before that to find: found=%v err=%v", found, err)
	}
	if err := json.Unmarshal(raw, &single); err == nil {
		t.Fatalf("a release with a single checkpoint would read %s as checkpoint %d and go on writing", raw, single.Seq)
	}
	if got := readCount(t, served(t, rt)); got != 3 {
		t.Fatalf("this release's read model after the clearing: count=%d, want 3", got)
	}
	if err := rt.Err(); err != nil {
		t.Fatal(err)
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
		"a collection named for a build": {tally{"proj_test_same@build"}},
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
