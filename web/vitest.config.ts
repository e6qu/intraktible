// SPDX-License-Identifier: AGPL-3.0-or-later
import { defineConfig } from 'vitest/config';

// Unit tests for framework-agnostic logic (e.g. the API client) and for the
// build scripts. UI flows are covered by Playwright e2e, not here. `#lib/…` imports resolve through the
// package.json `imports` map, the same way the app resolves them.
export default defineConfig({
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts', 'scripts/**/*.test.mjs']
  }
});
