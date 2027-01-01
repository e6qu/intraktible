// SPDX-License-Identifier: AGPL-3.0-or-later

// Package projection runs the read side: it folds the event log into the
// materialized store and keeps it current from the log's subscription. An
// ephemeral store is rebuilt from offset 0 at every start. A durable store resumes,
// projector by projector, what the running build itself wrote, and rebuilds the
// rest, so what a process serves was always folded from the whole log by the code
// it runs.
package projection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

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
// deleting again changes nothing, so the projector can still be rebuilt alone. The
// keys must never be reused, or a replay would remove a later document.
type Disposer interface {
	Disposes() []string
}

// A durable store keeps one document of progress: for each projector, the last
// event it applied and the build that applied it. It is owned by no projector, so a
// rebuild never resets it. Every writer locks it for the whole of an event, which
// is what makes the projections single-writer: across replicas, and across
// processes that run different projectors on one store.
const (
	progressCollection = "_projection"
	progressKey        = "progress"
	// legacyCheckpointKey held one sequence number for every projector at once.
	legacyCheckpointKey = "applied_head"
)

type progress struct {
	Projectors map[string]mark `json:"projectors"`
}

// mark is one projector's place in the log, and who put it there.
type mark struct {
	Seq   uint64 `json:"seq"`
	Build string `json:"build"`
}

// retiredCheckpoint replaces the single checkpoint earlier releases kept. Such a
// release decodes "seq" as a number, so it fails at its next event or its next
// start instead of applying events here a second time with the logic it carries.
type retiredCheckpoint struct {
	Seq     string `json:"seq"`
	Retired string `json:"retired"`
}

// Replaced is why a process has stopped projecting: another build now owns the
// read models it was keeping. It is not a failure to recover from by restarting. A
// restart would rebuild the store with this process's logic and the two builds
// would take it from each other in turns; the process is meant to be removed.
type Replaced struct {
	Projector string
	Build     string
}

func (r *Replaced) Error() string {
	if r.Build == "" {
		return fmt.Sprintf("projection: the store no longer records progress for %q; another program has taken it over, and this process has stopped projecting", r.Projector)
	}
	return fmt.Sprintf("projection: build %s now owns the read model %q; this process has stopped projecting and is meant to be replaced", r.Build, r.Projector)
}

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
	build      string // who a durable store records as the writer; unused by an ephemeral one

	// written is the progress document as this runtime last committed it, and
	// decoded is what it holds. A store that returns a document as it was written
	// returns these bytes again when no other process has written since, and the
	// runtime then need not decode it for every event. Only the goroutine that
	// applies events touches them.
	written []byte
	decoded progress

	mu       sync.Mutex
	err      error
	replaced *Replaced
	applied  uint64 // highest seq applied this run (guards against re-apply)
	done     chan struct{}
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
	r := &Runtime{log: log, store: st, done: make(chan struct{})}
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
	r.build = build
	return r
}

// Start brings the projections up to date — resuming each projector from its
// recorded progress when a durable store has it under this build, else rebuilding
// it from offset 0 — then consumes live events until ctx is cancelled. It returns
// after the initial catch-up so the server starts with current state. A live apply
// error stops the consumer and is surfaced via Err (fail loudly); being replaced by
// another build stops it too, and is surfaced via Replaced.
func (r *Runtime) Start(ctx context.Context) error {
	sub, cancel := r.log.Subscribe()
	if err := r.bootstrap(ctx); err != nil {
		cancel()
		close(r.done)
		return err
	}
	go func() {
		defer cancel()
		defer close(r.done)
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-sub:
				if !ok {
					return
				}
				if err := r.applyOne(ctx, e); err != nil {
					var replaced *Replaced
					if errors.As(err, &replaced) {
						r.setReplaced(replaced)
						slog.Warn("projection: replaced by another build; consumer stopped",
							"seq", e.Seq, "projector", replaced.Projector, "build", replaced.Build)
						return
					}
					r.setErr(err)
					slog.Error("projection: live apply failed; consumer stopped",
						"seq", e.Seq, "type", e.Type, "err", err)
					return
				}
			}
		}
	}()
	return nil
}

// Wait blocks until the live consumer started by Start exits. Callers cancel
// the Start context first, then Wait, so no in-flight apply can race a
// subsequent rebuild into the same store.
func (r *Runtime) Wait() {
	<-r.done
}

// bootstrap brings the store current before the live consumer starts. The ephemeral
// store fully rebuilds (a restart lost everything). A durable store catches up inside
// ONE lock-coordinated transaction so that N replicas booting against the same store
// don't each rebuild and double-count — the same single-writer property the live
// apply has.
func (r *Runtime) bootstrap(ctx context.Context) error {
	if r.tx == nil {
		return r.bootstrapEphemeral(ctx)
	}
	if r.build == "" {
		build, err := thisBuild()
		if err != nil {
			return err
		}
		r.build = build
	}
	return r.bootstrapDurable(ctx)
}

// bootstrapEphemeral rebuilds the in-memory store from offset 0 (a single process
// owns it — no cross-replica race), bounded to the head snapshot so events appended
// during boot are applied once by the live consumer, not twice.
func (r *Runtime) bootstrapEphemeral(ctx context.Context) error {
	head := r.log.Head()
	if _, err := r.RebuildTo(ctx, head); err != nil {
		return err
	}
	r.setApplied(head)
	return nil
}

// bootstrapDurable catches a transactional durable store up to the log head inside a
// single transaction that locks the progress document. Concurrent replicas serialize
// on that lock: the first builds and commits; the rest find their projectors already
// at or past head and do nothing.
//
// Each projector is taken on its own record. One this build has kept resumes from
// where it stopped, without a reset. One recorded under another build, or not
// recorded at all — a new store, a projector this release added, a release whose
// logic differs — has its collections cleared and is replayed from the first event.
// So what a process serves was always built from the whole log by the code it runs.
func (r *Runtime) bootstrapDurable(ctx context.Context) (err error) {
	head := r.log.Head()
	tx, err := r.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("projection: begin bootstrap tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// Create the progress document if absent so the lock below has a row to hold and
	// concurrent bootstraps serialize on it (Postgres); a no-op on an existing row.
	if err := ensureProgress(ctx, tx); err != nil {
		return err
	}
	prog, _, err := r.readProgressLocked(ctx, tx)
	if err != nil {
		return fmt.Errorf("projection: lock progress for bootstrap: %w", err)
	}
	if err := store.PutDoc(ctx, tx, progressCollection, legacyCheckpointKey, retiredCheckpoint{
		Seq:     "retired",
		Retired: "progress is kept for each projector under " + progressCollection + "/" + progressKey + "; a release that reads this checkpoint must not write to this store",
	}); err != nil {
		return fmt.Errorf("projection: retire the single checkpoint: %w", err)
	}

	// next is the first event each projector still owes; a rebuilt one owes them all.
	next := make([]uint64, len(r.projectors))
	lowest := head + 1
	rebuilt := 0
	for i, p := range r.projectors {
		m, kept := prog.Projectors[p.Name()]
		if kept && m.Build == r.build {
			next[i] = m.Seq + 1
		} else {
			for c := range p.collections {
				if err := tx.Reset(ctx, c); err != nil {
					return fmt.Errorf("projection: reset %s during bootstrap: %w", c, err)
				}
			}
			next[i] = 1
			rebuilt++
		}
		if next[i] < lowest {
			lowest = next[i]
		}
	}
	if rebuilt > 0 {
		slog.Info("projection: rebuilding read models from the log",
			"projectors", rebuilt, "of", len(r.projectors), "events", head, "build", r.build)
	}

	if lowest <= head {
		evs, err := r.log.Read(ctx, lowest)
		if err != nil {
			return fmt.Errorf("projection: read log for bootstrap: %w", err)
		}
		behind := make([]owned, 0, len(r.projectors))
		for _, e := range evs {
			if e.Seq > head {
				break
			}
			behind = behind[:0]
			for i, p := range r.projectors {
				if next[i] <= e.Seq {
					behind = append(behind, p)
				}
			}
			if err := applyTo(ctx, e, tx, behind); err != nil {
				return fmt.Errorf("projection: bootstrap at seq %d: %w", e.Seq, err)
			}
		}
	}

	// A peer may have carried a projector past the head read above; never move one
	// back. Whatever is still behind the others is caught up by the live consumer.
	applied := head
	for i, p := range r.projectors {
		seq := head
		if next[i] > head+1 {
			seq = next[i] - 1
		}
		prog.Projectors[p.Name()] = mark{Seq: seq, Build: r.build}
		if i == 0 || seq < applied {
			applied = seq
		}
	}
	if err := store.PutDoc(ctx, tx, progressCollection, progressKey, prog); err != nil {
		return fmt.Errorf("projection: write progress: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("projection: commit bootstrap to %d: %w", head, err)
	}
	committed = true
	r.setApplied(applied)
	return nil
}

// ensureProgress makes the progress document exist (empty if it did not) so the
// GetForUpdate that follows has a row to lock. PutIfAbsent never clobbers one.
func ensureProgress(ctx context.Context, tx store.Tx) error {
	doc, err := json.Marshal(progress{Projectors: map[string]mark{}})
	if err != nil {
		return fmt.Errorf("projection: encode progress: %w", err)
	}
	return tx.PutIfAbsent(ctx, progressCollection, progressKey, doc)
}

// applyOne applies a delivered event. Already-applied events are no-ops (the
// boot-rebuild/live-bus overlap and resume can never double-apply). On a gap —
// the in-process bus drops to a slow subscriber, or a backend delivers out of
// order — it backfills the missing range from the authoritative, ordered log so
// the read model never silently skips an event.
func (r *Runtime) applyOne(ctx context.Context, e eventlog.Envelope) error {
	r.mu.Lock()
	applied := r.applied
	r.mu.Unlock()
	switch {
	case e.Seq <= applied:
		return nil
	case e.Seq == applied+1:
		return r.applyContiguous(ctx, e)
	}
	// Gap: re-read from the applied head and apply the missing events in order. The
	// delivered event is within this range (its Seq <= the log head we read), so
	// it is applied here and is a no-op when the bus redelivers it.
	evs, err := r.log.Read(ctx, applied+1)
	if err != nil {
		return fmt.Errorf("projection: backfill from seq %d: %w", applied+1, err)
	}
	for _, be := range evs {
		r.mu.Lock()
		a := r.applied
		r.mu.Unlock()
		if be.Seq <= a {
			continue
		}
		if err := r.applyContiguous(ctx, be); err != nil {
			return err
		}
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
	if r.tx == nil {
		// Ephemeral store (memory): a single process owns it — no cross-replica
		// sharing — so the in-memory head is authority. No atomicity needed: a crash
		// loses everything and the next boot fully rebuilds.
		r.mu.Lock()
		applied := r.applied
		r.mu.Unlock()
		if e.Seq != applied+1 {
			return fmt.Errorf("projection: refusing to apply seq %d over applied head %d — a lower seq is not yet visible in the log; advancing past it would skip an event", e.Seq, applied)
		}
		if err := applyTo(ctx, e, r.store, r.projectors); err != nil {
			return err
		}
		r.setApplied(e.Seq)
		return nil
	}
	// Durable, transactional store: the DURABLE progress — read under a lock inside
	// the tx — is authority, not this process's in-memory head. This makes the apply
	// single-writer for every projector: when N runtimes share one store, they
	// serialize on the progress document (SELECT … FOR UPDATE on Postgres; SQLite
	// takes the database's write lock when the transaction begins), so each event's
	// non-idempotent projectors run exactly once between them instead of once per
	// process. Runtimes with different projectors serialize on it too, and each
	// advances only its own.
	tx, err := r.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("projection: begin tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	prog, found, err := r.readProgressLocked(ctx, tx)
	if err != nil {
		return fmt.Errorf("projection: lock progress: %w", err)
	}
	behind := make([]owned, 0, len(r.projectors))
	settledBelow := map[uint64]bool{}
	for _, p := range r.projectors {
		m, kept := prog.Projectors[p.Name()]
		if !found || !kept {
			return &Replaced{Projector: p.Name()}
		}
		if m.Build != r.build {
			return &Replaced{Projector: p.Name(), Build: m.Build}
		}
		switch {
		case e.Seq <= m.Seq:
			// Another process already applied this event to this projector (its
			// progress advanced past it under the lock).
			continue
		case e.Seq != m.Seq+1:
			// A gap is not automatically a missing event. BIGSERIAL hands out a seq at
			// INSERT and does not give it back when the transaction dies, so every
			// crashed or rolled-back append burns its number permanently — and an
			// unclean shutdown produces a run of them. Waiting for those forever wedges
			// the read side of a live deployment: on 2026-09-11 a machine lost power and
			// came back with seqs 569262..569284 burned, and this refused every event
			// after them until the process was restarted into the bootstrap path, which
			// has never required contiguity.
			//
			// Whether the gap can still fill is knowable rather than a guess. Append
			// assigns its seq under a session-wide advisory lock and commits before
			// releasing it, so seq order is commit order: by the time a higher seq is
			// visible, every lower one has already committed or aborted. A gap below a
			// visible seq is therefore closed for good, and the only question is whether
			// the log really holds nothing in it.
			settled, asked := settledBelow[m.Seq]
			if !asked {
				settled, err = r.gapIsPermanent(ctx, m.Seq, e.Seq)
				if err != nil {
					return err
				}
				settledBelow[m.Seq] = settled
			}
			if !settled {
				return fmt.Errorf("projection: refusing to apply seq %d to %q over its durable progress %d — a lower seq is not yet visible in the log; advancing past it would skip an event", e.Seq, p.Name(), m.Seq)
			}
		}
		behind = append(behind, p)
	}
	if len(behind) == 0 {
		// Nothing of ours is behind this event; resync the in-memory head.
		r.setApplied(e.Seq)
		return nil
	}
	if err := applyTo(ctx, e, tx, behind); err != nil {
		return err
	}
	// prog may be the remembered document itself, and is about to change: it is
	// remembered again only once the store has what it changed to.
	r.written = nil
	for _, p := range behind {
		prog.Projectors[p.Name()] = mark{Seq: e.Seq, Build: r.build}
	}
	doc, err := json.Marshal(prog)
	if err != nil {
		return fmt.Errorf("projection: encode progress: %w", err)
	}
	if err := tx.Put(ctx, progressCollection, progressKey, doc); err != nil {
		return fmt.Errorf("projection: write progress: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("projection: commit seq %d: %w", e.Seq, err)
	}
	committed = true
	r.written, r.decoded = doc, prog
	r.setApplied(e.Seq)
	return nil
}

// gapIsPermanent reports whether the log truly holds nothing between a projector's
// durable progress and next, so advancing over the gap skips no event. It asks the
// log rather than reasoning from the seq alone: if anything between them exists,
// the poller still owes us those events and this must not move.
func (r *Runtime) gapIsPermanent(ctx context.Context, durable, next uint64) (bool, error) {
	evs, err := r.log.Read(ctx, durable+1)
	if err != nil {
		return false, fmt.Errorf("projection: read log to size the gap below seq %d: %w", next, err)
	}
	// Read returns the log in seq order, so the first event it hands back is the
	// lowest one above the progress. If that is still below next, the gap is not a
	// gap: those events exist and are owed.
	if len(evs) > 0 && evs[0].Seq < next {
		return false, nil
	}
	return true, nil
}

// readProgressLocked reads the progress document inside the current tx under an
// exclusive lock (GetForUpdate), so concurrent writers serialize on it — the
// store.Tx contract guarantees the lock on every backend. found is false when the
// document is not there at all.
func (r *Runtime) readProgressLocked(ctx context.Context, tx store.Tx) (prog progress, found bool, err error) {
	raw, ok, err := tx.GetForUpdate(ctx, progressCollection, progressKey)
	if err != nil {
		return progress{}, false, err
	}
	if ok && r.written != nil && bytes.Equal(raw, r.written) {
		return r.decoded, true, nil
	}
	if ok {
		if err := json.Unmarshal(raw, &prog); err != nil {
			return progress{}, false, fmt.Errorf("decode progress: %w", err)
		}
	}
	if prog.Projectors == nil {
		prog.Projectors = map[string]mark{}
	}
	return prog, ok, nil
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
	// Reset each projector's collections first so a rebuild into a non-empty
	// store (a durable store, or a repeated rebuild) is idempotent.
	for _, p := range r.projectors {
		for c := range p.collections {
			if err := r.store.Reset(ctx, c); err != nil {
				return 0, fmt.Errorf("projection: reset %s: %w", c, err)
			}
		}
	}
	events, err := r.log.Read(ctx, 0)
	if err != nil {
		return 0, fmt.Errorf("projection: read log: %w", err)
	}
	applied := 0
	for _, e := range events {
		if upTo != 0 && e.Seq > upTo {
			break
		}
		if err := applyTo(ctx, e, r.store, r.projectors); err != nil {
			return applied, fmt.Errorf("projection: rebuild at seq %d: %w", e.Seq, err)
		}
		applied++
	}
	return applied, nil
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

// scoped is the store a projector is handed: the store itself, refusing any
// collection the projector did not list.
type scoped struct {
	store.Store
	projector   string
	collections map[string]bool
	disposes    map[string]bool
}

func (s scoped) own(collection string) error {
	if s.collections[collection] {
		return nil
	}
	return fmt.Errorf("projection: %q touched collection %q, which it does not list; a projector reads and writes only its own collections, or it cannot be rebuilt alone", s.projector, collection)
}

func (s scoped) Put(ctx context.Context, collection, key string, doc json.RawMessage) error {
	if err := s.own(collection); err != nil {
		return err
	}
	return s.Store.Put(ctx, collection, key, doc)
}

func (s scoped) Get(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	if err := s.own(collection); err != nil {
		return nil, false, err
	}
	return s.Store.Get(ctx, collection, key)
}

func (s scoped) List(ctx context.Context, collection, keyPrefix string) ([]store.Record, error) {
	if err := s.own(collection); err != nil {
		return nil, err
	}
	return s.Store.List(ctx, collection, keyPrefix)
}

func (s scoped) Delete(ctx context.Context, collection, key string) error {
	if !s.disposes[collection] {
		if err := s.own(collection); err != nil {
			return err
		}
	}
	return s.Store.Delete(ctx, collection, key)
}

func (s scoped) Reset(ctx context.Context, collection string) error {
	if err := s.own(collection); err != nil {
		return err
	}
	return s.Store.Reset(ctx, collection)
}

// Close is not a projector's to call: the store outlives every event.
func (s scoped) Close() error {
	return fmt.Errorf("projection: %q closed the store it was handed", s.projector)
}

func (r *Runtime) setErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
	metrics.IncProjectionErrors()
}

func (r *Runtime) setReplaced(replaced *Replaced) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replaced = replaced
}

// Err returns the first live-apply error, if any.
func (r *Runtime) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// Replaced returns why this process has stopped projecting, when another build
// has taken over the read models it was keeping; nil while it still keeps them. It
// is kept apart from Err because the remedy differs: a failed consumer is restarted,
// a replaced process is removed.
func (r *Runtime) Replaced() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.replaced == nil {
		return nil
	}
	return r.replaced
}

// Applied returns the highest event Seq applied to the store this run. Tests use
// it to wait for read-after-write consistency; live reads are eventually
// consistent by design (bounded by bus/poll lag).
func (r *Runtime) Applied() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.applied
}
