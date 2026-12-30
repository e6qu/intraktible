// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/packs/domain"
)

const packManifest = `{
  "format_version": "intraktible.pack/v1",
  "name": "scoring",
  "version": 1,
  "title": "Scoring",
  "description": "Scores an amount.",
  "artifacts": [{"kind": "flow", "id": "score-a", "content": {
    "format_version": "intraktible.authoring/v1", "kind": "flow", "slug": "score-a", "name": "Score A",
    "graph": {"nodes": [{"id": "in", "type": "input"}, {"id": "out", "type": "output"}], "edges": [{"from": "in", "to": "out"}]}
  }}]
}`

// A publisher's key pair signs a manifest into a document that verifies
// against exactly the trust line keygen printed.
func TestPackKeygenAndSign(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "acme.key")
	var trustLine bytes.Buffer
	if err := packsCmd([]string{"keygen", "--publisher", "acme", "--out", keyFile}, &trustLine); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(keyFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private key file: %v, %v", info, err)
	}
	if err := packsCmd([]string{"keygen", "--publisher", "acme", "--out", keyFile}, &bytes.Buffer{}); err == nil {
		t.Fatal("keygen overwrote an existing private key")
	}
	if err := packsCmd([]string{"keygen", "--publisher", "Acme Inc", "--out", filepath.Join(dir, "x.key")}, &bytes.Buffer{}); err == nil {
		t.Fatal("keygen accepted a malformed publisher name")
	}
	trust, err := domain.ParseTrustStore(strings.TrimSpace(trustLine.String()))
	if err != nil {
		t.Fatalf("the printed trust line %q: %v", trustLine.String(), err)
	}

	manifestFile := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestFile, []byte(packManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	var document bytes.Buffer
	if err := packsCmd([]string{"sign", "--publisher", "acme", "--key", keyFile, "--manifest", manifestFile}, &document); err != nil {
		t.Fatal(err)
	}
	var signed domain.Signed
	if err := json.Unmarshal(document.Bytes(), &signed); err != nil {
		t.Fatal(err)
	}
	manifest, err := trust.Verify(signed)
	if err != nil || manifest.Name != "scoring" {
		t.Fatalf("the signed document does not verify: %+v, %v", manifest, err)
	}

	// A manifest whose flow the importer cannot read is not signed.
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(strings.Replace(packManifest, `"slug": "score-a"`, `"slug": "other"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := packsCmd([]string{"sign", "--publisher", "acme", "--key", keyFile, "--manifest", broken}, &bytes.Buffer{}); err == nil {
		t.Fatal("a manifest whose artifact is not the flow it names was signed")
	}
	if err := packsCmd([]string{"sign", "--publisher", "acme", "--key", manifestFile, "--manifest", manifestFile}, &bytes.Buffer{}); err == nil {
		t.Fatal("a file that is not a private key signed a manifest")
	}
	if err := packsCmd([]string{"frobnicate"}, &bytes.Buffer{}); err == nil {
		t.Fatal("an unknown command was accepted")
	}
}
