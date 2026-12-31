// SPDX-License-Identifier: AGPL-3.0-or-later
// The pack publisher the end-to-end backend trusts. Playwright evaluates its
// config once per worker, so the key pair is derived from a fixed string: the
// config (which hands the server the public half) and the specs (which sign
// with the private half) arrive at the same key.
import { createHash, createPrivateKey, createPublicKey } from 'node:crypto';

export const PACK_PUBLISHER = 'e2e-publisher';

function seedOf(label: string): Buffer {
  return createHash('sha256').update(label).digest();
}

// publicKeyOf derives the base64 Ed25519 public key of a 32-byte seed.
function publicKeyOf(seed: Buffer): string {
  // PKCS#8 for Ed25519 is this fixed header followed by the seed.
  const pkcs8 = Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'), seed]);
  const spki = createPublicKey(
    createPrivateKey({ key: pkcs8, format: 'der', type: 'pkcs8' })
  ).export({ format: 'der', type: 'spki' });
  return spki.subarray(spki.length - 32).toString('base64');
}

const TRUSTED_SEED = seedOf('intraktible end-to-end pack publisher');

// The private key file contents `intraktible packs sign --key` reads.
export const PACK_PUBLISHER_KEY_FILE = TRUSTED_SEED.toString('base64') + '\n';

// A well-formed key the backend was never told about.
export const UNTRUSTED_KEY_FILE = seedOf('a stranger').toString('base64') + '\n';

// The value of INTRAKTIBLE_PACK_PUBLISHER_KEYS for the end-to-end backend.
export const PACK_PUBLISHER_KEYS = `${PACK_PUBLISHER}=${publicKeyOf(TRUSTED_SEED)}`;
