// SPDX-License-Identifier: AGPL-3.0-or-later
import { describe, it, expect, vi } from 'vitest';
import { getSourceOffer } from './source';

function fetcherReturning(status: number, body: unknown) {
  return vi.fn<typeof fetch>(() => Promise.resolve(new Response(JSON.stringify(body), { status })));
}

describe('getSourceOffer', () => {
  const offer = {
    service: 'intraktible',
    license: 'AGPL-3.0-or-later',
    repository: 'https://github.com/e6qu/intraktible',
    revision: '38fdf76a1b2c',
    modified: false,
    source_url: 'https://github.com/e6qu/intraktible/tree/38fdf76a1b2c'
  };

  it('reads the offer from /source', async () => {
    const fetcher = fetcherReturning(200, offer);
    expect(await getSourceOffer(fetcher)).toEqual(offer);
    expect(fetcher.mock.calls[0][0]).toBe('/source');
  });

  it('refuses a response that is not an offer', async () => {
    await expect(getSourceOffer(fetcherReturning(200, { status: 'ok' }))).rejects.toThrow(
      /not a source offer/
    );
  });

  it('reports a failed request with its status', async () => {
    await expect(getSourceOffer(fetcherReturning(502, {}))).rejects.toThrow(/GET \/source: 502/);
  });
});
