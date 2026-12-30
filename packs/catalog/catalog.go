// SPDX-License-Identifier: AGPL-3.0-or-later

// Package catalog holds the first-party solution packs: the ones that ship
// inside the binary. A workspace registers one by name; it needs no signature
// because its bytes are the binary's own.
package catalog

import (
	"embed"
	"fmt"
	"sort"

	"github.com/e6qu/intraktible/packs/domain"
)

//go:embed manifests/*.json
var manifests embed.FS

// Catalog is the set of first-party packs, one version each.
type Catalog struct {
	byName map[string]domain.Manifest
}

// Load reads and validates every embedded manifest. A manifest that does not
// validate is a build defect and fails the load.
func Load() (Catalog, error) {
	entries, err := manifests.ReadDir("manifests")
	if err != nil {
		return Catalog{}, fmt.Errorf("packs catalog: %w", err)
	}
	catalog := Catalog{byName: make(map[string]domain.Manifest, len(entries))}
	for _, entry := range entries {
		document, err := manifests.ReadFile("manifests/" + entry.Name())
		if err != nil {
			return Catalog{}, fmt.Errorf("packs catalog: %w", err)
		}
		manifest, err := domain.DecodeManifest(document)
		if err != nil {
			return Catalog{}, fmt.Errorf("packs catalog: %s: %w", entry.Name(), err)
		}
		if entry.Name() != manifest.Name+".json" {
			return Catalog{}, fmt.Errorf("packs catalog: %s holds the pack %q", entry.Name(), manifest.Name)
		}
		catalog.byName[manifest.Name] = manifest
	}
	return catalog, nil
}

// Lookup returns the first-party pack with the name.
func (c Catalog) Lookup(name string) (domain.Manifest, bool) {
	manifest, ok := c.byName[name]
	return manifest, ok
}

// All lists the first-party packs, sorted by name.
func (c Catalog) All() []domain.Manifest {
	out := make([]domain.Manifest, 0, len(c.byName))
	for _, manifest := range c.byName {
		out = append(out, manifest)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
