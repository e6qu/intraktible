// SPDX-License-Identifier: AGPL-3.0-or-later

// Package stats holds shared statistical primitives used across components.
package stats

import "math"

// Wilson returns the 95% Wilson score confidence interval for a binomial
// proportion; an empty sample yields the zero interval.
func Wilson(successes, total int) (lower, upper float64) {
	if total == 0 {
		return 0, 0
	}
	const z = 1.959963984540054
	n := float64(total)
	p := float64(successes) / n
	denominator := 1 + z*z/n
	center := (p + z*z/(2*n)) / denominator
	margin := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n)) / denominator
	return math.Max(0, center-margin), math.Min(1, center+margin)
}

// chiSquare95 is the 95th percentile of the chi-square distribution for one to
// nine degrees of freedom.
var chiSquare95 = [...]float64{
	3.841458820694124, 5.991464547107979, 7.814727903251179,
	9.487729036781154, 11.070497693516351, 12.591587243743977,
	14.067140449340169, 15.507313055865453, 16.918977604620448,
}

// chiSquareQuantile95 is the 95th percentile of the chi-square distribution: exact
// to the table's precision up to nine degrees of freedom, and the Wilson–Hilferty
// approximation beyond (within half a percent from ten up).
func chiSquareQuantile95(degrees int) float64 {
	if degrees <= len(chiSquare95) {
		return chiSquare95[degrees-1]
	}
	const z = 1.6448536269514722
	d := float64(degrees)
	cube := 1 - 2/(9*d) + z*math.Sqrt(2/(9*d))
	return d * cube * cube * cube
}

// stabilityMinPerGroup is how many observations a group the smaller sample needs
// before the chi-square reading of the index holds. Below it a group is empty by
// chance often enough that the index says more about the sample than the
// population.
const stabilityMinPerGroup = 5

// StabilityNoise is the population stability index two samples of these sizes reach
// one time in twenty when they come from the same population cut into this many
// groups. An index at or under it is what sampling alone produces; it is not
// evidence of a shift, however large the number.
//
// For two samples of sizes N and M from one distribution over B groups, the index
// times NM/(N+M) is approximately chi-square with B−1 degrees of freedom (Yurdakul
// and Naranjo, "Statistical properties of the population stability index", Journal
// of Risk Model Validation, 2020).
//
// ok is false when the comparison cannot be judged at all: fewer than two groups,
// or a sample too small to put about five observations in each.
func StabilityNoise(groups, base, current int) (noise float64, ok bool) {
	smaller := base
	if current < smaller {
		smaller = current
	}
	if groups < 2 || smaller < stabilityMinPerGroup*groups {
		return 0, false
	}
	return chiSquareQuantile95(groups-1) * (1/float64(base) + 1/float64(current)), true
}

// StabilityGroups is the most groups, up to limit and never fewer than two, that
// samples of these sizes can be cut into and still be judged by StabilityNoise.
func StabilityGroups(limit, base, current int) int {
	smaller := base
	if current < smaller {
		smaller = current
	}
	groups := smaller / stabilityMinPerGroup
	if groups > limit {
		groups = limit
	}
	if groups < 2 {
		groups = 2
	}
	return groups
}
