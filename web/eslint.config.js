// SPDX-License-Identifier: AGPL-3.0-or-later
import { defineConfig } from 'eslint/config';
import js from '@eslint/js';
import tseslint from 'typescript-eslint';
import svelte from 'eslint-plugin-svelte';
import security from 'eslint-plugin-security';
import globals from 'globals';

// Strict lint + JS/TS SAST for the web app. Type checking is handled separately
// by svelte-check (strict tsconfig); eslint here enforces correctness/style and,
// via eslint-plugin-security, static security analysis.
export default defineConfig(
  {
    ignores: [
      '.svelte-kit/',
      'build/',
      'node_modules/',
      'playwright-report/',
      'test-results/',
      '.pw-data/',
      // Go's vendored wasm runtime shim, copied in by `make wasm` (not our code).
      'static/wasm_exec.js'
    ]
  },
  js.configs.recommended,
  ...tseslint.configs.strict,
  ...svelte.configs['flat/recommended'],
  security.configs.recommended,
  {
    languageOptions: {
      globals: {
        ...globals.browser,
        ...globals.node,
        // Build provenance, injected by Vite `define` at build time (see vite.config.ts).
        __APP_GIT_SHA__: 'readonly',
        __APP_BUILD_TIME__: 'readonly'
      }
    },
    rules: {
      // Allow intentionally-unused identifiers prefixed with `_` (e.g. typed but
      // unused mock parameters that exist only to shape a call signature).
      '@typescript-eslint/no-unused-vars': [
        'error',
        { argsIgnorePattern: '^_', varsIgnorePattern: '^_', caughtErrorsIgnorePattern: '^_' }
      ],
      // Every in-app href and goto() goes through appHref (src/lib/paths.ts), which
      // calls SvelteKit's resolve() and also passes API, docs and external URLs
      // through untouched. The rule only recognises a direct resolve() call.
      'svelte/no-navigation-without-resolve': 'off',
      // The rule flags every `new Map/Set/URLSearchParams` in a component. Here they
      // are scratch values that never reach the template, or copies assigned back to
      // `$state` whole, so a reactive collection would add tracking nobody reads.
      'svelte/prefer-svelte-reactivity': 'off',
      // `{' '}` keeps a significant space next to a tag and `{'{'}` writes a literal
      // brace; the formatter would otherwise drop the first and the compiler rejects
      // the second.
      'svelte/no-useless-mustaches': 'off'
    }
  },
  {
    files: ['**/*.svelte'],
    languageOptions: {
      parserOptions: { parser: tseslint.parser }
    }
  }
);
