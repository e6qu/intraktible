// SPDX-License-Identifier: AGPL-3.0-or-later
// Link rewriting for the docs site. The site publishes a chosen set of the
// repository's Markdown files; everything else they link to is still in the
// repository, so a relative link resolves to one of three things:
//
//   a published page          → that page's .html
//   another file or directory → its URL in the repository
//   nothing                   → an error: a link to a file that is not there
//                               must fail the build, not ship
import { posix } from 'node:path';

// rewriteHref returns the href to publish for a link written in the Markdown
// file `from` (a repository-relative path). `site` is:
//   pages       published files: repository path → page slug
//   repository  the repository's web URL
//   kind(path)  'file', 'directory', or undefined for a path that does not exist
export function rewriteHref(href, from, site) {
  // External, mail, same-page and site-absolute links are already final.
  if (/^([a-z][a-z0-9+.-]*:|#|\/)/i.test(href)) return href;
  const cut = href.search(/[?#]/);
  const target = cut < 0 ? href : href.slice(0, cut);
  const suffix = cut < 0 ? '' : href.slice(cut);
  const path = posix.normalize(posix.join(posix.dirname(from), target)).replace(/\/$/, '');
  if (path === '..' || path.startsWith('../')) {
    throw new Error(`${from}: link "${href}" points outside the repository`);
  }
  const slug = site.pages.get(path);
  if (slug !== undefined) return `${slug}.html${suffix}`;
  const kind = site.kind(path === '.' ? '' : path);
  if (kind === undefined) {
    throw new Error(`${from}: link "${href}" points at ${path}, which does not exist`);
  }
  const view = kind === 'directory' ? 'tree' : 'blob';
  return `${site.repository}/${view}/main/${path === '.' ? '' : path}${suffix}`;
}

// rewriteLinks applies rewriteHref to every href in rendered HTML.
export function rewriteLinks(html, from, site) {
  return html.replace(/href="([^"]+)"/g, (_, href) => `href="${rewriteHref(href, from, site)}"`);
}
