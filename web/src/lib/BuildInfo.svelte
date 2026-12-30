<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<!-- Shown at the bottom of every page: where to get the source of the running
     backend (the license's offer to everyone who uses it, read from /source), then
     the console's own build provenance — the short git SHA and the build time in
     UTC, injected at build time by Vite (see vite.config.ts). -->
<script lang="ts">
  import { onMount } from 'svelte';
  import { getSourceOffer, type SourceOffer } from '#lib/source';

  const sha = __APP_GIT_SHA__;

  function fmtUtc(iso: string): string {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    const p = (n: number) => String(n).padStart(2, '0');
    return `${d.getUTCFullYear()}-${p(d.getUTCMonth() + 1)}-${p(d.getUTCDate())} ${p(d.getUTCHours())}:${p(d.getUTCMinutes())} UTC`;
  }

  const built = fmtUtc(__APP_BUILD_TIME__);

  let offer = $state<SourceOffer | undefined>();
  let offerError = $state('');

  onMount(async () => {
    try {
      offer = await getSourceOffer();
    } catch (e) {
      // The offer is a licence obligation, so a failure to read it is shown, not hidden.
      offerError = e instanceof Error ? e.message : String(e);
    }
  });

  function shortRevision(revision: string): string {
    return /^[0-9a-f]{12,}$/.test(revision) ? revision.slice(0, 12) : revision;
  }
</script>

<footer class="build-info" aria-label="build information">
  {#if offer}
    <a
      class="source"
      href={offer.source_url}
      target="_blank"
      rel="noreferrer noopener"
      data-testid="source-offer"
      title="This program is free software under {offer.license}. Its source is offered to everyone who uses it."
    >
      Source code ({offer.license})
    </a>
    <span class="sep" aria-hidden="true">·</span>
    <span class="mono" data-testid="source-revision">
      {shortRevision(offer.revision)}{offer.modified ? ' + uncommitted changes' : ''}
    </span>
    <span class="sep" aria-hidden="true">·</span>
  {:else if offerError}
    <span class="offer-error" role="alert" data-testid="source-offer-error">
      Source offer unavailable: {offerError}
    </span>
    <span class="sep" aria-hidden="true">·</span>
  {/if}
  <span class="mono" title="console build">{sha}</span>
  <span class="sep" aria-hidden="true">·</span>
  <span class="mono">{built}</span>
</footer>

<style>
  .build-info {
    padding: 0.5rem 0.75rem;
    text-align: center;
    font-size: 0.7rem;
    line-height: 1.4;
    color: var(--fg-subtle);
    border-top: 1px solid var(--border);
  }
  .source {
    color: inherit;
    text-decoration: underline;
  }
  .source:hover,
  .source:focus-visible {
    color: var(--fg);
  }
  .offer-error {
    color: var(--danger);
  }
  .mono {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-variant-numeric: tabular-nums;
    user-select: text;
  }
  .sep {
    margin: 0 0.5rem;
  }
</style>
