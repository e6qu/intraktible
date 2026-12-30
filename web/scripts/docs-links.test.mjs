// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, it, expect } from 'vitest';
import { rewriteHref, rewriteLinks } from './docs-links.mjs';

const files = new Set([
  'README.md',
  'PLAN.md',
  'docs/EXECUTION.md',
  'docs/DEPLOY.md',
  'platform/README.md'
]);
const directories = new Set(['docs', 'deploy', 'platform']);
const site = {
  pages: new Map([
    ['README.md', 'index'],
    ['docs/EXECUTION.md', 'execution']
  ]),
  repository: 'https://github.com/e6qu/intraktible',
  kind: (path) => (files.has(path) ? 'file' : directories.has(path) ? 'directory' : undefined)
};

describe('rewriteHref', () => {
  it('points a link to a published page at its rendered page, keeping the anchor', () => {
    expect(rewriteHref('docs/EXECUTION.md#replay', 'README.md', site)).toBe(
      'execution.html#replay'
    );
    expect(rewriteHref('../README.md', 'docs/EXECUTION.md', site)).toBe('index.html');
    expect(rewriteHref('EXECUTION.md', 'docs/DEPLOY.md', site)).toBe('execution.html');
  });

  it('points a link to an unpublished file at the repository', () => {
    expect(rewriteHref('PLAN.md#3-architecture', 'README.md', site)).toBe(
      'https://github.com/e6qu/intraktible/blob/main/PLAN.md#3-architecture'
    );
    expect(rewriteHref('DEPLOY.md', 'docs/EXECUTION.md', site)).toBe(
      'https://github.com/e6qu/intraktible/blob/main/docs/DEPLOY.md'
    );
  });

  it('does not mistake another README for the landing page', () => {
    expect(rewriteHref('platform/README.md', 'README.md', site)).toBe(
      'https://github.com/e6qu/intraktible/blob/main/platform/README.md'
    );
  });

  it('points a link to a directory at the repository tree', () => {
    expect(rewriteHref('deploy/', 'README.md', site)).toBe(
      'https://github.com/e6qu/intraktible/tree/main/deploy'
    );
  });

  it('leaves external, mail, anchor and site-absolute links alone', () => {
    for (const href of ['https://example.test/a.md', 'mailto:a@example.test', '#top', '/docs/x']) {
      expect(rewriteHref(href, 'README.md', site)).toBe(href);
    }
  });

  it('refuses a link to a file that does not exist', () => {
    expect(() => rewriteHref('docs/GONE.md', 'README.md', site)).toThrow(
      'README.md: link "docs/GONE.md" points at docs/GONE.md, which does not exist'
    );
  });

  it('refuses a link that leaves the repository', () => {
    expect(() => rewriteHref('../specs/overview.md', 'README.md', site)).toThrow(
      'points outside the repository'
    );
  });
});

describe('rewriteLinks', () => {
  it('rewrites every href in the rendered page', () => {
    const html = '<a href="PLAN.md">plan</a> <a href="docs/EXECUTION.md">run</a>';
    expect(rewriteLinks(html, 'README.md', site)).toBe(
      '<a href="https://github.com/e6qu/intraktible/blob/main/PLAN.md">plan</a> <a href="execution.html">run</a>'
    );
  });
});
