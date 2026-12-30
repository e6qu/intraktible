// SPDX-License-Identifier: AGPL-3.0-or-later
import { execFileSync } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { test, expect, type APIRequestContext, type TestInfo } from '@playwright/test';
import { PACK_PUBLISHER, PACK_PUBLISHER_KEY_FILE, UNTRUSTED_KEY_FILE } from './pack-publisher';

const KEY = 'dev-sandbox-key';
// The binary the backend under test was started from.
const CLI = fileURLToPath(new URL('../../bin/intraktible-e2e', import.meta.url));

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
});

// A manifest shipping one flow: score = `points` when amount is above 100.
function manifest(name: string, slug: string, version: number, points: number) {
  return {
    format_version: 'intraktible.pack/v1',
    name,
    version,
    title: `E2E scoring pack ${name}`,
    description: 'Scores an amount.',
    artifacts: [
      {
        kind: 'flow',
        id: slug,
        content: {
          format_version: 'intraktible.authoring/v1',
          kind: 'flow',
          slug,
          name: `Score ${slug}`,
          graph: {
            nodes: [
              { id: 'in', type: 'input' },
              {
                id: 'score',
                type: 'scorecard',
                config: { output: 'score', factors: [{ when: 'amount > 100', weight: points }] }
              },
              { id: 'out', type: 'output', config: { fields: ['score'] } }
            ],
            edges: [
              { from: 'in', to: 'score' },
              { from: 'score', to: 'out' }
            ]
          }
        }
      }
    ],
    ...(version > 1 ? { upgrade_from: [version - 1] } : {})
  };
}

// sign runs the publisher's own tool: `intraktible packs sign`.
function sign(info: TestInfo, document: unknown, keyFileContents: string): string {
  const stamp = Math.random().toString(36).slice(2, 8);
  const keyFile = info.outputPath(`publisher-${stamp}.key`);
  const manifestFile = info.outputPath(`manifest-${stamp}.json`);
  // Both paths are inside this test's own output directory.
  // eslint-disable-next-line security/detect-non-literal-fs-filename
  writeFileSync(keyFile, keyFileContents, { mode: 0o600 });
  // eslint-disable-next-line security/detect-non-literal-fs-filename
  writeFileSync(manifestFile, JSON.stringify(document));
  return execFileSync(
    CLI,
    ['packs', 'sign', '--publisher', PACK_PUBLISHER, '--key', keyFile, '--manifest', manifestFile],
    { encoding: 'utf8' }
  );
}

async function decide(request: APIRequestContext, slug: string) {
  return request.post(`/v1/flows/${slug}/sandbox/decide`, {
    headers: { 'X-Api-Key': KEY },
    data: { data: { amount: 500 } }
  });
}

// approveAndPublish acts as a second person: the installer cannot review
// their own proposal.
async function approveAndPublish(request: APIRequestContext, changeSetID: string) {
  const created = await request.post('/v1/api-keys', {
    headers: { 'X-Api-Key': KEY },
    data: {
      name: `pack-checker-${changeSetID}`,
      actor: `pack-checker-${changeSetID}`,
      role: 'approver',
      scope: '*'
    }
  });
  expect(created.ok()).toBeTruthy();
  const checker = { 'X-Api-Key': (await created.json()).secret as string };

  const own = await request.post(`/v1/authoring/changesets/${changeSetID}/review`, {
    headers: { 'X-Api-Key': KEY },
    data: { decision: 'approve', reason: 'my own' }
  });
  expect(own.ok(), 'the installer approved their own proposal').toBeFalsy();

  await expect(async () => {
    const review = await request.post(`/v1/authoring/changesets/${changeSetID}/review`, {
      headers: checker,
      data: { decision: 'approve', reason: 'reviewed' }
    });
    expect(review.ok(), await review.text()).toBeTruthy();
  }).toPass({ timeout: 10_000 });
  await expect(async () => {
    const publish = await request.post(`/v1/authoring/changesets/${changeSetID}/publish`, {
      headers: checker
    });
    expect(publish.ok(), await publish.text()).toBeTruthy();
  }).toPass({ timeout: 10_000 });
}

test('a published pack is registered, installed through review, upgraded, and retired', async ({
  page,
  request
}, info) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const name = `e2e-pack-${suffix}`;
  const slug = `e2e-pack-flow-${suffix}`;

  await page.goto('/packs');
  await expect(page.getByRole('heading', { name: 'Solution packs' })).toBeVisible();
  await expect(page.getByTestId('pack-publishers')).toContainText(PACK_PUBLISHER);
  const document = page.getByLabel('Signed pack document');
  const register = page.getByRole('button', { name: 'Register pack' });
  const row = page.getByTestId('pack-row').filter({ hasText: name });

  // A document signed by a key the operator never configured registers nothing.
  await document.fill(sign(info, manifest(name, slug, 1, 10), UNTRUSTED_KEY_FILE));
  await register.click();
  await expect(page.getByRole('alert').filter({ hasText: 'signature' })).toBeVisible();
  expect((await request.get(`/v1/packs/${name}`, { headers: { 'X-Api-Key': KEY } })).status()).toBe(
    404
  );

  // The same manifest signed by the trusted publisher does.
  await document.fill(sign(info, manifest(name, slug, 1, 10), PACK_PUBLISHER_KEY_FILE));
  await register.click();
  await expect(row).toBeVisible();
  await expect(row.getByTestId('pack-installed')).toHaveText('not installed');
  await expect(row).toContainText(`signature of ${PACK_PUBLISHER}`);

  // The plan says what installing would propose; installing opens a changeset.
  await row.getByRole('button', { name: 'Install v1…' }).click();
  await expect(row.getByTestId('pack-plan-flow')).toContainText('a new flow');
  await row.getByTestId('pack-plan').getByRole('button', { name: 'Install v1' }).click();
  await expect(row.getByTestId('pack-installed')).toHaveText('installed v1');
  await expect(row.getByTestId('pack-change-state')).toHaveText('in review');

  // Installed is not live: nothing is published until someone else reviews it.
  expect((await decide(request, slug)).ok()).toBeFalsy();
  const status = await (
    await request.get(`/v1/packs/${name}`, { headers: { 'X-Api-Key': KEY } })
  ).json();
  await approveAndPublish(request, status.changes[0].changeset_id as string);
  await expect(async () => {
    const decided = await decide(request, slug);
    expect(decided.ok(), await decided.text()).toBeTruthy();
    expect((await decided.json()).data.score).toBe(10);
  }).toPass({ timeout: 10_000 });
  await page.getByRole('button', { name: 'Reload' }).click();
  await expect(row.getByTestId('pack-change-state')).toHaveText('published as v1');
  // The change links to the flow it produced.
  await expect
    .poll(() =>
      row.getByTestId('pack-change').getByRole('link', { name: slug }).getAttribute('href')
    )
    .toContain(`/engine/${status.changes[0].flow_id as string}`);

  // Version 2 changes the scorecard. Its plan shows that one difference.
  await document.fill(sign(info, manifest(name, slug, 2, 30), PACK_PUBLISHER_KEY_FILE));
  await register.click();
  await row.getByRole('button', { name: 'Upgrade to v2…' }).click();
  const planned = row.getByTestId('pack-plan-flow');
  await expect(planned).toContainText('1 change against published v1');
  await expect(planned).toContainText('node changed: score');
  await expect(row.getByTestId('pack-plan-drift')).toHaveCount(0);
  await row.getByTestId('pack-plan').getByRole('button', { name: 'Upgrade to v2' }).click();
  await expect(row.getByTestId('pack-installed')).toHaveText('installed v2');
  await expect(row.getByTestId('pack-change-state')).toHaveText('in review');
  // Until the upgrade is reviewed the workspace runs what it ran.
  expect((await (await decide(request, slug)).json()).data.score).toBe(10);

  // Retiring stops tracking the pack and leaves its flow deciding.
  await row.getByRole('button', { name: 'Retire' }).click();
  const retire = row.getByTestId('pack-retire-form');
  await expect(retire.getByRole('button', { name: 'Confirm retire' })).toBeDisabled();
  await retire.getByLabel('Reason').fill('no longer tracked');
  await retire.getByRole('button', { name: 'Confirm retire' }).click();
  await expect(row.getByTestId('pack-installed')).toHaveText('not installed');
  expect((await (await decide(request, slug)).json()).data.score).toBe(10);
});

// The catalog is what the server ships, not a list this page keeps.
test('the first-party catalog lists the reference pack', async ({ page, request }) => {
  const listed = await (
    await request.get('/v1/pack-catalog', { headers: { 'X-Api-Key': KEY } })
  ).json();
  const names = (listed.packs as { name: string }[]).map((p) => p.name);
  expect(names).toContain('credit-policy-starter');

  await page.goto('/packs');
  const catalog = page.getByTestId('pack-catalog');
  for (const name of names) {
    await expect(catalog.getByTestId(`catalog-pack-${name}`)).toBeVisible();
  }
  await expect(catalog.getByTestId('catalog-pack-credit-policy-starter')).toContainText(
    'scorecard'
  );

  // The builder no longer keeps its own gallery; it points here.
  await page.goto('/engine');
  await page
    .getByTestId('packs-link')
    .getByRole('link', { name: 'Install a solution pack' })
    .click();
  await expect(page).toHaveURL(/\/packs$/);
});
