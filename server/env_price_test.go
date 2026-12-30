// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"strings"
	"testing"
)

func TestComputeUnitPriceFromEnv(t *testing.T) {
	const name = "INTRAKTIBLE_MODELING_COMPUTE_UNIT_USD"

	t.Setenv(name, "")
	if _, priced, err := computeUnitPriceFromEnv(); err != nil || priced {
		t.Fatalf("unset: priced = %v, err = %v; want no price and no error", priced, err)
	}

	t.Setenv(name, " 0.002 ")
	price, priced, err := computeUnitPriceFromEnv()
	if err != nil || !priced || price != 0.002 {
		t.Fatalf("0.002: price = %v, priced = %v, err = %v", price, priced, err)
	}

	// A free unit is a price the operator stated, not an absent one.
	t.Setenv(name, "0")
	if price, priced, err := computeUnitPriceFromEnv(); err != nil || !priced || price != 0 {
		t.Fatalf("0: price = %v, priced = %v, err = %v", price, priced, err)
	}

	for _, bad := range []string{"cheap", "-1", "NaN", "+Inf"} {
		t.Setenv(name, bad)
		if _, _, err := computeUnitPriceFromEnv(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%q: err = %v, want a refusal naming %s", bad, err, name)
		}
	}
}
