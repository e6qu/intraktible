// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !js

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"modernc.org/sqlite" // pure-Go SQLite driver (CGO-free); registers "sqlite"
)

// SQLite is a durable Store backed by a single SQLite file: projections survive a
// restart, and the projection runtime can still rebuild them from the log. It
// holds every collection's documents in one table keyed by (collection, key).
// One projection goroutine writes while HTTP handlers read, so it runs in WAL mode
// with a busy timeout (concurrent readers + a single writer).
type SQLite struct {
	db *sql.DB
	// wmu serializes writers. SQLite admits only one writer at a time; without
	// this a second concurrent write transaction trips SQLITE_LOCKED (which no
	// wait retries) instead of waiting its turn. Readers (Get/List) don't take it,
	// so WAL still serves them concurrently with the writer.
	wmu sync.Mutex
	// heldLong is when this handle last ended a transaction that had held the write
	// lock for a long time, in nanoseconds since the Unix epoch.
	heldLong atomic.Int64
}

const (
	// writeLockWait bounds a wait for the database's write lock when another process
	// holds it. It is a day: in effect a writer waits its turn, as it does behind
	// wmu, and its caller's context is what ends the wait early.
	writeLockWait = 24 * time.Hour
	// lockPoll is how often a waiter asks again. SQLite has no queue for its file
	// lock, only asking again, and its own schedule for that backs off to ten times
	// a second, which a process that takes the lock back at once always beats.
	lockPoll = time.Millisecond
	// longHold is a transaction long enough that another process may have had to
	// wait for it, and standAside is how long this handle then leaves the lock free
	// before taking it again: several polls of a waiter, so one that is waiting gets
	// it. A process replaying a long history page by page would otherwise hold the
	// lock back to back and stop every other process's writes until it was done.
	longHold   = 10 * time.Millisecond
	standAside = 4 * time.Millisecond
	// sqliteBusy is SQLITE_BUSY: another connection holds a lock this statement needs.
	sqliteBusy = 5
)

// NewSQLite opens (creating if needed) the SQLite store at path.
func NewSQLite(path string) (*SQLite, error) {
	// Apply the pragmas via the DSN so they take on EVERY pooled connection — a
	// one-off `db.Exec("PRAGMA …")` only configures whichever connection served it.
	//
	// _txlock=immediate takes the database's write lock when a transaction begins,
	// not at its first write. A transaction that reads and then writes would
	// otherwise hold a snapshot another process can write past, and SQLite refuses
	// its write outright (SQLITE_BUSY, which no wait retries). wmu already keeps
	// that from happening inside one process; this is what keeps it from happening
	// between two, which is how the store is used when processes are split by module
	// and when a release starts beside the one it replaces.
	//
	// No busy_timeout is set: a statement that finds the lock taken is told so at
	// once, and waiting (below) asks again on a schedule of its own.
	dsn := "file:" + path + "?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite %q: %w", path, err)
	}
	s := &SQLite{db: db}
	err = s.waiting(context.Background(), func() error {
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS docs (
			collection TEXT NOT NULL,
			key        TEXT NOT NULL,
			doc        TEXT NOT NULL,
			PRIMARY KEY (collection, key)
		)`)
		return err
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: sqlite schema: %w", err)
	}
	return s, nil
}

// waiting runs op, and runs it again for as long as SQLite answers that another
// connection holds the lock it needs: the wait for a writer in another process to
// finish. It ends when op is answered, when ctx is done, or after writeLockWait.
func (s *SQLite) waiting(ctx context.Context, op func() error) error {
	var deadline time.Time
	for {
		err := op()
		var refused *sqlite.Error
		if !errors.As(err, &refused) || refused.Code()&0xff != sqliteBusy {
			return err
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(writeLockWait)
		} else if time.Now().After(deadline) {
			return err
		}
		if gaveUp := pause(ctx, lockPoll); gaveUp != nil {
			return fmt.Errorf("%w while another connection held the database's lock: %w", gaveUp, err)
		}
	}
}

// pause waits for d, or for ctx to be done if that comes first.
func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *SQLite) Put(ctx context.Context, collection, key string, doc json.RawMessage) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	err := s.waiting(ctx, func() error {
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO docs (collection, key, doc) VALUES (?, ?, ?)
			 ON CONFLICT (collection, key) DO UPDATE SET doc = excluded.doc`,
			collection, key, string(doc))
		return err
	})
	if err != nil {
		return fmt.Errorf("store: sqlite put %s/%s: %w", collection, key, err)
	}
	return nil
}

func (s *SQLite) Get(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	var doc string
	err := s.waiting(ctx, func() error {
		return s.db.QueryRowContext(ctx,
			`SELECT doc FROM docs WHERE collection = ? AND key = ?`, collection, key).Scan(&doc)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: sqlite get %s/%s: %w", collection, key, err)
	}
	return json.RawMessage(doc), true, nil
}

func (s *SQLite) List(ctx context.Context, collection, keyPrefix string) ([]Record, error) {
	q, args := listQuerySQLite(collection, keyPrefix)
	var out []Record
	err := s.waiting(ctx, func() error {
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		out, err = scanSQLRecords(rows, collection)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("store: sqlite list %s: %w", collection, err)
	}
	return out, nil
}

// listQuerySQLite builds the prefix-scoped list query for the ?-placeholder SQLite
// backend: an indexed `key >= prefix AND key < upper` range, or the whole
// collection when keyPrefix is empty.
func listQuerySQLite(collection, keyPrefix string) (string, []any) {
	q := `SELECT key, doc FROM docs WHERE collection = ?`
	args := []any{collection}
	if keyPrefix != "" {
		q += ` AND key >= ?`
		args = append(args, keyPrefix)
		if ub := prefixUpperBound(keyPrefix); ub != "" {
			q += ` AND key < ?`
			args = append(args, ub)
		}
	}
	return q + ` ORDER BY key`, args
}

// scanSQLRecords reads (key, doc) rows into Records and closes the rows. Shared by
// the store and its transaction so the scan loop lives in one place.
func scanSQLRecords(rows *sql.Rows, collection string) ([]Record, error) {
	defer func() { _ = rows.Close() }()
	var out []Record
	for rows.Next() {
		var key, doc string
		if err := rows.Scan(&key, &doc); err != nil {
			return nil, fmt.Errorf("store: sqlite scan %s: %w", collection, err)
		}
		out = append(out, Record{Key: key, Doc: json.RawMessage(doc)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: sqlite rows %s: %w", collection, err)
	}
	return out, nil
}

func (s *SQLite) Delete(ctx context.Context, collection, key string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	err := s.waiting(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `DELETE FROM docs WHERE collection = ? AND key = ?`, collection, key)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: sqlite delete %s/%s: %w", collection, key, err)
	}
	return nil
}

func (s *SQLite) Reset(ctx context.Context, collection string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	err := s.waiting(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `DELETE FROM docs WHERE collection = ?`, collection)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: sqlite reset %s: %w", collection, err)
	}
	return nil
}

// Begin starts a transaction; its writes commit or roll back atomically. It holds
// the writer lock for the transaction's lifetime (released on Commit/Rollback) so
// only one writer is ever in flight: wmu among this handle's callers, and the
// database's own write lock, taken as the transaction begins, among processes.
func (s *SQLite) Begin(ctx context.Context) (Tx, error) {
	// After a long transaction, leave the lock free for a moment before taking it
	// again, so that a process waiting for it gets it.
	if rest := standAside - time.Since(time.Unix(0, s.heldLong.Load())); rest > 0 {
		if err := pause(ctx, rest); err != nil {
			return nil, fmt.Errorf("store: sqlite begin: %w", err)
		}
	}
	s.wmu.Lock()
	var tx *sql.Tx
	err := s.waiting(ctx, func() (err error) {
		tx, err = s.db.BeginTx(ctx, nil)
		return err
	})
	if err != nil {
		s.wmu.Unlock()
		return nil, fmt.Errorf("store: sqlite begin: %w", err)
	}
	began := time.Now()
	return &sqliteTx{tx: tx, ctx: ctx, unlock: func() {
		if time.Since(began) >= longHold {
			s.heldLong.Store(time.Now().UnixNano())
		}
		s.wmu.Unlock()
	}}, nil
}

// Close closes the underlying database.
func (s *SQLite) Close() error { return s.db.Close() }

// sqliteTx is a Store backed by an open *sql.Tx (read-your-writes within the tx).
type sqliteTx struct {
	tx     *sql.Tx
	ctx    context.Context
	unlock func() // releases the store's writer lock; idempotent via once
	once   sync.Once
}

func (t *sqliteTx) release() {
	if t.unlock != nil {
		t.once.Do(t.unlock)
	}
}

func (t *sqliteTx) Put(ctx context.Context, collection, key string, doc json.RawMessage) error {
	_, err := t.tx.ExecContext(ctx,
		`INSERT INTO docs (collection, key, doc) VALUES (?, ?, ?)
		 ON CONFLICT (collection, key) DO UPDATE SET doc = excluded.doc`,
		collection, key, string(doc))
	if err != nil {
		return fmt.Errorf("store: sqlite tx put %s/%s: %w", collection, key, err)
	}
	return nil
}

// PutIfAbsent inserts the doc only when (collection,key) is not already present.
// SQLite serializes all transactions behind one writer lock, so this is race-free by
// construction; it exists so the projection bootstrap can create-if-missing its
// progress row uniformly across the durable backends.
func (t *sqliteTx) PutIfAbsent(ctx context.Context, collection, key string, doc json.RawMessage) error {
	_, err := t.tx.ExecContext(ctx,
		`INSERT INTO docs (collection, key, doc) VALUES (?, ?, ?)
		 ON CONFLICT (collection, key) DO NOTHING`,
		collection, key, string(doc))
	if err != nil {
		return fmt.Errorf("store: sqlite tx put-if-absent %s/%s: %w", collection, key, err)
	}
	return nil
}

// GetForUpdate reads inside the transaction. SQLite has no SELECT … FOR UPDATE, but
// Begin holds the database's write lock for the tx's lifetime, so no other
// transaction, in this process or another, can write between this read and the
// tx's commit — the exclusivity a row lock would give, provided by the write lock
// instead.
func (t *sqliteTx) GetForUpdate(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	return t.Get(ctx, collection, key)
}

func (t *sqliteTx) Get(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	var doc string
	err := t.tx.QueryRowContext(ctx,
		`SELECT doc FROM docs WHERE collection = ? AND key = ?`, collection, key).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: sqlite tx get %s/%s: %w", collection, key, err)
	}
	return json.RawMessage(doc), true, nil
}

func (t *sqliteTx) List(ctx context.Context, collection, keyPrefix string) ([]Record, error) {
	q, args := listQuerySQLite(collection, keyPrefix)
	rows, err := t.tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: sqlite tx list %s: %w", collection, err)
	}
	return scanSQLRecords(rows, collection)
}

func (t *sqliteTx) Delete(ctx context.Context, collection, key string) error {
	_, err := t.tx.ExecContext(ctx, `DELETE FROM docs WHERE collection = ? AND key = ?`, collection, key)
	if err != nil {
		return fmt.Errorf("store: sqlite tx delete %s/%s: %w", collection, key, err)
	}
	return nil
}

func (t *sqliteTx) Reset(ctx context.Context, collection string) error {
	_, err := t.tx.ExecContext(ctx, `DELETE FROM docs WHERE collection = ?`, collection)
	if err != nil {
		return fmt.Errorf("store: sqlite tx reset %s: %w", collection, err)
	}
	return nil
}

func (t *sqliteTx) Commit() error   { defer t.release(); return t.tx.Commit() }
func (t *sqliteTx) Rollback() error { defer t.release(); return t.tx.Rollback() }

// Close is a no-op on a tx (Commit/Rollback end it); it exists to satisfy Store.
func (t *sqliteTx) Close() error { return nil }
