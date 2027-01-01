// SPDX-License-Identifier: AGPL-3.0-or-later

package projection

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/e6qu/intraktible/platform/store"
)

// physical is where one build keeps a read-model collection. Each build has its
// own, so two builds on one store never read or clear each other's documents.
func physical(collection, build string) string {
	return collection + buildSeparator + build
}

// buildSeparator divides a collection's name from the build that wrote it. No
// projector may use it in a collection name, so a named collection can never be
// mistaken for one a build keeps.
const buildSeparator = "@"

// view is a store seen through one build's names: a read-model collection is the
// one this build wrote, and every other collection is the store's own. It is what
// a projector writes through and what the rest of the program reads through, so
// neither knows the build exists.
type view struct {
	inner store.Store
	names map[string]string
}

func (v view) name(collection string) string {
	if named, ok := v.names[collection]; ok {
		return named
	}
	return collection
}

func (v view) Put(ctx context.Context, collection, key string, doc json.RawMessage) error {
	return v.inner.Put(ctx, v.name(collection), key, doc)
}

func (v view) Get(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	return v.inner.Get(ctx, v.name(collection), key)
}

func (v view) List(ctx context.Context, collection, keyPrefix string) ([]store.Record, error) {
	return v.inner.List(ctx, v.name(collection), keyPrefix)
}

func (v view) Delete(ctx context.Context, collection, key string) error {
	return v.inner.Delete(ctx, v.name(collection), key)
}

func (v view) Reset(ctx context.Context, collection string) error {
	return v.inner.Reset(ctx, v.name(collection))
}

func (v view) Close() error { return v.inner.Close() }

// viewStore is a view of a transactional store: it stays transactional, so what
// keeps its own documents in the store beside the read models (sessions, erasure
// records) goes on writing them atomically.
type viewStore struct {
	view
	txs store.TxStore
}

func (v viewStore) Begin(ctx context.Context) (store.Tx, error) {
	tx, err := v.txs.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return viewTx{view: view{inner: tx, names: v.names}, tx: tx}, nil
}

type viewTx struct {
	view
	tx store.Tx
}

func (v viewTx) GetForUpdate(ctx context.Context, collection, key string) (json.RawMessage, bool, error) {
	return v.tx.GetForUpdate(ctx, v.name(collection), key)
}

func (v viewTx) PutIfAbsent(ctx context.Context, collection, key string, doc json.RawMessage) error {
	return v.tx.PutIfAbsent(ctx, v.name(collection), key, doc)
}

func (v viewTx) Commit() error   { return v.tx.Commit() }
func (v viewTx) Rollback() error { return v.tx.Rollback() }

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
