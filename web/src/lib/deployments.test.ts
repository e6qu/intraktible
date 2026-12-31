// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, it, expect } from 'vitest';
import { legacySplits } from './deployments';

describe('legacySplits', () => {
  it('lists only the environments still serving a split', () => {
    expect(
      legacySplits({
        sandbox: { version: 3 },
        staging: { version: 3, challenger_version: 2, challenger_pct: 30 },
        production: { version: 2, previous_version: 1 }
      })
    ).toEqual([{ environment: 'staging', version: 3, challenger: 2, pct: 30 }]);
  });

  it('is empty for a flow that was never deployed', () => {
    expect(legacySplits(undefined)).toEqual([]);
  });
});
