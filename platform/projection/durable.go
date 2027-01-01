// SPDX-License-Identifier: AGPL-3.0-or-later

package projection

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/e6qu/intraktible/platform/eventlog"
	"github.com/e6qu/intraktible/platform/store"
)

// A durable store keeps, for each build that has run on it, one record: the last
// event each of the build's projectors applied, and when a process of the build
// last showed it was alive. The record is owned by no projector, so a rebuild never
// resets it. Every writer of a build locks the build's record for the whole of an
// event, which is what makes that build's projections single-writer: across
// replicas, and across processes that run different projectors. Builds do not lock
// each other's records, so one never waits for another.
const (
	progressCollection = "_projection"
	// recordPrefix begins the key of a build's record.
	recordPrefix = "build/"
	// collectionsPrefix begins the key of the list of collections a build has
	// written. It is kept apart from the record, which is rewritten for every event.
	collectionsPrefix = "collections/"
)

// record is one build's place in the log.
type record struct {
	// Projectors is the last event each projector applied.
	Projectors map[string]uint64 `json:"projectors"`
	// Beat is when a process of the build last marked it alive, by that process's
	// clock.
	Beat time.Time `json:"beat"`
	// Retiring is set by a process of another build that has begun deleting these
	// read models. Nothing in them can be trusted from then on.
	Retiring bool `json:"retiring,omitempty"`
}

// retired is the failure of a process whose read models were deleted while it ran.
// They are deleted only once the build has shown no sign of life for the whole of
// another build's retention window, so this process was stopped for that long, or
// cut off from the store, and what it would serve no longer exists. Restarting it
// rebuilds them.
func (r *Runtime) retired() error {
	return fmt.Errorf("projection: the read models of build %s were retired while this process ran: another build saw no sign of life from it for as long as it keeps read models nobody runs; restart this process to rebuild them", r.build)
}

// lockRecord reads this build's record inside tx under an exclusive lock, so that
// concurrent writers of the build serialize on it — the store.Tx contract
// guarantees the lock on every backend. found is false when there is no record.
func (r *Runtime) lockRecord(ctx context.Context, tx store.Tx) (rec record, found bool, err error) {
	raw, ok, err := tx.GetForUpdate(ctx, progressCollection, r.recordKey)
	if err != nil || !ok {
		return record{}, false, err
	}
	if r.written != nil && bytes.Equal(raw, r.written) {
		return r.decoded, true, nil
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return record{}, false, fmt.Errorf("decode the record of build %s: %w", r.build, err)
	}
	if rec.Projectors == nil {
		rec.Projectors = map[string]uint64{}
	}
	return rec, true, nil
}

// writeRecord puts this build's record and, once the transaction has committed,
// remembers it as written. rec may be the remembered record itself, changed, so it
// is forgotten until the store has what it changed to.
func (r *Runtime) writeRecord(ctx context.Context, tx store.Tx, rec record) error {
	r.written = nil
	doc, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("projection: encode the record of build %s: %w", r.build, err)
	}
	if err := tx.Put(ctx, progressCollection, r.recordKey, doc); err != nil {
		return fmt.Errorf("projection: write the record of build %s: %w", r.build, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("projection: commit the record of build %s: %w", r.build, err)
	}
	r.written, r.decoded = doc, rec
	return nil
}

// alive stamps rec with a sign of life when the one it carries has aged.
func (r *Runtime) alive(rec *record) {
	if now := r.now().UTC(); now.Sub(rec.Beat) >= r.pace/2 {
		rec.Beat = now
	}
}

// bootstrapDurable brings this build's read models up to the head of the log.
//
// Each projector is taken on its own line of the build's record. One the build has
// kept resumes from where it stopped. One it has no line for — a new store, a new
// build, a projector this process is the first of its build to run — is built from
// the first event. The log is read a page at a time and each page is applied in a
// transaction of its own that also records how far it got, so the memory and the
// lock a rebuild takes do not grow with the history, and a process stopped partway
// resumes at the page it had reached. Replicas of one build starting together take
// turns at the pages and none applies an event twice.
func (r *Runtime) bootstrapDurable(ctx context.Context) error {
	if err := r.enlist(ctx); err != nil {
		return err
	}
	reported := time.Now()
	for {
		head := r.log.Head()
		applied, caughtUp, err := r.catchUp(ctx, head)
		if err != nil {
			return err
		}
		if caughtUp {
			r.setApplied(applied)
			return nil
		}
		if time.Since(reported) >= 10*time.Second {
			reported = time.Now()
			slog.Info("projection: rebuilding read models from the log", "applied", applied, "events", head, "build", r.build)
		}
	}
}

// enlist makes this process one of its build's: it creates the build's record if
// there is none, gives each projector the record does not know a line at the start
// of the log and empty collections, and lists the collections the build now keeps.
func (r *Runtime) enlist(ctx context.Context) (err error) {
	// The record is about to be changed in place; it is remembered again once the
	// store has what it changed to.
	r.written = nil
	tx, err := r.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("projection: begin enlisting build %s: %w", r.build, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	// Create the record if absent so the lock below has a row to hold and concurrent
	// starts serialize on it (Postgres); a no-op on an existing row.
	empty, err := json.Marshal(record{Projectors: map[string]uint64{}})
	if err != nil {
		return fmt.Errorf("projection: encode the record of build %s: %w", r.build, err)
	}
	if err := tx.PutIfAbsent(ctx, progressCollection, r.recordKey, empty); err != nil {
		return fmt.Errorf("projection: create the record of build %s: %w", r.build, err)
	}
	rec, _, err := r.lockRecord(ctx, tx)
	if err != nil {
		return fmt.Errorf("projection: lock the record of build %s: %w", r.build, err)
	}
	kept, _, err := store.GetDoc[[]string](ctx, tx, progressCollection, collectionsPrefix+r.build)
	if err != nil {
		return fmt.Errorf("projection: read the collections of build %s: %w", r.build, err)
	}
	if rec.Retiring {
		// Another build had begun deleting these read models. Whatever is left of
		// them is partial; finish the job and build them again.
		for _, c := range kept {
			if err := tx.Reset(ctx, c); err != nil {
				return fmt.Errorf("projection: reset %s: %w", c, err)
			}
		}
		rec.Projectors = map[string]uint64{}
		rec.Retiring = false
	}
	rebuilt := 0
	for _, p := range r.projectors {
		if _, has := rec.Projectors[p.Name()]; has {
			continue
		}
		for c := range p.collections {
			if err := tx.Reset(ctx, r.names[c]); err != nil {
				return fmt.Errorf("projection: reset %s: %w", r.names[c], err)
			}
		}
		rec.Projectors[p.Name()] = 0
		rebuilt++
	}
	listed := len(kept)
	for _, p := range r.projectors {
		for c := range p.collections {
			if !slices.Contains(kept, r.names[c]) {
				kept = append(kept, r.names[c])
			}
		}
	}
	if len(kept) != listed {
		slices.Sort(kept)
		if err := store.PutDoc(ctx, tx, progressCollection, collectionsPrefix+r.build, kept); err != nil {
			return fmt.Errorf("projection: list the collections of build %s: %w", r.build, err)
		}
	}
	r.alive(&rec)
	if err := r.writeRecord(ctx, tx, rec); err != nil {
		return err
	}
	committed = true
	if rebuilt > 0 {
		slog.Info("projection: building read models from the log",
			"projectors", rebuilt, "of", len(r.projectors), "events", r.log.Head(), "build", r.build)
	}
	return nil
}

// catchUp applies one page of the log to the projectors that are behind it, and
// reports how far the slowest of this process's projectors has got. It is caught
// up when none of them is behind head.
func (r *Runtime) catchUp(ctx context.Context, head uint64) (applied uint64, caughtUp bool, err error) {
	tx, err := r.tx.Begin(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("projection: begin catching up: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	rec, found, err := r.lockRecord(ctx, tx)
	if err != nil {
		return 0, false, fmt.Errorf("projection: lock the record of build %s: %w", r.build, err)
	}
	if !found || rec.Retiring {
		return 0, false, r.retired()
	}
	marks := make([]uint64, len(r.projectors))
	lowest := uint64(0)
	for i, p := range r.projectors {
		mark, has := rec.Projectors[p.Name()]
		if !has {
			return 0, false, r.retired()
		}
		marks[i] = mark
		if i == 0 || mark < lowest {
			lowest = mark
		}
	}
	if lowest >= head {
		return lowest, true, nil
	}
	page, err := r.log.ReadPage(ctx, lowest+1, eventlog.PageSize)
	if err != nil {
		return 0, false, fmt.Errorf("projection: read log from seq %d: %w", lowest+1, err)
	}
	st := r.through(tx)
	behind := make([]owned, 0, len(r.projectors))
	reached := head
	for _, e := range page {
		behind = behind[:0]
		for i, p := range r.projectors {
			if marks[i] < e.Seq {
				behind = append(behind, p)
			}
		}
		if err := applyTo(ctx, e, st, behind); err != nil {
			return 0, false, fmt.Errorf("projection: catching up at seq %d: %w", e.Seq, err)
		}
		reached = e.Seq
	}
	// An empty page under a head that says otherwise is the end of a log whose last
	// sequence numbers were handed out and never used; there is nothing below head
	// left to apply, and the projectors are moved up to it.
	lowest = reached
	for i, p := range r.projectors {
		if marks[i] < reached {
			marks[i] = reached
			rec.Projectors[p.Name()] = reached
		}
		if marks[i] < lowest {
			lowest = marks[i]
		}
	}
	r.alive(&rec)
	if err := r.writeRecord(ctx, tx, rec); err != nil {
		return 0, false, err
	}
	committed = true
	return lowest, false, nil
}

// applyDurable applies the next event to this build's read models.
//
// The build's record — read under a lock inside the transaction — is authority, not
// this process's in-memory head. This makes the apply single-writer for every
// projector of the build: when N runtimes of it share one store, they serialize on
// the record (SELECT … FOR UPDATE on Postgres; SQLite takes the database's write
// lock when the transaction begins), so each event's non-idempotent projectors run
// exactly once between them instead of once per process. Runtimes with different
// projectors serialize on it too, and each advances only its own.
func (r *Runtime) applyDurable(ctx context.Context, e eventlog.Envelope) error {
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
	rec, found, err := r.lockRecord(ctx, tx)
	if err != nil {
		return fmt.Errorf("projection: lock the record of build %s: %w", r.build, err)
	}
	if !found || rec.Retiring {
		return r.retired()
	}
	behind := make([]owned, 0, len(r.projectors))
	settledBelow := map[uint64]bool{}
	for _, p := range r.projectors {
		mark, has := rec.Projectors[p.Name()]
		if !has {
			return r.retired()
		}
		switch {
		case e.Seq <= mark:
			// Another process already applied this event to this projector (its
			// progress advanced past it under the lock).
			continue
		case e.Seq != mark+1:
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
			settled, asked := settledBelow[mark]
			if !asked {
				settled, err = r.gapIsPermanent(ctx, mark, e.Seq)
				if err != nil {
					return err
				}
				settledBelow[mark] = settled
			}
			if !settled {
				return fmt.Errorf("projection: refusing to apply seq %d to %q over its durable progress %d — a lower seq is not yet visible in the log; advancing past it would skip an event", e.Seq, p.Name(), mark)
			}
		}
		behind = append(behind, p)
	}
	if len(behind) == 0 {
		// Nothing of ours is behind this event; resync the in-memory head.
		r.setApplied(e.Seq)
		return nil
	}
	if err := applyTo(ctx, e, r.through(tx), behind); err != nil {
		return err
	}
	// rec may be the remembered record itself, and is about to change.
	r.written = nil
	for _, p := range behind {
		rec.Projectors[p.Name()] = e.Seq
	}
	if err := r.writeRecord(ctx, tx, rec); err != nil {
		return err
	}
	committed = true
	r.setApplied(e.Seq)
	return nil
}

// markAlive stamps this build's record with a sign of life, so that no process of
// another build takes its read models for abandoned.
func (r *Runtime) markAlive(ctx context.Context) error {
	tx, err := r.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("projection: begin marking build %s alive: %w", r.build, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	rec, found, err := r.lockRecord(ctx, tx)
	if err != nil {
		return fmt.Errorf("projection: lock the record of build %s: %w", r.build, err)
	}
	if !found || rec.Retiring {
		return r.retired()
	}
	beat := rec.Beat
	r.alive(&rec)
	if rec.Beat.Equal(beat) {
		// A replica of this build marked it a moment ago.
		return nil
	}
	if err := r.writeRecord(ctx, tx, rec); err != nil {
		return err
	}
	committed = true
	return nil
}
