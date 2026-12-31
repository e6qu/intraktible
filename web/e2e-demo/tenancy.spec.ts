// SPDX-License-Identifier: AGPL-3.0-or-later
// Tenant administration against the real wasm backend and the seeded tenant:
// the demo organization's quotas, its two workspaces, and its memberships are
// what the seed's event log replays to, and suspending a member in the page
// stops that member signing in — now and after a reload.
import { test, expect } from '@playwright/test';
import { DEMO_USERS, forcePersona, gotoReady, switchRole, trackPageErrors } from './helpers';

test('the seeded tenant is governed, and a member suspended in the page cannot sign in', async ({
  page
}) => {
  const errors = trackPageErrors(page);
  page.on('dialog', (dialog) => void dialog.accept('Access review.'));
  await forcePersona(page, 'builder');
  await gotoReady(page, 'tenancy');
  await switchRole(page, 'admin');
  await page.getByRole('button', { name: 'Reload' }).click();

  // An organization's administrator sees their own organization and its usage
  // against the quotas the operator set.
  const orgPanel = page.getByRole('region', { name: 'Organizations' });
  await expect(orgPanel.getByRole('heading', { name: 'demo', exact: true })).toBeVisible();
  await expect(page.getByTestId('org-usage').locator('[data-quota="Workspaces"]')).toContainText(
    '2 of 5'
  );
  await expect(
    page.getByTestId('org-usage').locator('[data-quota="Decisions this month"]')
  ).toContainText('of 20,000');

  const workspaces = page.getByRole('region', { name: 'Workspaces' });
  await expect(workspaces.locator('li.card', { hasText: 'Collections' })).toContainText('of 2,500');

  // The seeded history: a contractor suspended, a decommissioned partner revoked.
  const members = page.getByRole('region', { name: 'Memberships' });
  await expect(members.locator('tr[data-actor="noor.haddad"]')).toContainText('suspended');
  await expect(members.locator('tr[data-actor="noor.haddad"]')).toContainText(
    'Audit engagement ended'
  );
  await expect(members.locator('tr[data-actor="svc-partner"]')).toContainText('revoked');

  // Suspend the viewer in the page: her sign-in is refused, and the visitor
  // stays signed in as the administrator.
  const viewer = DEMO_USERS.viewer.actor;
  const row = members.locator(`tr[data-actor="${viewer}"]`);
  await row.getByRole('button', { name: 'Suspend' }).click();
  await expect(row).toContainText('suspended');

  const switcher = page.getByLabel('Demo user (switch acting identity)');
  await switcher.selectOption({ label: DEMO_USERS.viewer.label });
  await expect(page.getByText(`${viewer} cannot sign in`)).toBeVisible();
  await expect(switcher).toHaveValue(DEMO_USERS.admin.actor);
  await expect(page.getByTestId('access-refused')).toHaveCount(0);

  // The suspension is in the visitor's event log, so it holds across a reload:
  // the demo boots, and the cast member is shown as having no access.
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Tenant administration' })).toBeVisible();
  const option = switcher.locator(`option[value="${viewer}"]`);
  await expect(option).toBeDisabled();
  await expect(option).toContainText('no access');
  await expect(
    page.getByRole('region', { name: 'Memberships' }).locator(`tr[data-actor="${viewer}"]`)
  ).toContainText('suspended');

  expect(errors).toEqual([]);
});
