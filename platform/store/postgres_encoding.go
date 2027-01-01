// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !js

package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Postgres cannot hold everything the other stores can. Its TEXT type rejects a NUL
// byte, and read models join the parts of a key with one. Its JSONB type rejects a
// string with a NUL in it, an unpaired surrogate escape, a number outside its numeric
// range, and nesting past the server's stack; all of these are valid JSON that an
// event's payload may carry from a request. A projector that met either stopped for
// good, because the event that caused it stays in the log. The functions here let
// this store hold any key and any JSON document the memory and SQLite stores hold.

// keyEscape introduces the two-byte forms a stored key uses for the bytes Postgres
// cannot hold or that the escape itself occupies.
const keyEscape = '\x01'

// encodeKey maps a key to the form stored in Postgres: NUL becomes 01 01 and 01
// becomes 01 02. The mapping keeps byte order and prefixes, which List's range scan
// under COLLATE "C" relies on: one key sorts before another, or begins another,
// exactly when the same holds of their stored forms. A key with neither byte is
// stored as it is.
func encodeKey(key string) string {
	if strings.IndexByte(key, 0) < 0 && strings.IndexByte(key, keyEscape) < 0 {
		return key
	}
	var b strings.Builder
	b.Grow(len(key) + 4)
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case 0:
			b.WriteByte(keyEscape)
			b.WriteByte(1)
		case keyEscape:
			b.WriteByte(keyEscape)
			b.WriteByte(2)
		default:
			b.WriteByte(key[i])
		}
	}
	return b.String()
}

// decodeKey reverses encodeKey. A stored key that is not a form encodeKey produces
// was written by something else, and is an error.
func decodeKey(stored string) (string, error) {
	if strings.IndexByte(stored, keyEscape) < 0 {
		return stored, nil
	}
	var b strings.Builder
	b.Grow(len(stored))
	for i := 0; i < len(stored); i++ {
		if stored[i] != keyEscape {
			b.WriteByte(stored[i])
			continue
		}
		i++
		switch {
		case i < len(stored) && stored[i] == 1:
			b.WriteByte(0)
		case i < len(stored) && stored[i] == 2:
			b.WriteByte(keyEscape)
		default:
			return "", fmt.Errorf("store: postgres key %q is not in the stored form", stored)
		}
	}
	return b.String(), nil
}

// verbatimField names the one field of the envelope a document is stored in when
// JSONB cannot hold it as it is: the document's own text, as a JSON string.
const verbatimField = "intraktible:verbatim"

// verbatimPrefix is how JSONB prints such an envelope.
var verbatimPrefix = []byte(`{"` + verbatimField + `":`)

// encodeDoc returns the document as Postgres stores it: unchanged when JSONB holds
// it, and otherwise inside the verbatim envelope. A document that mentions the
// envelope's field is enveloped too, so that no document stored as it is can be
// mistaken for one.
func encodeDoc(doc json.RawMessage) ([]byte, error) {
	if jsonbHolds(doc) && !bytes.Contains(doc, []byte(verbatimField)) {
		return doc, nil
	}
	text, err := json.Marshal(string(doc))
	if err != nil {
		return nil, fmt.Errorf("store: postgres envelope: %w", err)
	}
	out := make([]byte, 0, len(verbatimPrefix)+len(text)+1)
	out = append(out, verbatimPrefix...)
	out = append(out, text...)
	return append(out, '}'), nil
}

// decodeDoc reverses encodeDoc.
func decodeDoc(stored []byte) (json.RawMessage, error) {
	if !bytes.HasPrefix(stored, verbatimPrefix) {
		return stored, nil
	}
	var envelope map[string]string
	if err := json.Unmarshal(stored, &envelope); err != nil {
		return nil, fmt.Errorf("store: postgres envelope: %w", err)
	}
	text, ok := envelope[verbatimField]
	if !ok || len(envelope) != 1 {
		return nil, fmt.Errorf("store: postgres envelope has %d fields, want only %q", len(envelope), verbatimField)
	}
	return json.RawMessage(text), nil
}

// The bounds past which a document goes into the envelope without asking whether
// this server would have taken it. Each is far inside what JSONB accepts and far
// outside what a read model writes, so the envelope stays the exception.
const (
	jsonbMaxDepth          = 512
	jsonbMaxNumberLength   = 300
	jsonbMaxExponentDigits = 3
)

// jsonbHolds reports whether JSONB stores this JSON text as it is. It errs towards
// false: the envelope is always correct, only opaque to a query.
func jsonbHolds(doc []byte) bool {
	if !utf8.Valid(doc) {
		return false
	}
	depth := 0
	for i := 0; i < len(doc); {
		switch c := doc[i]; {
		case c == '"':
			end, ok := jsonbHoldsString(doc, i+1)
			if !ok {
				return false
			}
			i = end
		case c == '{' || c == '[':
			depth++
			if depth > jsonbMaxDepth {
				return false
			}
			i++
		case c == '}' || c == ']':
			depth--
			i++
		case c == '-' || (c >= '0' && c <= '9'):
			end, ok := jsonbHoldsNumber(doc, i)
			if !ok {
				return false
			}
			i = end
		default:
			i++
		}
	}
	return true
}

// jsonbHoldsString scans the string whose first byte is at start and returns the
// index after its closing quote. It refuses a NUL escape and any surrogate escape:
// a paired one is fine for JSONB, and not worth telling from an unpaired one.
func jsonbHoldsString(doc []byte, start int) (int, bool) {
	for i := start; i < len(doc); i++ {
		switch doc[i] {
		case '"':
			return i + 1, true
		case '\\':
			i++
			if i >= len(doc) {
				return 0, false
			}
			if doc[i] != 'u' {
				continue
			}
			if i+4 >= len(doc) {
				return 0, false
			}
			hex := doc[i+1 : i+5]
			if bytes.Equal(hex, []byte("0000")) {
				return 0, false
			}
			if (hex[0] == 'd' || hex[0] == 'D') && hex[1] >= '8' {
				return 0, false
			}
			i += 4
		}
	}
	return 0, false
}

// jsonbHoldsNumber scans the number whose first byte is at start and returns the
// index after it. It refuses one long enough, or with an exponent large enough, to
// leave the range of the numeric type JSONB keeps numbers in.
func jsonbHoldsNumber(doc []byte, start int) (int, bool) {
	end, exponentDigits, inExponent := start, 0, false
	for ; end < len(doc); end++ {
		c := doc[end]
		switch {
		case c == 'e' || c == 'E':
			inExponent = true
		case c >= '0' && c <= '9':
			if inExponent {
				exponentDigits++
			}
		case c == '-' || c == '+' || c == '.':
		default:
			return end, end-start <= jsonbMaxNumberLength && exponentDigits <= jsonbMaxExponentDigits
		}
	}
	return end, end-start <= jsonbMaxNumberLength && exponentDigits <= jsonbMaxExponentDigits
}
