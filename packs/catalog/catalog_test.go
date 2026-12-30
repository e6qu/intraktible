// SPDX-License-Identifier: AGPL-3.0-or-later

package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/intraktible/packs/catalog"
	"github.com/e6qu/intraktible/packs/command"
)

// Every first-party flow says what a caller must send: an object input schema
// with at least one property, requiring only properties it declares. That is
// what the builder's sample input and decide-time validation are driven by.
func TestEveryFirstPartyFlowDeclaresItsInput(t *testing.T) {
	firstParty, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := firstParty.Lookup("credit-policy-starter"); !ok {
		t.Fatal("the reference pack is not in the catalog")
	}
	if _, ok := firstParty.Lookup("no-such-pack"); ok {
		t.Fatal("the catalog found a pack it does not hold")
	}
	slugs := map[string]string{}
	for _, manifest := range firstParty.All() {
		if manifest.Version != 1 || len(manifest.Dependencies) != 0 {
			t.Errorf("%s: version %d with %d dependencies", manifest.Name, manifest.Version, len(manifest.Dependencies))
		}
		flows, err := command.FlowsOf(manifest)
		if err != nil {
			t.Fatalf("%s: %v", manifest.Name, err)
		}
		for _, flow := range flows {
			// Two packs that ship the same slug would overwrite each other's flow.
			if other, taken := slugs[flow.Slug]; taken {
				t.Errorf("flow %q is shipped by both %s and %s", flow.Slug, other, manifest.Name)
			}
			slugs[flow.Slug] = manifest.Name
			var schema struct {
				Type       string                     `json:"type"`
				Properties map[string]json.RawMessage `json:"properties"`
				Required   []string                   `json:"required"`
			}
			if err := json.Unmarshal(flow.InputSchema, &schema); err != nil {
				t.Errorf("%s/%s: input schema: %v", manifest.Name, flow.Slug, err)
				continue
			}
			if schema.Type != "object" || len(schema.Properties) == 0 {
				t.Errorf("%s/%s: the input schema declares no properties", manifest.Name, flow.Slug)
			}
			for _, name := range schema.Required {
				if _, declared := schema.Properties[name]; !declared {
					t.Errorf("%s/%s: requires %q, which it does not declare", manifest.Name, flow.Slug, name)
				}
			}
		}
	}
}
