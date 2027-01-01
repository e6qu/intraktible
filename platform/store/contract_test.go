// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !js

package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/platform/store"
)

// everyStore runs a test on each store a deployment can choose: memory, SQLite,
// and Postgres where a DSN is set. A store that keeps transactions is tested
// inside one as well, since that is how a projector reaches it.
func everyStore(t *testing.T, test func(t *testing.T, s store.Store)) {
	t.Helper()
	inTx := func(t *testing.T, s store.Store) {
		t.Helper()
		txs, ok := s.(store.TxStore)
		if !ok {
			return
		}
		t.Run("in a transaction", func(t *testing.T) {
			tx, err := txs.Begin(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			test(t, tx)
		})
	}
	t.Run("memory", func(t *testing.T) { test(t, store.NewMemory()) })
	t.Run("sqlite", func(t *testing.T) {
		s, err := store.NewSQLite(filepath.Join(t.TempDir(), "p.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		test(t, s)
		inTx(t, s)
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("INTRAKTIBLE_TEST_POSTGRES")
		if dsn == "" {
			t.Skip("set INTRAKTIBLE_TEST_POSTGRES (a pgx DSN) to run this on Postgres")
		}
		s, err := store.NewPostgres(context.Background(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		test(t, s)
		inTx(t, s)
	})
}

// Read models join the parts of a key with a NUL byte, and list by a prefix that
// ends in one. Every store keeps such keys apart, finds them again, and lists them
// in byte order under the prefix they share.
func TestEveryStoreHoldsTheSameKeys(t *testing.T) {
	keys := []string{
		"a", "a\x00", "a\x00\x00", "a\x00b", "a\x00b\x00c", "a\x01", "a\x01\x01", "a\x01\x02",
		"a\x02", "ab", "b\x00", "tenant/main/subject\x00purpose", "tenant/main/subject\x00purpose\x00", "é\x00ü",
	}
	sorted := append([]string(nil), keys...)
	sort.Strings(sorted)

	everyStore(t, func(t *testing.T, s store.Store) {
		ctx := context.Background()
		const collection = "contract_keys"
		if err := s.Reset(ctx, collection); err != nil {
			t.Fatal(err)
		}
		for i, key := range keys {
			doc, _ := json.Marshal(map[string]int{"n": i})
			if err := s.Put(ctx, collection, key, doc); err != nil {
				t.Fatalf("put %q: %v", key, err)
			}
		}
		for i, key := range keys {
			doc, found, err := s.Get(ctx, collection, key)
			if err != nil || !found {
				t.Fatalf("get %q: found=%v err=%v", key, found, err)
			}
			var got map[string]int
			if err := json.Unmarshal(doc, &got); err != nil || got["n"] != i {
				t.Fatalf("get %q returned %s, want the document written under it (n=%d)", key, doc, i)
			}
		}
		listed := func(prefix string) []string {
			records, err := s.List(ctx, collection, prefix)
			if err != nil {
				t.Fatalf("list %q: %v", prefix, err)
			}
			out := make([]string, 0, len(records))
			for _, r := range records {
				out = append(out, r.Key)
			}
			return out
		}
		if got := listed(""); !reflect.DeepEqual(got, sorted) {
			t.Fatalf("list of everything:\n got %q\nwant %q", got, sorted)
		}
		for _, prefix := range []string{"a", "a\x00", "a\x00b", "a\x01", "a\x01\x01", "b", "tenant/main/subject\x00", "é", "missing\x00"} {
			var want []string
			for _, key := range sorted {
				if strings.HasPrefix(key, prefix) {
					want = append(want, key)
				}
			}
			if got := listed(prefix); !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
				t.Fatalf("list under %q:\n got %q\nwant %q", prefix, got, want)
			}
		}
		if err := s.Delete(ctx, collection, "a\x00"); err != nil {
			t.Fatal(err)
		}
		if _, found, _ := s.Get(ctx, collection, "a\x00"); found {
			t.Fatal("a deleted key is still found")
		}
		for _, neighbour := range []string{"a", "a\x00\x00", "a\x01", "a\x01\x01"} {
			if _, found, err := s.Get(ctx, collection, neighbour); err != nil || !found {
				t.Fatalf("deleting one key removed its neighbour %q (err=%v)", neighbour, err)
			}
		}
	})
}

// An event's payload is whatever valid JSON a request or a connector supplied, and
// a read model stores parts of it. Every store returns such a document with the
// value it was given, whatever the store's own column type would rather not hold.
func TestEveryStoreHoldsTheSameDocuments(t *testing.T) {
	documents := map[string]string{
		"plain":                           `{"name":"Ada","score":712,"tags":["a","b"],"nested":{"ok":true,"none":null}}`,
		"a NUL in a string":               `{"note":"before\u0000after"}`,
		"a NUL in a field name":           `{"be\u0000fore":1}`,
		"an escaped backslash, not a NUL": `{"path":"C:\\u0000x"}`,
		"an unpaired surrogate":           `{"emoji":"\ud83d"}`,
		"a paired surrogate":              `{"emoji":"\ud83d\ude00"}`,
		"a number past any float":         `{"amount":1e99999}`,
		"a number with many digits":       `{"amount":` + strings.Repeat("9", 5000) + `}`,
		"deep nesting":                    strings.Repeat("[", 9000) + strings.Repeat("]", 9000),
		"the envelope's own field":        `{"intraktible:verbatim":"not an envelope","other":1}`,
		"only the envelope's field":       `{"intraktible:verbatim":"{\"a\":1}"}`,
		"html and control characters":     `{"html":"<b>&amp;</b>\u2028\t\u001f"}`,
	}
	value := func(t *testing.T, doc []byte) any {
		t.Helper()
		decoder := json.NewDecoder(bytes.NewReader(doc))
		decoder.UseNumber()
		var v any
		if err := decoder.Decode(&v); err != nil {
			t.Fatalf("decode %.80s: %v", doc, err)
		}
		return v
	}

	everyStore(t, func(t *testing.T, s store.Store) {
		ctx := context.Background()
		const collection = "contract_documents"
		if err := s.Reset(ctx, collection); err != nil {
			t.Fatal(err)
		}
		for name, doc := range documents {
			if !json.Valid([]byte(doc)) {
				t.Fatalf("%s: the test's own document is not valid JSON", name)
			}
			if err := s.Put(ctx, collection, name, json.RawMessage(doc)); err != nil {
				t.Fatalf("%s: put: %.300v", name, err)
			}
		}
		records, err := s.List(ctx, collection, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(records) != len(documents) {
			t.Fatalf("listed %d documents, wrote %d", len(records), len(documents))
		}
		for _, record := range records {
			if want := documents[record.Key]; !reflect.DeepEqual(value(t, record.Doc), value(t, []byte(want))) {
				t.Fatalf("%s: listed as %.200s, written as %.200s", record.Key, record.Doc, want)
			}
		}
		for name, doc := range documents {
			got, found, err := s.Get(ctx, collection, name)
			if err != nil || !found {
				t.Fatalf("%s: get: found=%v err=%v", name, found, err)
			}
			if !reflect.DeepEqual(value(t, got), value(t, []byte(doc))) {
				t.Fatalf("%s: read as %.200s, written as %.200s", name, got, doc)
			}
		}
	})
}
