// SPDX-License-Identifier: AGPL-3.0-or-later
import { expect, type APIRequestContext } from '@playwright/test';

const DEV_KEY = 'dev-sandbox-key';

export type ActorRole = 'viewer' | 'operator' | 'editor' | 'approver' | 'admin';

// actorKey gives another person a place in the dev workspace and a key to act
// with: a membership at the role, then a key for that member. A key is only
// minted for a member, so the tests that need a second person (a checker for
// the maker, an author to mention the viewer) admit them the way an
// administrator would.
export async function actorKey(
  request: APIRequestContext,
  actor: string,
  role: ActorRole,
  name: string = actor
): Promise<string> {
  const headers = { 'X-Api-Key': DEV_KEY };
  const me = await request.get('/v1/me', { headers });
  expect(me.ok(), await me.text()).toBeTruthy();
  const { org, workspace } = (await me.json()) as { org: string; workspace: string };

  const granted = await request.post(`/v1/orgs/${org}/workspaces/${workspace}/memberships`, {
    headers,
    data: { actor, role }
  });
  expect(granted.status(), await granted.text()).toBe(202);
  const { seq } = (await granted.json()) as { seq: number };
  await expect
    .poll(
      async () => ((await (await request.get('/readyz')).json()) as { applied: number }).applied
    )
    .toBeGreaterThanOrEqual(seq);

  const minted = await request.post('/v1/api-keys', {
    headers,
    data: { name, actor, role, scope: '*' }
  });
  expect(minted.status(), await minted.text()).toBe(201);
  return ((await minted.json()) as { secret: string }).secret;
}
