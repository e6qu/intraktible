// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, expect, it } from 'vitest';
import type { FeatureBin } from '#lib/api';
import {
  binRange,
  binSummary,
  boundLabel,
  peakShare,
  stabilityBand,
  stabilityLabel
} from './stability';

describe('reading a stability index', () => {
  it('bands it by the conventional thresholds', () => {
    expect(stabilityBand(0)).toBe('stable');
    expect(stabilityBand(0.0999)).toBe('stable');
    expect(stabilityBand(0.1)).toBe('moderate');
    expect(stabilityBand(0.2499)).toBe('moderate');
    expect(stabilityBand(0.25)).toBe('significant');
    expect(stabilityLabel(1.3)).toBe('significant drift');
    expect(stabilityLabel(0.15)).toBe('moderate shift');
  });
});

describe('describing the groups an input was measured over', () => {
  const bins: FeatureBin[] = [
    { upper: 612.34, baseline_share: 0.1, share: 0.4 },
    { upper: 701.2, baseline_share: 0.5, share: 0.35 },
    { baseline_share: 0.4, share: 0.25 }
  ];

  it('gives the end groups no outer limit', () => {
    expect(binRange(bins, 0)).toBe('up to 612');
    expect(binRange(bins, 1)).toBe('612 to 701');
    expect(binRange(bins, 2)).toBe('above 701');
    expect(binRange([{ baseline_share: 1, share: 1 }], 0)).toBe('any value');
  });

  it('says what each group held then and holds now', () => {
    expect(binSummary(bins, 0)).toBe('up to 612: baseline 10.0%, now 40.0%');
  });

  it('writes a bound to three figures, and the grid floor as zero', () => {
    expect(boundLabel(52345.6)).toBe('52300');
    expect(boundLabel(0.03456)).toBe('0.0346');
    expect(boundLabel(1e-9)).toBe('0');
    expect(boundLabel(-1e-9)).toBe('0');
    expect(boundLabel(-41.26)).toBe('-41.3');
  });

  it('scales a row against its tallest share on either side', () => {
    expect(peakShare(bins)).toBe(0.5);
    expect(peakShare([{ baseline_share: 0, share: 0 }])).toBeGreaterThan(0);
  });
});
