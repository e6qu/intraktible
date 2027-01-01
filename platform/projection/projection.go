// SPDX-License-Identifier: AGPL-3.0-or-later

// Package projection runs the read side: it folds the event log into the
// materialized store and keeps it current from the log's subscription. An
// ephemeral store is rebuilt from offset 0 at every start. In a durable store each
// build of the program keeps read models of its own: it resumes, projector by
// projector, what it wrote itself and builds the rest from the first event, a page
// of the log at a time, beside whatever build is already serving. So what a
// process serves was always folded from the whole log by the code it runs, and a
// release starts without stopping the one it replaces.
package projection

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/metrics"
	"github.com/e6qu/intraktible/platform/store"
)

// Projector folds events into the store. Implementations must be deterministic:
// applying the same events in order always yields the same state.
//
// A projector reads and writes only the collections it lists. The runtime holds it
// to that, because it is what lets one projector be rebuilt alone: replaying a
// projector that read what another wrote would read today's documents where the
// first run read that day's.
type Projector interface {
	Name() string
	// Collections lists the store collections this projector owns; the runtime
	// resets them before a rebuild so replaying into a non-empty store is
	// idempotent. May be empty for a projector that writes nothing.
	Collections() []string
	Apply(ctx context.Context, e eventlog.Envelope, s store.Store) error
}

// Disposer is a projector that also removes documents it does not own: content the
// platform must stop holding at the moment an event says so, deleted in the
// transaction that marks it gone in the view. It is the one thing a projector may
// do outside its collections, and it is only a delete. A delete reads nothing and
// deleting again changes nothing, so the projector can still be rebuilt alone, and
// two builds that each replay the event remove the same document. The keys must
// never be reused, or a replay would remove a later document.
type Disposer interface {
	Disposes() []string
}

const (
	// DefaultRetention is how long the read models of a build that shows no sign of
	// life are kept before they are deleted.
	DefaultRetention = time.Hour
	// defaultPace is how often a process marks its build alive.
	defaultPace = 30 * time.Second
)

// owned is a projector with the collections it may touch, and those it may only
// delete from.
type owned struct {
	Projector
	collections map[string]bool
	disposes    map[string]bool
}

// Runtime applies a set of projectors to the log.
type Runtime struct {
	log        eventlog.Log
	store      store.Store
	tx         store.TxStore // non-nil when the store supports atomic transactions
	projectors []owned
	// reads are read-model collections this program reads but this process does not
	// project: another process of the same build, run with other modules, keeps them.
	reads []string

	retention time.Duration
	pace      time.Duration
	now       func() time.Time

	// What follows is fixed once the runtime is resolved, which the first of Store,
	// Start and RebuildTo does. A durable store has a build, the key of that build's
	// record, and the names under which the build keeps each read-model collection;
	// an ephemeral one has none of them.
	resolved  bool
	build     string
	recordKey string
	names     map[string]string

	// written is this build's record as this runtime last committed it, and decoded
	// is what it holds. A store that returns a document as it was written returns
	// these bytes again when no other process has written since, and the runtime then
	// need not decode it for every event. Only the goroutine that applies events
	// touches them.
	written []byte
	decoded record

	mu      sync.Mutex
	err     error
	applied uint64 // highest seq applied this run (guards against re-apply)
	done    chan struct{}
}

// New builds a Runtime. The store must be crash-safe by construction: either a
// store.TxStore (progress advances atomically with each event) or one that
// declares store.Ephemeral (a restart loses everything, so a full rebuild is
// always safe). A durable store that is neither would silently double-count
// non-idempotent projector counters on crash recovery — so it is rejected here,
// loudly, rather than deferring the corruption to a production crash.
//
// Two projectors with one name would share a line of progress, and two with one
// collection would each clear the other's documents when rebuilt, so both are
// rejected the same way.
func New(log eventlog.Log, st store.Store, projectors ...Projector) *Runtime {
	r := &Runtime{
		log: log, store: st, done: make(chan struct{}),
		retention: DefaultRetention, pace: defaultPace, now: time.Now,
	}
	names := map[string]bool{}
	owners := map[string]string{}
	for _, p := range projectors {
		if names[p.Name()] {
			panic(fmt.Sprintf("projection: two projectors are named %q", p.Name()))
		}
		names[p.Name()] = true
		o := owned{Projector: p, collections: map[string]bool{}, disposes: map[string]bool{}}
		for _, c := range p.Collections() {
			if other, taken := owners[c]; taken {
				panic(fmt.Sprintf("projection: collection %q is claimed by both %q and %q", c, other, p.Name()))
			}
			if strings.Contains(c, buildSeparator) {
				panic(fmt.Sprintf("projection: collection %q of %q contains %q, which names the build that wrote a collection", c, p.Name(), buildSeparator))
			}
			owners[c] = p.Name()
			o.collections[c] = true
		}
		if d, ok := p.(Disposer); ok {
			for _, c := range d.Disposes() {
				o.disposes[c] = true
			}
		}
		r.projectors = append(r.projectors, o)
	}
	// What one projector disposes of, no projector may own: the owner's documents
	// would vanish under it, and come back when it was rebuilt.
	for _, p := range r.projectors {
		for c := range p.disposes {
			if owner, taken := owners[c]; taken {
				panic(fmt.Sprintf("projection: %q disposes of collection %q, which %q owns", p.Name(), c, owner))
			}
		}
	}
	switch s := st.(type) {
	case store.TxStore:
		r.tx = s
	case store.Ephemeral:
		// non-atomic apply path is safe; a crash triggers a full rebuild
	default:
		panic("projection: store must implement store.TxStore (durable) or store.Ephemeral (rebuilt on restart) — a durable non-transactional store would double-count projector counters on crash recovery")
	}
	return r
}

// AsBuild names the build a durable store will record for this runtime, in place
// of the digest of the running program. It is how a test stands in for a second
// release without compiling one.
func (r *Runtime) AsBuild(build string) *Runtime {
	r.configuring("AsBuild")
	r.build = build
	return r
}

// Reading names read models this program reads that this process does not project:
// those of the modules it was started without. Another process of the same build
// keeps them, and this one must look for them where that build keeps them.
func (r *Runtime) Reading(projectors ...Projector) *Runtime {
	r.configuring("Reading")
	for _, p := range projectors {
		r.reads = append(r.reads, p.Collections()...)
	}
	return r
}

// Keeping sets how long the read models of a build that shows no sign of life are
// kept. Within that time a rollback to the build finds them and replays only what
// it missed; after it they are deleted, and a rollback rebuilds.
func (r *Runtime) Keeping(retention time.Duration) *Runtime {
	r.configuring("Keeping")
	if retention <= 0 {
		panic(fmt.Sprintf("projection: read models cannot be kept for %s; the time must be positive", retention))
	}
	r.retention = retention
	return r
}

// Pacing sets how often a process marks its build alive. A build is looked at for
// retirement half as often, so that a live one has always moved between two looks.
func (r *Runtime) Pacing(pace time.Duration) *Runtime {
	r.configuring("Pacing")
	if pace <= 0 {
		panic(fmt.Sprintf("projection: a process cannot mark its build alive every %s; the interval must be positive", pace))
	}
	r.pace = pace
	return r
}

// configuring refuses a setting that arrives after the runtime has handed out
// names that depend on it.
func (r *Runtime) configuring(what string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.resolved {
		panic("projection: " + what + " was called after the runtime's store was in use")
	}
}

// resolve fixes, once, the build and the names it keeps its read models under.
func (r *Runtime) resolve() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.resolved {
		return nil
	}
	if r.tx != nil {
		if r.build == "" {
			build, err := thisBuild()
			if err != nil {
				return err
			}
			r.build = build
		}
		r.recordKey = recordPrefix + r.build
		r.names = map[string]string{}
		for _, p := range r.projectors {
			for c := range p.collections {
				r.names[c] = physical(c, r.build)
			}
		}
		for _, c := range r.reads {
			r.names[c] = physical(c, r.build)
		}
	}
	r.resolved = true
	return nil
}

// Store returns the store as the rest of the program reads it: each read model is
// the one this build wrote, and everything else the store holds is where it always
// was. Reading the store the runtime was given instead would find no read model in
// a durable store, because none is kept under a bare name.
func (r *Runtime) Store() (store.Store, error) {
	if err := r.resolve(); err != nil {
		return nil, err
	}
	if r.tx == nil {
		return r.store, nil
	}
	return viewStore{view: view{inner: r.store, names: r.names}, txs: r.tx}, nil
}

// through is s as a projector must see it: under this build's names.
func (r *Runtime) through(s store.Store) store.Store {
	if r.names == nil {
		return s
	}
	return view{inner: s, names: r.names}
}

// Start brings the projections up to date — resuming each projector from its
// recorded progress when a durable store has it under this build, else building it
// from offset 0 — then consumes live events until ctx is cancelled. It returns
// after the initial catch-up so the server starts with current state. A live apply
// error stops the consumer and is surfaced via Err (fail loudly).
func (r *Runtime) Start(ctx context.Context) error {
	if err := r.resolve(); err != nil {
		close(r.done)
		return err
	}
	sub, cancel := r.log.Subscribe()
	if err := r.bootstrap(ctx); err != nil {
		cancel()
		close(r.done)
		return err
	}
	var running sync.WaitGroup
	running.Go(func() {
		defer cancel()
		r.consume(ctx, sub)
	})
	if r.tx != nil {
		running.Go(func() { r.keepHouse(ctx) })
	}
	go func() {
		running.Wait()
		close(r.done)
	}()
	return nil
}

// consume applies delivered events until ctx is cancelled or one fails. On a
// durable store it is also what marks the build alive, so that a process which has
// stopped applying events stops looking alive.
func (r *Runtime) consume(ctx context.Context, sub <-chan eventlog.Envelope) {
	var beat <-chan time.Time
	if r.tx != nil {
		ticker := time.NewTicker(r.pace)
		defer ticker.Stop()
		beat = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat:
			if err := r.markAlive(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				r.setErr(err)
				slog.Error("projection: marking the build alive failed; consumer stopped", "build", r.build, "err", err)
				return
			}
		case e, ok := <-sub:
			if !ok {
				return
			}
			if err := r.applyOne(ctx, e); err != nil {
				if ctx.Err() != nil {
					return
				}
				r.setErr(err)
				slog.Error("projection: live apply failed; consumer stopped",
					"seq", e.Seq, "type", e.Type, "err", err)
				return
			}
		}
	}
}

// Wait blocks until the work started by Start has stopped. Callers cancel the
// Start context first, then Wait, so no in-flight apply can race a subsequent
// rebuild into the same store.
func (r *Runtime) Wait() {
	<-r.done
}

// bootstrap brings the store current before the live consumer starts. The ephemeral
// store fully rebuilds (a restart lost everything). A durable store is caught up a
// page at a time under this build's lock, so that N replicas booting against the
// same store don't each rebuild and double-count — the same single-writer property
// the live apply has.
func (r *Runtime) bootstrap(ctx context.Context) error {
	if r.tx == nil {
		return r.bootstrapEphemeral(ctx)
	}
	return r.bootstrapDurable(ctx)
}

// bootstrapEphemeral rebuilds the in-memory store from offset 0 (a single process
// owns it — no cross-replica race), bounded to the head snapshot so events appended
// during boot are applied once by the live consumer, not twice.
func (r *Runtime) bootstrapEphemeral(ctx context.Context) error {
	head := r.log.Head()
	if _, err := r.rebuild(ctx, head); err != nil {
		return err
	}
	r.setApplied(head)
	return nil
}

// applyOne applies a delivered event. Already-applied events are no-ops (the
// boot-rebuild/live-bus overlap and resume can never double-apply). On a gap —
// the in-process bus drops to a slow subscriber, or a backend delivers out of
// order — it backfills the missing range from the authoritative, ordered log so
// the read model never silently skips an event.
func (r *Runtime) applyOne(ctx context.Context, e eventlog.Envelope) error {
	applied := r.Applied()
	switch {
	case e.Seq <= applied:
		return nil
	case e.Seq == applied+1:
		return r.applyContiguous(ctx, e)
	}
	// Gap: re-read from the applied head and apply the missing events in order. The
	// delivered event is within this range (its Seq <= the log head we read), so
	// it is applied here and is a no-op when the bus redelivers it.
	err := eventlog.Each(ctx, r.log, applied+1, func(be eventlog.Envelope) error {
		if be.Seq <= r.Applied() {
			return nil
		}
		return r.applyContiguous(ctx, be)
	})
	if err != nil {
		return fmt.Errorf("projection: backfill from seq %d: %w", applied+1, err)
	}
	return nil
}

// applyContiguous applies a single next-in-sequence event and advances progress,
// atomically when the store supports transactions. It REFUSES a non-contiguous
// event (Seq != applied+1): the caller must only reach here with the immediate
// successor, so a gap means a lower seq isn't yet visible in the log (e.g. an
// uncommitted Postgres BIGSERIAL row that a higher seq committed ahead of).
// Advancing past that gap would permanently skip the missing event from the
// incremental read model, so we fail LOUD instead — the runtime surfaces the error
// (/healthz degraded) and re-applies the range once the lower seq is visible.
func (r *Runtime) applyContiguous(ctx context.Context, e eventlog.Envelope) error {
	if r.tx != nil {
		return r.applyDurable(ctx, e)
	}
	// Ephemeral store (memory): a single process owns it — no cross-replica
	// sharing — so the in-memory head is authority. No atomicity needed: a crash
	// loses everything and the next boot fully rebuilds.
	applied := r.Applied()
	if e.Seq != applied+1 {
		return fmt.Errorf("projection: refusing to apply seq %d over applied head %d — a lower seq is not yet visible in the log; advancing past it would skip an event", e.Seq, applied)
	}
	if err := applyTo(ctx, e, r.store, r.projectors); err != nil {
		return err
	}
	r.setApplied(e.Seq)
	return nil
}

// gapIsPermanent reports whether the log truly holds nothing between a projector's
// durable progress and next, so advancing over the gap skips no event. It asks the
// log rather than reasoning from the seq alone: if anything between them exists,
// the poller still owes us those events and this must not move.
func (r *Runtime) gapIsPermanent(ctx context.Context, durable, next uint64) (bool, error) {
	// The log answers in seq order, so the first event it hands back is the lowest
	// one above the progress. If that is still below next, the gap is not a gap:
	// those events exist and are owed.
	evs, err := r.log.ReadPage(ctx, durable+1, 1)
	if err != nil {
		return false, fmt.Errorf("projection: read log to size the gap below seq %d: %w", next, err)
	}
	if len(evs) > 0 && evs[0].Seq < next {
		return false, nil
	}
	return true, nil
}

func (r *Runtime) setApplied(seq uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if seq > r.applied {
		r.applied = seq
		metrics.SetProjectionApplied(seq)
	}
}

// RebuildTo replays the durable log into the projections, applying only events
// with Seq <= upTo (upTo 0 means all), and returns the number applied. It is the
// basis for operator rebuild and log-based rollback: rebuilding into a fresh store
// as of an earlier seq yields the exact state at that point without mutating the
// append-only log. It records no progress: what it leaves is a view as of a moment,
// and a runtime started on that store afterwards rebuilds it.
func (r *Runtime) RebuildTo(ctx context.Context, upTo uint64) (int, error) {
	if err := r.resolve(); err != nil {
		return 0, err
	}
	if upTo == 0 {
		upTo = math.MaxUint64
	}
	return r.rebuild(ctx, upTo)
}

// rebuild clears the projectors' collections and replays into them every event up
// to and including upTo, a page of the log at a time.
func (r *Runtime) rebuild(ctx context.Context, upTo uint64) (int, error) {
	st := r.through(r.store)
	// Reset each projector's collections first so a rebuild into a non-empty
	// store (a durable store, or a repeated rebuild) is idempotent.
	for _, p := range r.projectors {
		for c := range p.collections {
			if err := st.Reset(ctx, c); err != nil {
				return 0, fmt.Errorf("projection: reset %s: %w", c, err)
			}
		}
	}
	applied := 0
	next := uint64(1)
	for {
		page, err := r.log.ReadPage(ctx, next, eventlog.PageSize)
		if err != nil {
			return applied, fmt.Errorf("projection: read log: %w", err)
		}
		if len(page) == 0 {
			return applied, nil
		}
		for _, e := range page {
			if e.Seq > upTo {
				return applied, nil
			}
			if err := applyTo(ctx, e, st, r.projectors); err != nil {
				return applied, fmt.Errorf("projection: rebuild at seq %d: %w", e.Seq, err)
			}
			applied++
		}
		next = page[len(page)-1].Seq + 1
	}
}

// applyTo applies one event to each of the given projectors, each through a view
// of the store that holds only its own collections.
func applyTo(ctx context.Context, e eventlog.Envelope, s store.Store, projectors []owned) error {
	for _, p := range projectors {
		if err := p.Apply(ctx, e, scoped{Store: s, projector: p.Name(), collections: p.collections, disposes: p.disposes}); err != nil {
			return fmt.Errorf("projector %q: %w", p.Name(), err)
		}
	}
	return nil
}

// setErr records why the runtime has stopped doing its work; the first reason is
// the one kept.
func (r *Runtime) setErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = err
	}
	metrics.IncProjectionErrors()
}

// Err returns the first error that stopped the runtime's work, if any.
func (r *Runtime) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// Applied returns the highest event Seq applied to the store this run. Tests use
// it to wait for read-after-write consistency; live reads are eventually
// consistent by design (bounded by bus/poll lag).
func (r *Runtime) Applied() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.applied
}
