// SPDX-License-Identifier: AGPL-3.0-or-later

// Reading a population stability index, and the groups of an input's values it was
// measured over.

import type { FeatureBin } from '#lib/api';

export type StabilityBand = 'stable' | 'moderate' | 'significant';

/** The conventional reading: under 0.1 stable, under 0.25 a moderate shift. */
export function stabilityBand(psi: number): StabilityBand {
  if (psi < 0.1) return 'stable';
  if (psi < 0.25) return 'moderate';
  return 'significant';
}

const BAND_LABEL: Record<StabilityBand, string> = {
  stable: 'stable',
  moderate: 'moderate shift',
  significant: 'significant drift'
};

export function stabilityLabel(psi: number): string {
  return BAND_LABEL[stabilityBand(psi)];
}

/**
 * A group's end, to three significant figures. Inputs are counted on a grid that
 * starts a hair above zero, so a group that ends there ends at zero.
 */
export function boundLabel(value: number): string {
  if (Math.abs(value) <= 1e-9) return '0';
  return String(Number(value.toPrecision(3)));
}

/** The values a group holds, in words: the end groups have no outer limit. */
export function binRange(bins: FeatureBin[], index: number): string {
  const upper = bins.at(index)?.upper;
  const lower = index > 0 ? bins.at(index - 1)?.upper : undefined;
  if (lower === undefined) return upper === undefined ? 'any value' : `up to ${boundLabel(upper)}`;
  if (upper === undefined) return `above ${boundLabel(lower)}`;
  return `${boundLabel(lower)} to ${boundLabel(upper)}`;
}

export function sharePercent(share: number): string {
  return `${(share * 100).toFixed(1)}%`;
}

/** One group's line for a tooltip or a table cell. */
export function binSummary(bins: FeatureBin[], index: number): string {
  const bin = bins.at(index);
  if (!bin) throw new Error(`no group ${index} among ${bins.length}`);
  return `${binRange(bins, index)}: baseline ${sharePercent(bin.baseline_share)}, now ${sharePercent(bin.share)}`;
}

/** The tallest share in a row of groups, to scale its bars against. At least a sliver. */
export function peakShare(bins: FeatureBin[]): number {
  return Math.max(0.0001, ...bins.flatMap((bin) => [bin.baseline_share, bin.share]));
}
