// SPDX-License-Identifier: AGPL-3.0-or-later
import { test, expect, type APIRequestContext } from '@playwright/test';

const KEY = 'dev-sandbox-key';
const H = { 'X-Api-Key': KEY };

test.beforeEach(async ({ page }) => {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
});

// The server under test refuses to dial loopback, so an endpoint on this
// machine is one the platform can never reach: every attempt is made and fails
// for real, without the test leaving the machine.
const UNREACHABLE = 'http://127.0.0.1:9/notices';

// declinedDecision publishes a flow whose policy declines and decides once.
async function declinedDecision(request: APIRequestContext, slug: string): Promise<string> {
  await request.put('/v1/fairlending/settings', {
    headers: H,
    data: { creditor_name: 'Delivery Bank', creditor_address: '1 Outbound Way, Test City' }
  });
  const created = await request.post('/v1/flows', {
    headers: H,
    data: { slug, name: 'Delivery journey' }
  });
  const { flow_id } = (await created.json()) as { flow_id: string };
  const published = await request.post(`/v1/flows/${flow_id}/versions`, {
    headers: H,
    data: {
      graph: {
        nodes: [
          { id: 'in', type: 'input' },
          {
            id: 'reasons',
            type: 'reason',
            config: {
              reasons: [{ when: 'score < 600', code: 'R01', description: 'Insufficient score' }]
            }
          },
          { id: 'out', type: 'output', config: { fields: ['score'] } }
        ],
        edges: [
          { from: 'in', to: 'reasons' },
          { from: 'reasons', to: 'out' }
        ]
      }
    }
  });
  expect(published.ok()).toBeTruthy();
  const policy = await request.post('/v1/policies', {
    headers: H,
    data: { name: `decline-${slug}`, flow_slug: slug }
  });
  const { policy_id } = (await policy.json()) as { policy_id: string };
  await request.post(`/v1/policies/${policy_id}/versions`, {
    headers: H,
    data: { spec: { rules: [], default: 'decline' } }
  });
  let decisionId = '';
  await expect(async () => {
    const response = await request.post(`/v1/flows/${slug}/sandbox/decide`, {
      headers: H,
      data: { data: { score: 520 } }
    });
    const body = (await response.json()) as { disposition: string; decision_id: string };
    expect(body.disposition).toBe('decline');
    decisionId = body.decision_id;
  }).toPass({ timeout: 5000 });
  return decisionId;
}

test('a notice issued through a channel is attempted, dead-lettered at its bound, and redriven', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const channel = `e2e-mail-${suffix}`;
  const decisionId = await declinedDecision(request, `e2e-delivery-${suffix}`);

  // The channel is created on the Deliveries page, with a bound of one attempt.
  await page.goto('/deliveries');
  await page.getByLabel('Channel name').fill(channel);
  await page.getByLabel('Endpoint URL').fill(UNREACHABLE);
  await page.getByLabel('Attempt limit').fill('1');
  await page.getByRole('button', { name: 'Add channel' }).click();
  const row = page.getByTestId('channel-row').filter({ hasText: channel });
  await expect(row.getByTestId('channel-stage')).toHaveText('active');

  // Issuing through it sends for real: the one attempt fails and the delivery
  // is given up on, with the reason, instead of being reported as served.
  await page.goto(`/decisions/${decisionId}`);
  await page.getByLabel('delivery method').selectOption('channel');
  await page.getByLabel('delivery channel').selectOption(channel);
  await page.getByRole('button', { name: 'Issue and send' }).click();
  const delivery = page.getByTestId('notice-delivery');
  await expect(delivery).toContainText('dead-lettered');
  await expect(delivery).toContainText('the retry bound was reached after 1 attempts');

  // The Deliveries page shows the same delivery and its attempt.
  await page.goto('/deliveries');
  const card = page.getByTestId('delivery-card').filter({ hasText: decisionId });
  await expect(card).toHaveCount(1);
  await expect(card.getByTestId('delivery-status')).toHaveText('dead-lettered');
  await expect(card.locator('.attempts li')).toHaveCount(1);
  await expect(card.locator('.attempts li')).toContainText('retryable');

  // A redrive opens a new delivery of the same notice, which is attempted too.
  await card.getByRole('button', { name: 'Redrive' }).click();
  await expect(page.getByTestId('delivery-card').filter({ hasText: decisionId })).toHaveCount(2);
  const listed = await request.get(`/v1/deliveries?kind=adverse_action_notice&ref=${decisionId}`, {
    headers: H
  });
  const { deliveries } = (await listed.json()) as {
    deliveries: { content_hash: string; redrive_of?: string; attempts: unknown[] }[];
  };
  expect(deliveries).toHaveLength(2);
  expect(deliveries[0].content_hash).toBe(deliveries[1].content_hash);
  expect(deliveries.filter((d) => d.redrive_of)).toHaveLength(1);
  expect(deliveries.every((d) => d.attempts.length === 1)).toBeTruthy();
  // A delivery is redriven once.
  await expect(
    page
      .getByTestId('delivery-card')
      .filter({ hasText: 'redriven as' })
      .getByRole('button', { name: 'Redrive' })
  ).toHaveCount(0);

  // Retiring the channel leaves the workspace's other specs no endpoint to alert.
  const channels = (await (await request.get('/v1/webhooks', { headers: H })).json()) as {
    webhooks: { webhook_id: string; name?: string }[];
  };
  const mine = channels.webhooks.find((w) => w.name === channel);
  expect(mine).toBeDefined();
  const retired = await request.delete(`/v1/webhooks/${mine?.webhook_id}`, { headers: H });
  expect(retired.ok()).toBeTruthy();
});

test('a paused channel holds its deliveries until it is resumed, and a retired one takes none', async ({
  page,
  request
}) => {
  const suffix = Math.random().toString(36).slice(2, 8);
  const channel = `e2e-hold-${suffix}`;
  const decisionId = await declinedDecision(request, `e2e-hold-${suffix}`);
  const second = await declinedDecision(request, `e2e-hold2-${suffix}`);
  const created = await request.post('/v1/webhooks', {
    headers: H,
    data: { name: channel, url: UNREACHABLE, max_attempts: 1 }
  });
  expect(created.status()).toBe(201);

  await page.goto('/deliveries');
  const row = page.getByTestId('channel-row').filter({ hasText: channel });
  await row.getByRole('button', { name: 'Pause' }).click();
  const form = page.getByTestId('channel-pause-form');
  await expect(form.getByRole('button', { name: 'Confirm pause' })).toBeDisabled();
  await form.getByLabel('Reason').fill('mail house maintenance');
  await form.getByRole('button', { name: 'Confirm pause' }).click();
  await expect(row.getByTestId('channel-stage')).toHaveText('paused');
  await expect(row).toContainText('mail house maintenance');

  // Issued while paused: the notice is issued, and nothing is attempted.
  const issued = await request.post(`/v1/decisions/${decisionId}/adverse-action/issue`, {
    headers: H,
    data: { method: 'channel', channel }
  });
  expect(issued.ok()).toBeTruthy();
  const { delivery_id } = (await issued.json()) as { delivery_id: string };
  const read = async () =>
    (await (await request.get(`/v1/deliveries/${delivery_id}`, { headers: H })).json()) as {
      status: string;
      attempts: unknown[];
    };
  await expect(async () => {
    const held = await read();
    expect(held.status).toBe('pending');
    expect(held.attempts).toHaveLength(0);
  }).toPass({ timeout: 5000 });

  // Resumed: the sweep picks the waiting delivery up without anyone asking.
  await row.getByRole('button', { name: 'Resume' }).click();
  await expect(row.getByTestId('channel-stage')).toHaveText('active');
  await expect(async () => {
    const released = await read();
    expect(released.attempts).toHaveLength(1);
    expect(released.status).toBe('dead_lettered');
  }).toPass({ timeout: 30000 });

  // Retired: the channel is gone from the page and refuses a new notice.
  page.once('dialog', (d) => void d.accept());
  await row.getByRole('button', { name: 'Retire' }).click();
  await expect(row).toHaveCount(0);
  const refused = await request.post(`/v1/decisions/${second}/adverse-action/issue`, {
    headers: H,
    data: { method: 'channel', channel }
  });
  expect(refused.status()).toBe(409);
  const notIssued = await request.get(`/v1/decisions/${second}/adverse-action/issued`, {
    headers: H
  });
  expect(notIssued.status()).toBe(404);
});
