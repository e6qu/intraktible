// SPDX-License-Identifier: AGPL-3.0-or-later

// Signing in and out, and who the caller is.

import { accessRefusal } from '../access';
import { apiError, errorOrStatus, recordingFetch } from './core';

export interface Identity {
  org: string;
  workspace: string;
  actor: string;
  username?: string;
  email?: string;
  role?: string; // viewer|operator|editor|approver|admin — present from /v1/me
  scope?: string;
}

// login exchanges an API key for a session cookie (set by the server).
export async function login(
  apiKey: string,
  fetcher: typeof fetch = recordingFetch
): Promise<Identity> {
  const res = await fetcher('/v1/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ api_key: apiKey })
  });
  if (!res.ok) {
    // A refused sign-in is about the credential offered, not about the session
    // the app is running under, so it is thrown to the caller and not shared
    // as the app's access refusal.
    throw await apiError(res, 'POST /v1/login');
  }
  accessRefusal.set(null);
  return (await res.json()) as Identity;
}

// logout revokes the current application session and returns the server-built
// RP-Initiated Logout URL for an SSO session, if the provider advertises one.
export async function logout(fetcher: typeof fetch = recordingFetch): Promise<string> {
  const res = await fetcher('/v1/logout', {
    method: 'POST',
    headers: { 'X-Requested-With': 'intraktible' }
  });
  if (!res.ok) {
    return errorOrStatus(res, 'POST /v1/logout');
  }
  const body = (await res.json()) as { logout_url?: unknown };
  if (typeof body.logout_url !== 'string') {
    throw new Error('POST /v1/logout returned an invalid logout_url');
  }
  return body.logout_url;
}

// listSsoProviders returns the configured OIDC providers (e.g. ["google","aws"])
// so the login page can offer a "Sign in with …" button for each. A successful
// empty list means OIDC is not configured; an unavailable or malformed discovery
// response is an error, because treating it as empty would expose a different
// sign-in method during an identity-service outage.
export async function listSsoProviders(fetcher: typeof fetch = recordingFetch): Promise<string[]> {
  const res = await fetcher('/v1/auth/oidc/providers');
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/auth/oidc/providers');
  }
  return providerNames(await res.json(), 'GET /v1/auth/oidc/providers');
}

// listSamlProviders returns the configured SAML providers, mirroring
// listSsoProviders. A successful empty list means SAML is not configured.
export async function listSamlProviders(fetcher: typeof fetch = recordingFetch): Promise<string[]> {
  const res = await fetcher('/v1/auth/saml/providers');
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/auth/saml/providers');
  }
  return providerNames(await res.json(), 'GET /v1/auth/saml/providers');
}

function providerNames(body: unknown, endpoint: string): string[] {
  if (
    typeof body !== 'object' ||
    body === null ||
    !('providers' in body) ||
    !Array.isArray(body.providers) ||
    !body.providers.every((provider) => typeof provider === 'string' && provider.length > 0)
  ) {
    throw new Error(`${endpoint} returned an invalid provider list`);
  }
  return body.providers;
}

// currentUser returns the signed-in identity from the session cookie, or null
// when there is no valid session.
export async function currentUser(
  fetcher: typeof fetch = recordingFetch
): Promise<Identity | null> {
  const res = await fetcher('/v1/me');
  if (res.status === 401) {
    return null;
  }
  if (!res.ok) {
    return errorOrStatus(res, 'GET /v1/me');
  }
  return (await res.json()) as Identity;
}

// --- Experiments, business outcomes, and durable population jobs ----------------
