// SPDX-License-Identifier: AGPL-3.0-or-later

package projection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/intraktible/platform/store"
)

// Read models no process runs are deleted, or every release would leave a copy of
// them behind. A build's read models are retired when both of these hold:
//
//   - its record was the same at two looks, a pace apart from each other by more
//     than any live process lets pass without marking it, so no process of the
//     build is running; and
//   - its last sign of life is older than the retention window, so a rollback to
//     it has had that long to happen.
//
// The first does not depend on any clock agreeing with any other: a live build is
// never retired because a machine's clock is wrong. The second is what the operator
// sets, and it is read against this process's clock.

// errRevived stops a retirement whose build has come back: a process of it
// started, took its record over, and is building its read models again.
var errRevived = errors.New("projection: the build being retired has started again")

// keepHouse looks, at twice the pace at which a live build marks itself, for read
// models to retire. A failure stops it and is surfaced through Err: it reads and
// writes the store the read models are in, so a store that fails it is failing them.
func (r *Runtime) keepHouse(ctx context.Context) {
	ticker := time.NewTicker(2 * r.pace)
	defer ticker.Stop()
	seen := map[string][]byte{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.sweep(ctx, seen); err != nil {
				if ctx.Err() != nil {
					return
				}
				r.setErr(err)
				slog.Error("projection: retiring unused read models failed", "build", r.build, "err", err)
				return
			}
		}
	}
}

// sweep takes one look at every other build's record, and at what earlier
// releases left, and retires what has been abandoned. seen is each record as the
// last look found it.
func (r *Runtime) sweep(ctx context.Context, seen map[string][]byte) error {
	records, err := r.store.List(ctx, progressCollection, recordPrefix)
	if err != nil {
		return fmt.Errorf("projection: list the builds on this store: %w", err)
	}
	listed := map[string]bool{}
	for _, found := range records {
		build := strings.TrimPrefix(found.Key, recordPrefix)
		if build == r.build {
			continue
		}
		listed[build] = true
		var other record
		if err := json.Unmarshal(found.Doc, &other); err != nil {
			// A record this build cannot read was written by a release it does not
			// know, which may keep its read models in ways this one would not find.
			// They are that release's to retire, or a later one's.
			continue
		}
		if !other.Retiring {
			last, looked := seen[build]
			seen[build] = found.Doc
			if !looked || !bytes.Equal(last, found.Doc) || r.now().Sub(other.Beat) < r.retention {
				continue
			}
			if err := r.condemn(ctx, build, found.Doc); err != nil {
				if errors.Is(err, errRevived) {
					continue
				}
				return err
			}
		}
		if err := r.retire(ctx, build); err != nil && !errors.Is(err, errRevived) {
			return err
		}
		delete(seen, build)
	}
	for build := range seen {
		if !listed[build] {
			delete(seen, build)
		}
	}
	return r.sweepEarlier(ctx)
}

// lockOther reads another build's record under its lock.
func lockOther(ctx context.Context, tx store.Tx, build string) (raw []byte, rec record, found bool, err error) {
	raw, found, err = tx.GetForUpdate(ctx, progressCollection, recordPrefix+build)
	if err != nil || !found {
		return nil, record{}, false, err
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, record{}, false, fmt.Errorf("decode the record of build %s: %w", build, err)
	}
	return raw, rec, true, nil
}

// inTx runs fn in a transaction of its own, committed when fn returns no error.
func (r *Runtime) inTx(ctx context.Context, fn func(tx store.Tx) error) error {
	tx, err := r.tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// condemn marks a build's record as retiring, if it is still as the last look found
// it. From then on a process of that build that is running after all fails at its
// next event, and one that starts takes the record back and rebuilds.
func (r *Runtime) condemn(ctx context.Context, build string, asSeen []byte) error {
	err := r.inTx(ctx, func(tx store.Tx) error {
		raw, rec, found, err := lockOther(ctx, tx, build)
		if err != nil {
			return err
		}
		if !found || !bytes.Equal(raw, asSeen) {
			return errRevived
		}
		rec.Retiring = true
		return store.PutDoc(ctx, tx, progressCollection, recordPrefix+build, rec)
	})
	if err != nil && !errors.Is(err, errRevived) {
		return fmt.Errorf("projection: mark the read models of build %s as retiring: %w", build, err)
	}
	return err
}

// retire deletes the read models of a build whose record says it is retiring, one
// collection to a transaction so that no transaction grows with what the build
// kept, and then the record. Each step holds the build's lock and looks at the
// record again: a process of the build that has started since owns it, and the
// retirement stops. It can be stopped anywhere and begun again.
func (r *Runtime) retire(ctx context.Context, build string) error {
	stillRetiring := func(tx store.Tx) error {
		_, rec, found, err := lockOther(ctx, tx, build)
		if err != nil {
			return err
		}
		if !found || !rec.Retiring {
			return errRevived
		}
		return nil
	}
	kept, _, err := store.GetDoc[[]string](ctx, r.store, progressCollection, collectionsPrefix+build)
	if err != nil {
		return fmt.Errorf("projection: read the collections of build %s: %w", build, err)
	}
	for _, c := range kept {
		err := r.inTx(ctx, func(tx store.Tx) error {
			if err := stillRetiring(tx); err != nil {
				return err
			}
			return tx.Reset(ctx, c)
		})
		if err != nil {
			return fmt.Errorf("projection: retire %s: %w", c, err)
		}
	}
	err = r.inTx(ctx, func(tx store.Tx) error {
		if err := stillRetiring(tx); err != nil {
			return err
		}
		if err := tx.Delete(ctx, progressCollection, collectionsPrefix+build); err != nil {
			return err
		}
		return tx.Delete(ctx, progressCollection, recordPrefix+build)
	})
	if err != nil {
		return fmt.Errorf("projection: remove the record of build %s: %w", build, err)
	}
	slog.Info("projection: retired the read models of a build no process runs",
		"build", build, "collections", len(kept), "by", r.build)
	return nil
}

// Releases before builds kept their own read models kept one set, in collections
// with bare names, under one of two progress documents. Those read models are left
// alone while such a release may still be running, so that its replicas go on
// serving through the rollout that replaces them.
const (
	// earlierProgressKey is the progress kept for each projector, with the build
	// that wrote it.
	earlierProgressKey = "progress"
	// earlierCheckpointKey is the single sequence number the releases before that
	// kept for every projector at once.
	earlierCheckpointKey = "applied_head"
	// earlierSeenKey is where this release notes when it first saw the earlier
	// progress as it now stands.
	earlierSeenKey = "earlier_seen"
)

// retiredProgress replaces the progress of the release that kept it for each
// projector. That release finds none of its projectors in it, so a running process
// stops projecting and reports that it is not ready, and one that starts rebuilds
// its own read models and takes the document back.
type retiredProgress struct {
	Projectors map[string]json.RawMessage `json:"projectors"`
	Retired    string                     `json:"retired"`
	// Clearing is set while the bare-named collections are still being deleted.
	Clearing bool `json:"clearing,omitempty"`
}

// retiredCheckpoint replaces the single checkpoint. Such a release decodes "seq" as
// a number, so it fails at its next event or its next start instead of applying
// events with the logic it carries.
type retiredCheckpoint struct {
	Seq     string `json:"seq"`
	Retired string `json:"retired"`
}

// earlierSeen is the earlier progress as this release found it, and since when.
type earlierSeen struct {
	Digest string    `json:"digest"`
	Since  time.Time `json:"since"`
}

const retiredNote = "each build keeps its own read models, under " + progressCollection + "/" + recordPrefix + "<build>; a release that reads this document must not write to this store"

// sweepEarlier retires the read models of earlier releases once their progress has
// stood still for the retention window. Those releases mark nothing alive, so
// standing still is all there is to go by: a replica of one that sees no event for
// that long while a newer release runs beside it stops projecting at its next
// event, and says so.
func (r *Runtime) sweepEarlier(ctx context.Context) error {
	progress, checkpoint, err := r.earlier(ctx, r.store)
	if err != nil {
		return err
	}
	switch {
	case progress.clearing:
		return r.clearEarlier(ctx)
	case !progress.live && !checkpoint.live:
		return nil
	}
	digest := digestOf(progress.doc, checkpoint.doc)
	seen, found, err := store.GetDoc[earlierSeen](ctx, r.store, progressCollection, earlierSeenKey)
	if err != nil {
		return fmt.Errorf("projection: read when the earlier release was last seen to move: %w", err)
	}
	if !found || seen.Digest != digest {
		return store.PutDoc(ctx, r.store, progressCollection, earlierSeenKey, earlierSeen{Digest: digest, Since: r.now().UTC()})
	}
	if r.now().Sub(seen.Since) < r.retention {
		return nil
	}
	err = r.inTx(ctx, func(tx store.Tx) error {
		// Both documents are locked, each being what one of the earlier releases
		// locks for every event, and read again: a process that has moved since is
		// alive.
		progress, checkpoint, err := r.earlier(ctx, tx)
		if err != nil {
			return err
		}
		if digestOf(progress.doc, checkpoint.doc) != digest {
			return errRevived
		}
		if err := store.PutDoc(ctx, tx, progressCollection, earlierProgressKey, retiredProgress{
			Projectors: map[string]json.RawMessage{}, Retired: retiredNote, Clearing: true,
		}); err != nil {
			return err
		}
		return store.PutDoc(ctx, tx, progressCollection, earlierCheckpointKey, retiredCheckpoint{Seq: "retired", Retired: retiredNote})
	})
	if errors.Is(err, errRevived) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("projection: retire the progress of the earlier release: %w", err)
	}
	return r.clearEarlier(ctx)
}

// earlierDoc is one of the earlier releases' progress documents as found.
type earlierDoc struct {
	doc      []byte
	live     bool // present, and not replaced by this release
	clearing bool
}

// getter is the read both a store and a transaction answer; in a transaction it
// takes the lock the earlier releases take.
type getter interface {
	Get(ctx context.Context, collection, key string) (json.RawMessage, bool, error)
}

func (r *Runtime) earlier(ctx context.Context, from getter) (progress, checkpoint earlierDoc, err error) {
	read := from.Get
	if tx, locking := from.(store.Tx); locking {
		read = tx.GetForUpdate
	}
	for _, d := range []struct {
		key string
		doc *earlierDoc
	}{{earlierProgressKey, &progress}, {earlierCheckpointKey, &checkpoint}} {
		raw, found, err := read(ctx, progressCollection, d.key)
		if err != nil {
			return earlierDoc{}, earlierDoc{}, fmt.Errorf("projection: read the earlier release's %s: %w", d.key, err)
		}
		if !found {
			continue
		}
		var marker struct {
			Retired  string `json:"retired"`
			Clearing bool   `json:"clearing"`
		}
		if err := json.Unmarshal(raw, &marker); err != nil {
			return earlierDoc{}, earlierDoc{}, fmt.Errorf("projection: decode the earlier release's %s: %w", d.key, err)
		}
		*d.doc = earlierDoc{doc: raw, live: marker.Retired == "", clearing: marker.Retired != "" && marker.Clearing}
	}
	return progress, checkpoint, nil
}

func digestOf(progress, checkpoint []byte) string {
	h := sha256.New()
	h.Write(progress)
	h.Write([]byte{0})
	h.Write(checkpoint)
	return hex.EncodeToString(h.Sum(nil))
}

// clearEarlier deletes the bare-named collections of every read model this program
// knows, one to a transaction, each under the lock the release that wrote them
// takes and only while its progress is still the one this release replaced it with:
// a process of that release that has started since has rebuilt them and owns them
// again.
func (r *Runtime) clearEarlier(ctx context.Context) error {
	stillClearing := func(tx store.Tx) error {
		progress, _, err := r.earlier(ctx, tx)
		if err != nil {
			return err
		}
		if !progress.clearing {
			return errRevived
		}
		return nil
	}
	bare := make([]string, 0, len(r.names))
	for c := range r.names {
		bare = append(bare, c)
	}
	slices.Sort(bare)
	for _, c := range bare {
		err := r.inTx(ctx, func(tx store.Tx) error {
			if err := stillClearing(tx); err != nil {
				return err
			}
			return tx.Reset(ctx, c)
		})
		if errors.Is(err, errRevived) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("projection: clear the earlier release's %s: %w", c, err)
		}
	}
	err := r.inTx(ctx, func(tx store.Tx) error {
		if err := stillClearing(tx); err != nil {
			return err
		}
		if err := tx.Delete(ctx, progressCollection, earlierSeenKey); err != nil {
			return err
		}
		return store.PutDoc(ctx, tx, progressCollection, earlierProgressKey, retiredProgress{
			Projectors: map[string]json.RawMessage{}, Retired: retiredNote,
		})
	})
	if errors.Is(err, errRevived) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("projection: finish clearing the earlier release's read models: %w", err)
	}
	slog.Info("projection: retired the read models an earlier release kept", "collections", len(bare), "by", r.build)
	return nil
}
