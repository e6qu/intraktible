// SPDX-License-Identifier: AGPL-3.0-or-later

// Package domain holds the pure solution-pack model. A pack is a versioned
// bundle of canonical flow sources. It reaches a workspace one of two ways: it
// ships inside the binary (first party), or a publisher signs it and the
// operator has configured that publisher's key as trusted. No I/O.
package domain

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// FormatV1 is the manifest format this build reads and writes.
const FormatV1 = "intraktible.pack/v1"

// ArtifactKind identifies one kind of bundled artifact.
type ArtifactKind string

// ArtifactFlow is a canonical flow source, the one kind with an import path:
// it becomes a draft and a changeset through governed authoring. A kind is
// added here when installing it creates something, not before.
const ArtifactFlow ArtifactKind = "flow"

// Origin says where a pack version came from, which is what it is trusted on.
type Origin string

const (
	// OriginBuiltin is a pack that ships inside the binary.
	OriginBuiltin Origin = "builtin"
	// OriginPublished is a pack a publisher signed.
	OriginPublished Origin = "published"
)

// Artifact is one bundled artifact. For a flow, ID is the flow's slug and
// Content is its canonical source document.
type Artifact struct {
	Kind    ArtifactKind    `json:"kind"`
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
}

// Dependency requires another pack to be installed at an exact version.
type Dependency struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

// Manifest is one immutable pack version: everything a signature covers.
type Manifest struct {
	FormatVersion string       `json:"format_version"`
	Name          string       `json:"name"`
	Version       int          `json:"version"`
	Title         string       `json:"title"`
	Description   string       `json:"description"`
	Artifacts     []Artifact   `json:"artifacts"`
	Dependencies  []Dependency `json:"dependencies,omitempty"`
	// UpgradeFrom, when set, lists the only versions this one may replace.
	UpgradeFrom []int `json:"upgrade_from,omitempty"`
}

// DecodeManifest reads a manifest strictly: an unknown field or trailing
// content is refused, so a manifest cannot carry something the reader ignores
// and the signer believed was meaningful.
func DecodeManifest(document []byte) (Manifest, error) {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("packs: decode manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Manifest{}, errors.New("packs: manifest has trailing content")
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// Validate checks the manifest is complete and internally consistent. What an
// artifact's content means is checked by the importer of its kind.
func (m Manifest) Validate() error {
	if m.FormatVersion != FormatV1 {
		return fmt.Errorf("packs: unsupported manifest format %q (want %q)", m.FormatVersion, FormatV1)
	}
	if !isValidKey(m.Name) {
		return fmt.Errorf("packs: manifest name %q must be 2-64 lowercase letters, digits, and dashes", m.Name)
	}
	if m.Version < 1 {
		return fmt.Errorf("packs: manifest version %d must be positive", m.Version)
	}
	if strings.TrimSpace(m.Title) == "" {
		return errors.New("packs: manifest title is required")
	}
	if strings.TrimSpace(m.Description) == "" {
		return errors.New("packs: manifest description is required")
	}
	if len(m.Artifacts) == 0 {
		return errors.New("packs: a pack must bundle at least one artifact")
	}
	seen := map[string]bool{}
	for _, artifact := range m.Artifacts {
		if artifact.Kind != ArtifactFlow {
			return fmt.Errorf(
				"packs: artifact kind %q cannot be installed; a pack bundles %q artifacts only",
				artifact.Kind, ArtifactFlow,
			)
		}
		if !isValidKey(artifact.ID) {
			return fmt.Errorf("packs: artifact id %q must be 2-64 lowercase letters, digits, and dashes", artifact.ID)
		}
		if seen[artifact.ID] {
			return fmt.Errorf("packs: duplicate artifact %q", artifact.ID)
		}
		seen[artifact.ID] = true
		if len(bytes.TrimSpace(artifact.Content)) == 0 {
			return fmt.Errorf("packs: artifact %q has no content", artifact.ID)
		}
	}
	requires := map[string]bool{}
	for _, dependency := range m.Dependencies {
		if !isValidKey(dependency.Name) || dependency.Version < 1 {
			return fmt.Errorf("packs: dependency %q needs a pack name and a positive version", dependency.Name)
		}
		if dependency.Name == m.Name {
			return fmt.Errorf("packs: pack %q cannot depend on itself", m.Name)
		}
		if requires[dependency.Name] {
			return fmt.Errorf("packs: duplicate dependency on pack %q", dependency.Name)
		}
		requires[dependency.Name] = true
	}
	for _, from := range m.UpgradeFrom {
		if from < 1 || from >= m.Version {
			return fmt.Errorf("packs: version %d cannot upgrade from version %d", m.Version, from)
		}
	}
	return nil
}

// CanonicalBytes is the one byte sequence a manifest is hashed and signed as:
// its JSON with object keys sorted and no insignificant whitespace. Two
// documents that differ only in key order or spacing are the same manifest.
func (m Manifest) CanonicalBytes() ([]byte, error) {
	encoded, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("packs: encode manifest: %w", err)
	}
	var generic any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&generic); err != nil {
		return nil, fmt.Errorf("packs: canonicalize manifest: %w", err)
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(generic); err != nil {
		return nil, fmt.Errorf("packs: canonicalize manifest: %w", err)
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

// Digest is the SHA-256 of the canonical bytes, in hex.
func (m Manifest) Digest() (string, error) {
	canonical, err := m.CanonicalBytes()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// signingPrefix domain-separates a pack signature from any other message the
// same key might sign.
const signingPrefix = "intraktible-pack-v1\n"

// SigningMessage is what a publisher signs for this manifest.
func (m Manifest) SigningMessage() ([]byte, error) {
	canonical, err := m.CanonicalBytes()
	if err != nil {
		return nil, err
	}
	return append([]byte(signingPrefix), canonical...), nil
}

// Signed is a manifest with a publisher's signature over it: the document a
// publisher distributes and a workspace registers.
type Signed struct {
	Manifest  json.RawMessage `json:"manifest"`
	Publisher string          `json:"publisher"`
	Signature string          `json:"signature"`
}

// Sign produces the signed document for a manifest.
func Sign(manifest Manifest, publisher string, key ed25519.PrivateKey) (Signed, error) {
	if err := manifest.Validate(); err != nil {
		return Signed{}, err
	}
	if err := CheckPublisher(publisher); err != nil {
		return Signed{}, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return Signed{}, errors.New("packs: the signing key is not an Ed25519 private key")
	}
	message, err := manifest.SigningMessage()
	if err != nil {
		return Signed{}, err
	}
	canonical, err := manifest.CanonicalBytes()
	if err != nil {
		return Signed{}, err
	}
	return Signed{
		Manifest: canonical, Publisher: publisher,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, message)),
	}, nil
}

// CheckPublisher reports whether a publisher name is well formed.
func CheckPublisher(publisher string) error {
	if !isValidKey(publisher) {
		return fmt.Errorf("packs: publisher name %q must be 2-64 lowercase letters, digits, and dashes", publisher)
	}
	return nil
}

// ErrUntrusted is returned when a pack cannot be traced to a trusted key.
var ErrUntrusted = errors.New("packs: the pack is not signed by a trusted publisher")

// TrustStore is the set of publisher keys the operator trusts. It is fixed
// when the process starts: nothing reachable through the API adds a key.
type TrustStore struct {
	keys map[string]ed25519.PublicKey
}

// ParseTrustStore reads the operator's configuration: comma-separated
// publisher=key pairs, each key a base64 Ed25519 public key. Empty trusts no
// publisher. Anything malformed is an error, never a skipped entry.
func ParseTrustStore(config string) (TrustStore, error) {
	store := TrustStore{keys: map[string]ed25519.PublicKey{}}
	if strings.TrimSpace(config) == "" {
		return store, nil
	}
	for _, entry := range strings.Split(config, ",") {
		publisher, encoded, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok {
			return TrustStore{}, fmt.Errorf("packs: trusted publisher entry %q is not publisher=key", entry)
		}
		publisher = strings.TrimSpace(publisher)
		if err := CheckPublisher(publisher); err != nil {
			return TrustStore{}, err
		}
		if _, dup := store.keys[publisher]; dup {
			return TrustStore{}, fmt.Errorf("packs: trusted publisher %q is configured twice", publisher)
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil || len(key) != ed25519.PublicKeySize {
			return TrustStore{}, fmt.Errorf("packs: trusted publisher %q does not have a base64 Ed25519 public key", publisher)
		}
		store.keys[publisher] = key
	}
	return store, nil
}

// TrustedPublisher is a configured publisher, for display.
type TrustedPublisher struct {
	Publisher string `json:"publisher"`
	// Fingerprint is the SHA-256 of the public key, in hex.
	Fingerprint string `json:"fingerprint"`
}

// Publishers lists the configured publishers, sorted by name.
func (t TrustStore) Publishers() []TrustedPublisher {
	out := make([]TrustedPublisher, 0, len(t.keys))
	for publisher, key := range t.keys {
		sum := sha256.Sum256(key)
		out = append(out, TrustedPublisher{Publisher: publisher, Fingerprint: hex.EncodeToString(sum[:])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Publisher < out[j].Publisher })
	return out
}

// Verify checks a signed document against the trusted keys and returns the
// manifest it covers. The publisher must be configured and the signature must
// verify over the manifest's canonical bytes; either failing is ErrUntrusted.
func (t TrustStore) Verify(signed Signed) (Manifest, error) {
	manifest, err := DecodeManifest(signed.Manifest)
	if err != nil {
		return Manifest{}, err
	}
	key, ok := t.keys[signed.Publisher]
	if !ok {
		return Manifest{}, fmt.Errorf("%w: publisher %q is not configured as trusted", ErrUntrusted, signed.Publisher)
	}
	signature, err := base64.StdEncoding.DecodeString(signed.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return Manifest{}, fmt.Errorf("%w: the signature is not a base64 Ed25519 signature", ErrUntrusted)
	}
	message, err := manifest.SigningMessage()
	if err != nil {
		return Manifest{}, err
	}
	if !ed25519.Verify(key, message, signature) {
		return Manifest{}, fmt.Errorf("%w: the signature does not verify against the key of publisher %q", ErrUntrusted, signed.Publisher)
	}
	return manifest, nil
}

// isValidKey is the slug rule: lowercase alphanumerics and dashes.
func isValidKey(key string) bool {
	if len(key) < 2 || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
