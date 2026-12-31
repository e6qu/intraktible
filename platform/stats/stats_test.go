// SPDX-License-Identifier: AGPL-3.0-or-later

package stats

import (
	"math"
	"testing"
)

func TestChiSquareQuantileMeetsTheApproximationWhereTheTableEnds(t *testing.T) {
	// Published 95th percentiles, including two past the table.
	for degrees, want := range map[int]float64{1: 3.841, 2: 5.991, 5: 11.070, 9: 16.919, 10: 18.307, 20: 31.410} {
		got := chiSquareQuantile95(degrees)
		if math.Abs(got-want)/want > 0.005 {
			t.Errorf("95th percentile at %d degrees = %v, want %v", degrees, got, want)
		}
	}
}

func TestStabilityNoiseRefusesSamplesTooSmallToJudge(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		groups, base, current int
	}{
		{"one group", 1, 1000, 1000},
		{"a window of nine over ten groups", 10, 52, 9},
		{"a baseline of six", 2, 6, 500},
		{"one short of five a group", 4, 200, 19},
	} {
		if noise, ok := StabilityNoise(tc.groups, tc.base, tc.current); ok {
			t.Errorf("%s: judged, with a noise level of %v", tc.name, noise)
		}
	}
	if _, ok := StabilityNoise(4, 200, 20); !ok {
		t.Error("five observations a group should be enough to judge")
	}
	// More observations leave less to chance.
	small, _ := StabilityNoise(10, 100, 100)
	large, _ := StabilityNoise(10, 10000, 10000)
	if !(large < small) || large > 0.01 || small < 0.25 {
		t.Errorf("noise at 100 a side = %v, at 10000 a side = %v", small, large)
	}
}

func TestStabilityGroupsFitTheSmallerSample(t *testing.T) {
	for _, tc := range []struct{ limit, base, current, want int }{
		{10, 1500, 1500, 10},
		{10, 1500, 23, 4},
		{10, 12, 1500, 2},
		{10, 3, 3, 2}, // never fewer than two; StabilityNoise then refuses to judge
		{3, 1500, 1500, 3},
	} {
		if got := StabilityGroups(tc.limit, tc.base, tc.current); got != tc.want {
			t.Errorf("groups(limit %d, %d vs %d) = %d, want %d", tc.limit, tc.base, tc.current, got, tc.want)
		}
	}
}

// Two samples drawn from one population should exceed the noise level about one
// time in twenty. This checks the level against simulation instead of taking the
// formula on trust.
func TestStabilityNoiseIsExceededByChanceAboutOneTimeInTwenty(t *testing.T) {
	state := uint64(2026)
	draw := func() float64 {
		state = state*6364136223846793005 + 1442695040888963407
		return float64(state>>11) / float64(1<<53)
	}
	for _, tc := range []struct{ groups, base, current int }{
		{10, 500, 300},
		{4, 200, 25},
		{2, 1000, 40},
	} {
		noise, ok := StabilityNoise(tc.groups, tc.base, tc.current)
		if !ok {
			t.Fatalf("%+v cannot be judged", tc)
		}
		sample := func(n int) []int {
			counts := make([]int, tc.groups)
			for i := 0; i < n; i++ {
				counts[int(draw()*float64(tc.groups))]++
			}
			return counts
		}
		const trials = 4000
		exceeded := 0
		for trial := 0; trial < trials; trial++ {
			base, current := sample(tc.base), sample(tc.current)
			index := 0.0
			for g := range base {
				b := math.Max(float64(base[g])/float64(tc.base), 1e-4)
				c := math.Max(float64(current[g])/float64(tc.current), 1e-4)
				index += (c - b) * math.Log(c/b)
			}
			if index > noise {
				exceeded++
			}
		}
		rate := float64(exceeded) / trials
		t.Logf("%d groups, %d against %d: noise level %.4f exceeded in %.1f%% of trials",
			tc.groups, tc.base, tc.current, noise, 100*rate)
		if rate < 0.02 || rate > 0.09 {
			t.Errorf("%+v: exceeded by chance in %.1f%% of trials, want about 5%%", tc, 100*rate)
		}
	}
}
