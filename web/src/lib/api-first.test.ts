// SPDX-License-Identifier: AGPL-3.0-or-later
// Enforces the API-first guarantee (see docs/API-FIRST.md): the UI is one client of
// the public /v1 API with no UI-only backdoors. These tests fail if a change adds a
// raw fetch(), a SvelteKit server route, or a non-/v1 endpoint in the API client
// (src/lib/api.ts, which re-exports the per-job modules under src/lib/api/).
//
// This test deliberately walks the source tree, so its fs paths are computed, not
// literal — the non-literal-fs lint doesn't apply to a build-time source scanner.
/* oxlint-disable security/detect-non-literal-fs-filename */
import { describe, it, expect } from 'vitest';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walk(p));
    else out.push(p);
  }
  return out;
}

const srcFiles = walk('src').filter(
  (f) => /\.(ts|svelte)$/.test(f) && !/\.(test|spec)\.ts$/.test(f)
);

const clientDir = join('src', 'lib', 'api');
const clientModules = srcFiles.filter((f) => f.startsWith(clientDir + '/'));

describe('API-first guarantee', () => {
  it('routes every network call through the API client (no raw fetch())', () => {
    // All calls go through the injected `fetcher(...)`; a literal `fetch(` is a
    // direct network call that bypasses the typed client. (`fetcher(` and the
    // default param `= fetch` have no `(` right after `fetch`, so they don't match.)
    // The one place that calls it is the client's transport, whose recording
    // fetcher is the default every client function takes.
    // src/lib/backend/ is the embedded-backend transport for the static GitHub
    // Pages build: it IS the network seam there (bridging the app's /v1 calls into
    // the wasm-hosted backend and fetching the wasm/seed assets), so it is exempt
    // from the route-through-the-client rule that governs the application code.
    const backendDir = join('src', 'lib', 'backend');
    const offenders = srcFiles.filter(
      (f) =>
        f !== join(clientDir, 'core.ts') &&
        !f.startsWith(backendDir) &&
        /[^a-zA-Z]fetch\(/.test(readFileSync(f, 'utf8'))
    );
    expect(offenders).toEqual([]);
  });

  it('has no SvelteKit server routes that could bypass the public API', () => {
    const serverRoutes = srcFiles.filter((f) =>
      /\+(page|layout)\.server\.ts$|\+server\.ts$/.test(f)
    );
    expect(serverRoutes).toEqual([]);
  });

  it('only calls /v1 endpoints from the API client', () => {
    expect(clientModules.length).toBeGreaterThan(10); // sanity: the modules were found
    const paths = clientModules.flatMap((f) =>
      [...readFileSync(f, 'utf8').matchAll(/fetcher\(\s*[`'"](\/[^`'"$]*)/g)].map((m) => m[1])
    );
    expect(paths.length).toBeGreaterThan(200); // sanity: we actually scanned the calls
    expect(paths.filter((p) => !p.startsWith('/v1'))).toEqual([]);
  });

  it('keeps the client entry point to re-exports', () => {
    // #lib/api is the one import path; what it offers lives in the modules.
    const entry = readFileSync(join('src', 'lib', 'api.ts'), 'utf8');
    expect(entry).not.toMatch(
      /fetcher\(|^(export )?(async )?function |^(export )?(const|class|interface) /m
    );
    for (const f of clientModules) {
      const name = f.slice(clientDir.length + 1).replace(/\.ts$/, '');
      expect(entry, `${name} is not re-exported`).toContain(`from './api/${name}'`);
    }
  });
});
