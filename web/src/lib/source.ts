// SPDX-License-Identifier: AGPL-3.0-or-later
// The license's source offer. Like the readiness probe in poll.ts, /source is a
// public operational endpoint of the backend rather than part of the /v1 data
// plane, so its client lives here and not in api.ts.

// SourceOffer is where the source of the running build can be obtained.
export interface SourceOffer {
  service: string;
  license: string;
  repository: string;
  /** The commit the build was made from, or "unknown". */
  revision: string;
  /** True when the build included uncommitted changes. */
  modified: boolean;
  source_url: string;
}

export async function getSourceOffer(fetcher: typeof fetch = fetch): Promise<SourceOffer> {
  const response = await fetcher('/source');
  if (!response.ok) throw new Error(`GET /source: ${response.status}`);
  const offer = (await response.json()) as Partial<SourceOffer>;
  if (!offer.license || !offer.revision || !offer.source_url) {
    throw new Error('GET /source: the response is not a source offer');
  }
  return offer as SourceOffer;
}
