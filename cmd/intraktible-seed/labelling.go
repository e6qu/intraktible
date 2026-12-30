// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/e6qu/intraktible/platform/ai"
	"github.com/e6qu/intraktible/platform/eventlog"
)

// realVendors are names that must not appear anywhere in the seeded history:
// no model produced any of it, so no vendor or product may be credited with it.
var realVendors = []string{"anthropic", "claude", "openai", "gpt-", "gemini", "mistral", "llama"}

// unlabelledAI returns every place the seeded history presents AI output as
// anything but simulated: a provider other than ai.SimulatedProvider or a model
// name without the simulated prefix on the agents stream, and a real vendor's
// name in any string of any event.
func unlabelledAI(events []eventlog.Envelope) ([]string, error) {
	var found []string
	for _, e := range events {
		var payload any
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			return nil, fmt.Errorf("decode %s seq %d: %w", e.Type, e.Seq, err)
		}
		where := fmt.Sprintf("%s seq %d", e.Type, e.Seq)
		walkStrings(payload, "", func(path, key, value string) {
			lower := strings.ToLower(value)
			for _, vendor := range realVendors {
				if strings.Contains(lower, vendor) {
					found = append(found, fmt.Sprintf("%s: %s names %q", where, path, vendor))
				}
			}
			if e.Stream != "agents" || value == "" {
				return
			}
			switch key {
			case "provider":
				if value != ai.SimulatedProvider {
					found = append(found, fmt.Sprintf("%s: %s is provider %q", where, path, value))
				}
			case "model":
				if ai.SimulatedModel(value) != value {
					found = append(found, fmt.Sprintf("%s: %s is model %q", where, path, value))
				}
			}
		})
	}
	return found, nil
}

// walkStrings calls fn for every string value in a decoded JSON document, with
// its path and the object key it sits under.
func walkStrings(node any, path string, fn func(path, key, value string)) {
	switch node := node.(type) {
	case map[string]any:
		for key, child := range node {
			childPath := path + "." + key
			if value, ok := child.(string); ok {
				fn(childPath, key, value)
				continue
			}
			walkStrings(child, childPath, fn)
		}
	case []any:
		for _, child := range node {
			walkStrings(child, path+"[]", fn)
		}
	}
}
