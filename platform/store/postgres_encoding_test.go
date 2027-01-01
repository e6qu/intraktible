// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !js

package store

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

// The stored form of a key keeps what List's range scan relies on: order, and
// which keys begin with which. Keys here are drawn from the few bytes that the
// encoding treats differently, so that every combination of them comes up.
func TestStoredKeysKeepOrderAndPrefixes(t *testing.T) {
	random := rand.New(rand.NewSource(1)) // #nosec G404 -- a reproducible test input, not a secret
	alphabet := []byte{0, 1, 2, 'a', 0xc3, 0xff}
	key := func() string {
		b := make([]byte, random.Intn(6))
		for i := range b {
			b[i] = alphabet[random.Intn(len(alphabet))]
		}
		return string(b)
	}
	for i := 0; i < 20000; i++ {
		a, b := key(), key()
		storedA, storedB := encodeKey(a), encodeKey(b)
		if strings.IndexByte(storedA, 0) >= 0 {
			t.Fatalf("the stored form of %q holds a NUL", a)
		}
		if back, err := decodeKey(storedA); err != nil || back != a {
			t.Fatalf("%q is stored as %q and read back as %q (%v)", a, storedA, back, err)
		}
		if (a < b) != (storedA < storedB) || (a == b) != (storedA == storedB) {
			t.Fatalf("%q and %q change order when stored as %q and %q", a, b, storedA, storedB)
		}
		if strings.HasPrefix(b, a) != strings.HasPrefix(storedB, storedA) {
			t.Fatalf("%q begins %q, or not, differently from their stored forms %q and %q", a, b, storedA, storedB)
		}
	}
	for _, stray := range []string{"a\x01", "a\x01b", "\x01\x03"} {
		if _, err := decodeKey(stray); err == nil {
			t.Fatalf("%q is not a stored form and was read as one", stray)
		}
	}
}

func TestADocumentJSONBRefusesIsStoredInAnEnvelope(t *testing.T) {
	stored := map[string]bool{ // document -> whether it is stored as it is
		`{"a":"b","n":1.5e10,"deep":[[[]]]}`:                true,
		`{"a":"\u00e9\u2028\\u0000"}`:                       true,
		`{"a":"\u0000"}`:                                    false,
		`{"a":"\\\u0000"}`:                                  false,
		`{"a":"\ud800"}`:                                    false,
		`{"a":1e1000}`:                                      false,
		`{"intraktible:verbatim":"x"}`:                      false,
		"{\"a\":\"\xff\"}":                                  false,
		strings.Repeat("[", 600) + strings.Repeat("]", 600): false,
	}
	for doc, asItIs := range stored {
		encoded, err := encodeDoc(json.RawMessage(doc))
		if err != nil {
			t.Fatal(err)
		}
		if (string(encoded) == doc) != asItIs {
			t.Fatalf("%.60q: stored as it is = %v, want %v", doc, string(encoded) == doc, asItIs)
		}
		if !asItIs && (strings.Contains(string(encoded), `\u0000`) && !strings.Contains(string(encoded), `\\u0000`)) {
			t.Fatalf("%.60q: the envelope %.80q still holds a NUL escape", doc, encoded)
		}
		forms := []string{string(encoded)}
		if !asItIs {
			// Postgres prints the envelope with a space after the colon.
			forms = append(forms, strings.Replace(string(encoded), `":"`, `": "`, 1))
		}
		want := doc
		if !asItIs {
			want = strings.ToValidUTF8(doc, "\ufffd")
		}
		for _, form := range forms {
			back, err := decodeDoc([]byte(form))
			if err != nil {
				t.Fatalf("%.60q: %v", doc, err)
			}
			if string(back) != want {
				t.Fatalf("%.60q: read back as %.80q", doc, back)
			}
		}
	}
}
