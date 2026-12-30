// SPDX-License-Identifier: AGPL-3.0-or-later

package domain_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/intraktible/packs/domain"
)

func manifest() domain.Manifest {
	return domain.Manifest{
		FormatVersion: domain.FormatV1, Name: "scoring", Version: 2, Title: "Scoring", Description: "Scores <things> & more.",
		Artifacts:   []domain.Artifact{{Kind: domain.ArtifactFlow, ID: "score-a", Content: json.RawMessage(`{"b": 1, "a": {"y": 2.50, "x": [1, 2]}}`)}},
		UpgradeFrom: []int{1},
	}
}

func TestCanonicalBytesIgnoreKeyOrderAndSpacing(t *testing.T) {
	want, err := manifest().CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{"artifacts":[{"content":{"a":{"x":[1,2],"y":2.50},"b":1},"id":"score-a","kind":"flow"}],` +
		`"description":"Scores <things> & more.","format_version":"intraktible.pack/v1","name":"scoring","title":"Scoring","upgrade_from":[1],"version":2}`
	if string(want) != expected {
		t.Fatalf("canonical bytes:\n%s\nwant:\n%s", want, expected)
	}
	reordered := []byte(`{
		"version": 2, "upgrade_from": [1], "title": "Scoring", "name": "scoring",
		"format_version": "intraktible.pack/v1", "description": "Scores <things> & more.",
		"artifacts": [{"kind": "flow", "id": "score-a", "content": {"a": {"x": [1, 2], "y": 2.50}, "b": 1}}]
	}`)
	decoded, err := domain.DecodeManifest(reordered)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decoded.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("a reordered document canonicalized differently:\n%s", got)
	}
	first, _ := manifest().Digest()
	second, _ := decoded.Digest()
	if first != second || len(first) != 64 {
		t.Fatalf("digests %q and %q", first, second)
	}
}

func TestDecodeManifestIsStrict(t *testing.T) {
	valid, err := manifest().CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		document string
		want     string
	}{
		"unknown field":     {strings.Replace(string(valid), `"version":2`, `"version":2,"sample_data":true`, 1), "unknown field"},
		"trailing content":  {string(valid) + `{}`, "trailing content"},
		"not json":          {`{`, "decode manifest"},
		"no artifacts":      {strings.Replace(string(valid), `[{"content":{"a":{"x":[1,2],"y":2.50},"b":1},"id":"score-a","kind":"flow"}]`, `[]`, 1), "at least one artifact"},
		"bad name":          {strings.Replace(string(valid), `"name":"scoring"`, `"name":"Scoring Pack"`, 1), "lowercase"},
		"upgrade from self": {strings.Replace(string(valid), `"upgrade_from":[1]`, `"upgrade_from":[2]`, 1), "cannot upgrade from version 2"},
		"self dependency":   {strings.Replace(string(valid), `"version":2`, `"version":2,"dependencies":[{"name":"scoring","version":1}]`, 1), "cannot depend on itself"},
	}
	for name, c := range cases {
		if _, err := domain.DecodeManifest([]byte(c.document)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one containing %q", name, err, c.want)
		}
	}
}

func TestTrustStoreConfiguration(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(public)
	empty, err := domain.ParseTrustStore("  ")
	if err != nil || len(empty.Publishers()) != 0 {
		t.Fatalf("an empty configuration: %v, %v", empty.Publishers(), err)
	}
	store, err := domain.ParseTrustStore(" zeta=" + key + " , acme=" + key)
	if err != nil {
		t.Fatal(err)
	}
	listed := store.Publishers()
	if len(listed) != 2 || listed[0].Publisher != "acme" || listed[1].Publisher != "zeta" || len(listed[0].Fingerprint) != 64 {
		t.Fatalf("publishers = %+v", listed)
	}
	for config, want := range map[string]string{
		"acme":                         "not publisher=key",
		"Acme=" + key:                  "publisher name",
		"acme=not-base64":              "base64 Ed25519 public key",
		"acme=" + key[:20]:             "base64 Ed25519 public key",
		"acme=" + key + ",acme=" + key: "configured twice",
		"acme=" + key + ",":            "not publisher=key",
	} {
		if _, err := domain.ParseTrustStore(config); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("config %q: err = %v, want one containing %q", config, err, want)
		}
	}

	signed, err := domain.Sign(manifest(), "acme", private)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := store.Verify(signed)
	if err != nil || verified.Name != "scoring" || verified.Version != 2 {
		t.Fatalf("verify: %+v, %v", verified, err)
	}
	if _, err := domain.Sign(manifest(), "acme", private[:10]); err == nil {
		t.Fatal("a truncated key signed a manifest")
	}
	invalid := manifest()
	invalid.Artifacts = nil
	if _, err := domain.Sign(invalid, "acme", private); err == nil {
		t.Fatal("an invalid manifest was signed")
	}
}
