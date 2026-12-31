// SPDX-License-Identifier: AGPL-3.0-or-later

import { beforeEach, describe, expect, it } from 'vitest';
import { get } from 'svelte/store';
import { accessRefusal } from './access';
import {
  ApiError,
  isRoleForbidden,
  listMemberships,
  listOrganizations,
  listSSOBindings,
  login,
  organizationUsage,
  whenPermitted
} from './api';

function answering(status: number, body: unknown): typeof fetch {
  return async () =>
    new Response(JSON.stringify(body), {
      status,
      headers: { 'Content-Type': 'application/json' }
    });
}

describe('a refusal by the tenancy control plane', () => {
  beforeEach(() => accessRefusal.set(null));

  it('is carried with its code and shared app-wide, and is not a role restriction', async () => {
    const refused = answering(403, {
      error: 'tenancy: workspace "acme/west" is suspended',
      code: 'workspace_suspended'
    });
    const err = await listMemberships('', 'acme', 'west', refused).catch((e: unknown) => e);

    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe('workspace_suspended');
    expect(isRoleForbidden(err)).toBe(false);
    expect(get(accessRefusal)).toEqual({
      code: 'workspace_suspended',
      message: 'tenancy: workspace "acme/west" is suspended'
    });
  });

  it('is never rendered as an empty admin-only section', async () => {
    const refused = answering(403, { error: 'membership revoked', code: 'membership_revoked' });
    await expect(whenPermitted(listOrganizations('', refused), [])).rejects.toMatchObject({
      status: 403,
      code: 'membership_revoked'
    });
  });

  it('leaves a role restriction as one: no code, nothing shared, the section is absent', async () => {
    const restricted = answering(403, { error: 'requires at least the "admin" role' });
    expect(await whenPermitted(listOrganizations('', restricted), [])).toEqual([]);
    expect(get(accessRefusal)).toBeNull();
  });

  it('on a sign-in attempt is thrown to the caller and not shared as the running session’s', async () => {
    const refused = answering(403, { error: 'membership suspended', code: 'membership_suspended' });
    await expect(login('itk_other', refused)).rejects.toMatchObject({
      status: 403,
      code: 'membership_suspended'
    });
    expect(get(accessRefusal)).toBeNull();
  });

  it('is cleared by a sign-in that is admitted', async () => {
    accessRefusal.set({ code: 'workspace_suspended', message: 'suspended' });
    await login('itk_ok', answering(200, { org: 'acme', workspace: 'main', actor: 'ava' }));
    expect(get(accessRefusal)).toBeNull();
  });

  it('carries an exhausted quota as a 429 with its code and does not lock the app', async () => {
    const exhausted = answering(429, { error: 'quota exhausted', code: 'quota_exhausted' });
    const err = await organizationUsage('', 'acme', exhausted).catch((e: unknown) => e);
    expect((err as ApiError).status).toBe(429);
    expect((err as ApiError).code).toBe('quota_exhausted');
    expect(get(accessRefusal)).toBeNull();
  });
});

describe('the tenancy client', () => {
  it('reads sign-on bindings under the key the backend lists them by', async () => {
    const binding = {
      provider: 'okta',
      domain: 'acme.com',
      org_key: 'acme',
      workspace: 'main',
      default_role: 'viewer'
    };
    expect(await listSSOBindings('', answering(200, { sso_bindings: [binding] }))).toEqual([
      binding
    ]);
  });
});
