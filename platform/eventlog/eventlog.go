// SPDX-License-Identifier: AGPL-3.0-or-later

// Package eventlog defines the append-only event log that is the system's
// backbone. Events are immutable; current state is a projection
// rebuilt from the log, enabling perfect replay and log-based rollback.
package eventlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/e6qu/intraktible/platform/identity"
)

// Envelope is the immutable, ordered record stored in the log. Streams are
// partitioned per (Org, Workspace) so replay/rollback is per-tenant.
type Envelope struct {
	ID        string          `json:"id"`
	Org       string          `json:"org"`
	Workspace string          `json:"workspace"`
	Stream    string          `json:"stream"`
	Type      string          `json:"type"`
	Time      time.Time       `json:"time"`
	Actor     string          `json:"actor"`
	Seq       uint64          `json:"seq"`
	Payload   json.RawMessage `json:"payload"`
	// Unique, when non-empty, is a tenant-global claim key the Append enforces as
	// unique across the whole log: a second Append carrying the same Unique fails
	// with ErrConflict. It is the optimistic-concurrency primitive that makes a
	// fold-then-append (e.g. "the next flow version is N", "this slug is free")
	// safe across PROCESSES, not just within one Handler's mutex — the loser of a
	// race is rejected and retries. Empty = no constraint (the common case).
	Unique string `json:"unique,omitempty"`
}

// ErrClosed is returned by a closed log.
var ErrClosed = errors.New("eventlog: closed")

// ErrConflict is returned by Append when the envelope's Unique key is already
// claimed — the caller lost an optimistic-concurrency race and should re-fold and
// retry (or report the duplicate, e.g. a taken slug).
var ErrConflict = errors.New("eventlog: unique key conflict")

// stampForAppend validates and stamps an envelope for the single-process log
// backends (WAL, memory): tenancy must be set, a Unique key already claimed in
// this process is ErrConflict, a missing ID is generated, and nextSeq is
// assigned. The claimed map is NOT updated here — the caller records the claim
// only once the append has succeeded.
func stampForAppend(e Envelope, claimed map[string]bool, nextSeq uint64) (Envelope, error) {
	if e.Org == "" || e.Workspace == "" {
		return Envelope{}, fmt.Errorf("eventlog: event %q missing org/workspace", e.Type)
	}
	if e.Unique != "" && claimed[e.Unique] {
		return Envelope{}, ErrConflict
	}
	if e.ID == "" {
		e.ID = newID()
	}
	e.Seq = nextSeq
	return e, nil
}

// nullableKey maps an empty claim key to SQL NULL so it is excluded from the
// partial unique index (an empty string would otherwise collide with every other
// unconstrained append). A non-empty key is stored verbatim.
func nullableKey(k string) any {
	if k == "" {
		return nil
	}
	return k
}

// Log is the append-only, ordered, replayable event store + in-process bus.
// Implementations must be safe for concurrent use.
// DefaultPollInterval is how often polling log implementations (sqlite) check
// for events appended by other processes (and themselves) to deliver to
// in-process subscribers.
const DefaultPollInterval = 200 * time.Millisecond

type Log interface {
	// Append assigns a monotonic Seq, persists the event durably, then
	// publishes it to subscribers. The stored envelope (with Seq) is returned.
	Append(ctx context.Context, e Envelope) (Envelope, error)
	// Read returns all events with Seq >= fromSeq in order (fromSeq 0 = all).
	Read(ctx context.Context, fromSeq uint64) ([]Envelope, error)
	// ReadPage returns at most limit events with Seq >= fromSeq, in order (fromSeq 0
	// = from the first). It is how anything that walks the log does so without
	// holding the whole of it: the caller asks again from the last Seq it was given
	// plus one, and an empty page means it has reached the head. limit must be
	// positive.
	ReadPage(ctx context.Context, fromSeq uint64, limit int) ([]Envelope, error)
	// Subscribe returns a channel of events appended after subscription, plus
	// a cancel func. Used by the in-process projection runtime (the monolith).
	Subscribe() (<-chan Envelope, func())
	// ReadTenantStream returns one tenant's events on one stream with Seq >= fromSeq,
	// in order — the read the flow/model maker-checker folds use so they scan a handful
	// of flow/model events instead of the entire, decision-dominated log. The durable
	// SQL logs answer it with an indexed query; the index-less logs (memory, WAL, NATS)
	// scan and filter (filterTenantStream). It is part of the contract — not an
	// optional capability the caller feels for — so every backend supplies it.
	ReadTenantStream(ctx context.Context, org, workspace, stream string, fromSeq uint64) ([]Envelope, error)
	// ReadStream returns one stream's events across every tenant with Seq >= fromSeq,
	// in order. It is ReadTenantStream's cross-tenant sibling, for a sweep that must
	// consider all tenants at once — decision recovery cannot know in advance which
	// tenant holds an interrupted decision, so it could not use ReadTenantStream.
	//
	// Lacking this, that sweep called Read(ctx, 0) and threw away the streams it did
	// not want. The waste was not marginal. The log is dominated by one high-volume
	// stream, so on a live deployment recovery read and DECRYPTED all 345,970 events
	// once per second to look for events on a stream that held zero of them: two CPU
	// cores burned permanently to do nothing, growing worse with every append.
	//
	// The durable SQL logs answer this with an indexed WHERE; the index-less logs
	// (memory, WAL, NATS) scan and filter. Part of the contract, not an optional
	// capability a caller has to feel for, so every backend supplies it.
	ReadStream(ctx context.Context, stream string, fromSeq uint64) ([]Envelope, error)
	// Head returns the highest assigned Seq (0 when empty).
	Head() uint64
	Close() error
}

// PageSize is how many events a walk of the log holds at once.
const PageSize = 1000

// Each calls fn with every event with Seq >= fromSeq, in order, reading the log a
// page at a time so that a long history is never held whole. It stops at the first
// error, and at the head of the log as it stood when the last page was read.
func Each(ctx context.Context, log Log, fromSeq uint64, fn func(Envelope) error) error {
	for {
		page, err := log.ReadPage(ctx, fromSeq, PageSize)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, e := range page {
			if err := fn(e); err != nil {
				return err
			}
		}
		fromSeq = page[len(page)-1].Seq + 1
	}
}

// pageLimit refuses a page that could not end: a limit of zero or less.
func pageLimit(limit int) error {
	if limit <= 0 {
		return fmt.Errorf("eventlog: a page of %d events was asked for; the limit must be positive", limit)
	}
	return nil
}

// filterTenantStream returns the events matching one tenant + stream, in order — the
// scan implementation of ReadTenantStream for the index-less backends (memory, WAL,
// NATS). The durable SQL logs override it with an indexed WHERE.
func filterTenantStream(evs []Envelope, org, workspace, stream string) []Envelope {
	out := make([]Envelope, 0, len(evs))
	for _, e := range evs {
		if e.Org == org && e.Workspace == workspace && e.Stream == stream {
			out = append(out, e)
		}
	}
	return out
}

// filterStream returns one stream's events across every tenant, in order — the
// scan implementation of ReadStream for the index-less backends. Sized empty
// rather than len(evs): the callers select a small stream out of a large log, so
// pre-allocating the whole input is the very waste this exists to avoid.
func filterStream(evs []Envelope, stream string) []Envelope {
	var out []Envelope
	for _, e := range evs {
		if e.Stream == stream {
			out = append(out, e)
		}
	}
	return out
}

// AppendJSON marshals payload and appends it as a typed event for the given
// tenant + stream — the shared write-side spine that command handlers wrap with
// their stream constant and clock.
func AppendJSON(ctx context.Context, log Log, org, workspace, actor, stream, typ string, at time.Time, payload any) (Envelope, error) {
	return AppendJSONUnique(ctx, log, org, workspace, actor, stream, typ, at, payload, "")
}

// AppendJSONUnique is AppendJSON with a tenant-global optimistic-concurrency
// claim. Keeping envelope construction here prevents command modules from
// growing subtly different copies of the event-store write contract.
func AppendJSONUnique(
	ctx context.Context,
	log Log,
	org, workspace, actor, stream, typ string,
	at time.Time,
	payload any,
	unique string,
) (Envelope, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, fmt.Errorf("eventlog: marshal %s: %w", typ, err)
	}
	return log.Append(ctx, Envelope{
		Org: org, Workspace: workspace, Actor: actor,
		Stream: stream, Type: typ, Time: at, Payload: b, Unique: unique,
	})
}

// AppendClaim appends a typed event for an identity, prefixing the
// optimistic-concurrency claim with the tenant so it is tenant-global. An empty
// claim appends without a uniqueness fence. This is the shared write shape the
// command modules' appendUnique helpers previously duplicated.
func AppendClaim(
	ctx context.Context,
	log Log,
	id identity.Identity,
	stream, typ string,
	at time.Time,
	payload any,
	claim string,
) (Envelope, error) {
	if claim == "" {
		return AppendJSON(ctx, log, id.Org, id.Workspace, id.Actor, stream, typ, at, payload)
	}
	return AppendJSONUnique(
		ctx, log, id.Org, id.Workspace, id.Actor, stream, typ, at, payload,
		id.Org+"\x00"+id.Workspace+"\x00"+claim,
	)
}
