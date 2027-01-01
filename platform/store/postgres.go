// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !js

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Postgres is a durable, shared Store backed by PostgreSQL (via pgx) — the option
// for large or multi-process projections where SQLite's single-file model is a
// bottleneck. Like the other stores it holds every collection's documents in one
// table keyed by (collection, key), with the document in a JSONB column. It is the
// drop-in the store.Store interface was designed for; selectable with
// `serve --store=postgres` + INTRAKTIBLE_POSTGRES_DSN.
//
// It holds every key and every JSON document the other stores hold. The few that
// TEXT and JSONB refuse are stored in another form (encodeKey, encodeDoc) and
// returned as they were written.
//
// Its tests run only when INTRAKTIBLE_TEST_POSTGRES points at a real database, as
// it does in CI's postgres job.
type Postgres struct {
	pool *pgxpool.Pool
}

// NewPostgres connects to dsn and ensures the docs table exists.
func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open postgres: %w", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS docs (
		collection TEXT  NOT NULL,
		key        TEXT  NOT NULL,
		doc        JSONB NOT NULL,
		PRIMARY KEY (collection, key)
	)`); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: postgres schema: %w", err)
	}
	// A C-collation (byte-ordered) index on (collection, key) so the prefix range
	// scan in listQueryPostgres — which compares COLLATE "C" to match prefixUpperBound's
	// byte-successor bound — is index-backed regardless of the database's default
	// (possibly linguistic) collation.
	if _, err := pool.Exec(ctx,
		`CREATE INDEX IF NOT EXISTS docs_collection_key_c ON docs (collection, key COLLATE "C")`); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: postgres index: %w", err)
	}
	return &Postgres{pool: pool}, nil
}

func (s *Postgres) Put(ctx context.Context, collection, key string, doc json.RawMessage) error {
	stored, err := encodeDoc(doc)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO docs (collection, key, doc) VALUES ($1, $2, $3)
		 ON CONFLICT (collection, key) DO UPDATE SET doc = EXCLUDED.doc`,
		collection, encodeKey(key), stored)
	if err != nil {
		return fmt.Errorf("store: postgres put %s/%s: %w", collection, key, err)
	}
	return nil
}

func (s *Postgres) Get(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	var doc []byte
	err := s.pool.QueryRow(ctx,
		`SELECT doc FROM docs WHERE collection = $1 AND key = $2`, collection, encodeKey(key)).Scan(&doc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: postgres get %s/%s: %w", collection, key, err)
	}
	return foundDoc(doc)
}

// foundDoc returns a stored document as the caller wrote it.
func foundDoc(stored []byte) (json.RawMessage, bool, error) {
	doc, err := decodeDoc(stored)
	if err != nil {
		return nil, false, err
	}
	return doc, true, nil
}

func (s *Postgres) List(ctx context.Context, collection, keyPrefix string) ([]Record, error) {
	q, args := listQueryPostgres(collection, keyPrefix)
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: postgres list %s: %w", collection, err)
	}
	return scanPGRecords(rows, collection)
}

// listQueryPostgres builds the prefix-scoped list query for the $n-placeholder
// Postgres backend: an indexed `key >= prefix AND key < upper` range, or the whole
// collection when keyPrefix is empty.
//
// Every key comparison and the ORDER BY use COLLATE "C" (byte ordering). This is
// load-bearing: prefixUpperBound computes the upper bound by incrementing the last
// byte, which is the correct successor ONLY under byte ordering. Under a linguistic
// default collation (e.g. en_US.UTF-8, common on stock Postgres) the same range
// would order keys differently and `key < upper` could EXCLUDE valid rows — a silent
// read-model data loss the Go-side HasPrefix backstop cannot recover (it can only
// drop over-matches, never re-add an excluded row). COLLATE "C" also aligns Postgres
// key ordering with the byte-ordered SQLite/memory backends.
func listQueryPostgres(collection, keyPrefix string) (string, []any) {
	q := `SELECT key, doc FROM docs WHERE collection = $1`
	args := []any{collection}
	if keyPrefix != "" {
		// The range is over stored keys. encodeKey keeps order and prefixes, so the
		// stored keys in it are those of the keys that begin with keyPrefix.
		keyPrefix = encodeKey(keyPrefix)
		q += ` AND key COLLATE "C" >= $2`
		args = append(args, keyPrefix)
		if ub := prefixUpperBound(keyPrefix); ub != "" {
			q += ` AND key COLLATE "C" < $3`
			args = append(args, ub)
		}
	}
	return q + ` ORDER BY key COLLATE "C"`, args
}

// scanPGRecords reads (key, doc) rows into Records and closes the rows. Shared by
// the store and its transaction so the scan loop lives in one place.
func scanPGRecords(rows pgx.Rows, collection string) ([]Record, error) {
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var key string
		var doc []byte
		if err := rows.Scan(&key, &doc); err != nil {
			return nil, fmt.Errorf("store: postgres scan %s: %w", collection, err)
		}
		key, err := decodeKey(key)
		if err != nil {
			return nil, err
		}
		decoded, err := decodeDoc(doc)
		if err != nil {
			return nil, err
		}
		out = append(out, Record{Key: key, Doc: decoded})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: postgres rows %s: %w", collection, err)
	}
	return out, nil
}

func (s *Postgres) Delete(ctx context.Context, collection, key string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM docs WHERE collection = $1 AND key = $2`, collection, encodeKey(key))
	if err != nil {
		return fmt.Errorf("store: postgres delete %s/%s: %w", collection, key, err)
	}
	return nil
}

func (s *Postgres) Reset(ctx context.Context, collection string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM docs WHERE collection = $1`, collection)
	if err != nil {
		return fmt.Errorf("store: postgres reset %s: %w", collection, err)
	}
	return nil
}

// Begin starts a transaction; its writes commit or roll back atomically.
func (s *Postgres) Begin(ctx context.Context) (Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: postgres begin: %w", err)
	}
	return &pgTx{tx: tx, ctx: ctx}, nil
}

// Close releases the connection pool.
func (s *Postgres) Close() error {
	s.pool.Close()
	return nil
}

// pgTx is a Store backed by an open pgx.Tx (read-your-writes within the tx).
type pgTx struct {
	tx  pgx.Tx
	ctx context.Context
}

func (t *pgTx) Put(ctx context.Context, collection, key string, doc json.RawMessage) error {
	stored, err := encodeDoc(doc)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(ctx,
		`INSERT INTO docs (collection, key, doc) VALUES ($1, $2, $3)
		 ON CONFLICT (collection, key) DO UPDATE SET doc = EXCLUDED.doc`,
		collection, encodeKey(key), stored)
	if err != nil {
		return fmt.Errorf("store: postgres tx put %s/%s: %w", collection, key, err)
	}
	return nil
}

// PutIfAbsent inserts the doc only when (collection,key) is not already present; an
// existing row is left untouched. A concurrent inserter of the same key blocks on the
// first inserter's uncommitted row and then no-ops — so it serializes racers without
// clobbering a value another transaction committed (used to coordinate the projection
// bootstrap across replicas).
func (t *pgTx) PutIfAbsent(ctx context.Context, collection, key string, doc json.RawMessage) error {
	stored, err := encodeDoc(doc)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(ctx,
		`INSERT INTO docs (collection, key, doc) VALUES ($1, $2, $3)
		 ON CONFLICT (collection, key) DO NOTHING`,
		collection, encodeKey(key), stored)
	if err != nil {
		return fmt.Errorf("store: postgres tx put-if-absent %s/%s: %w", collection, key, err)
	}
	return nil
}

func (t *pgTx) Get(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	return t.get(ctx, collection, key, false)
}

// GetForUpdate reads with a row lock (SELECT ... FOR UPDATE) so a read-modify-write
// inside this tx is serialized against concurrent writers — Postgres's READ
// COMMITTED would otherwise allow a lost update between the read and the write.
// It implements the store rowLocker capability used by UpdateDoc.
func (t *pgTx) GetForUpdate(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	return t.get(ctx, collection, key, true)
}

func (t *pgTx) get(ctx context.Context, collection, key string, forUpdate bool) (json.RawMessage, bool, error) {
	q := `SELECT doc FROM docs WHERE collection = $1 AND key = $2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	var doc []byte
	err := t.tx.QueryRow(ctx, q, collection, encodeKey(key)).Scan(&doc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: postgres tx get %s/%s: %w", collection, key, err)
	}
	return foundDoc(doc)
}

func (t *pgTx) List(ctx context.Context, collection, keyPrefix string) ([]Record, error) {
	q, args := listQueryPostgres(collection, keyPrefix)
	rows, err := t.tx.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: postgres tx list %s: %w", collection, err)
	}
	return scanPGRecords(rows, collection)
}

func (t *pgTx) Delete(ctx context.Context, collection, key string) error {
	_, err := t.tx.Exec(ctx, `DELETE FROM docs WHERE collection = $1 AND key = $2`, collection, encodeKey(key))
	if err != nil {
		return fmt.Errorf("store: postgres tx delete %s/%s: %w", collection, key, err)
	}
	return nil
}

func (t *pgTx) Reset(ctx context.Context, collection string) error {
	_, err := t.tx.Exec(ctx, `DELETE FROM docs WHERE collection = $1`, collection)
	if err != nil {
		return fmt.Errorf("store: postgres tx reset %s: %w", collection, err)
	}
	return nil
}

func (t *pgTx) Commit() error   { return t.tx.Commit(t.ctx) }
func (t *pgTx) Rollback() error { return t.tx.Rollback(t.ctx) }

// Close is a no-op on a tx (Commit/Rollback end it); it exists to satisfy Store.
func (t *pgTx) Close() error { return nil }
