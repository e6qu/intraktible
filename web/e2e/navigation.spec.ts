// SPDX-License-Identifier: AGPL-3.0-or-later
// The header groups a persona's destinations by job. Each persona reaches the
// page its work happens on in at most two steps from the header alone: open a
// job and choose a destination, or open Models and choose a section.
import { test, expect, type Page } from '@playwright/test';

const KEY = 'dev-sandbox-key';

type Step = { control: 'button' | 'link'; name: string; within?: 'Models' };

const JOURNEYS: { persona: string; steps: Step[]; arrives: RegExp; heading: string }[] = [
  {
    persona: 'builder',
    steps: [
      { control: 'button', name: 'Build' },
      { control: 'link', name: 'Flows' }
    ],
    arrives: /\/engine$/,
    heading: 'Flows'
  },
  {
    persona: 'developer',
    steps: [
      { control: 'button', name: 'Operate' },
      { control: 'link', name: 'Traces' }
    ],
    arrives: /\/decisions$/,
    heading: 'Traces'
  },
  {
    persona: 'operator',
    steps: [
      { control: 'button', name: 'Operate' },
      { control: 'link', name: 'Cases' }
    ],
    arrives: /\/cases/,
    heading: 'Cases'
  },
  {
    persona: 'manager',
    steps: [
      { control: 'button', name: 'Operate' },
      { control: 'link', name: 'Pre-approvals' }
    ],
    arrives: /\/preapprovals$/,
    heading: 'Pre-approvals'
  },
  {
    persona: 'product',
    steps: [
      { control: 'button', name: 'Measure' },
      { control: 'link', name: 'Experiments' }
    ],
    arrives: /\/experiments$/,
    heading: 'Experiments'
  },
  {
    persona: 'modeler',
    steps: [
      { control: 'link', name: 'Models' },
      { control: 'link', name: 'Modeling', within: 'Models' }
    ],
    arrives: /\/modeling$/,
    heading: 'Modeling cockpit'
  },
  {
    persona: 'validator',
    steps: [
      { control: 'link', name: 'Models' },
      { control: 'link', name: 'Model risk', within: 'Models' }
    ],
    arrives: /\/mrm$/,
    heading: 'Model risk'
  },
  {
    persona: 'showcase',
    steps: [
      { control: 'button', name: 'Measure' },
      { control: 'link', name: 'Observability' }
    ],
    arrives: /\/observability$/,
    heading: 'Observability'
  },
  {
    persona: 'evaluator',
    steps: [{ control: 'link', name: 'Flows' }],
    arrives: /\/engine$/,
    heading: 'Flows'
  }
];

async function landAs(page: Page, persona: string): Promise<void> {
  await page.context().request.post('/v1/login', { data: { api_key: KEY } });
  await page.addInitScript((p) => localStorage.setItem('intraktible-persona', p), persona);
  await page.goto('/');
  await expect(page.getByRole('navigation', { name: 'Primary' })).toBeVisible();
}

for (const journey of JOURNEYS) {
  test(`${journey.persona} reaches its work in at most two steps`, async ({ page }) => {
    await landAs(page, journey.persona);
    expect(journey.steps.length).toBeLessThanOrEqual(2);
    for (const step of journey.steps) {
      const bar = page.getByRole('navigation', { name: step.within ?? 'Primary' });
      await bar.getByRole(step.control, { name: step.name, exact: true }).click();
    }
    await expect(page).toHaveURL(journey.arrives);
    await expect(page.getByRole('heading', { level: 1, name: journey.heading })).toBeVisible();
  });
}

test('a job opens its destinations, marks where you are, and closes on Escape', async ({
  page
}) => {
  await landAs(page, 'builder');
  const primary = page.getByRole('navigation', { name: 'Primary' });
  // The bar holds jobs, not every page: the destinations stay closed until asked for.
  await expect(primary.getByRole('link', { name: 'Components', exact: true })).toBeHidden();
  const build = primary.getByRole('button', { name: 'Build', exact: true });
  await build.click();
  await expect(primary.getByRole('link', { name: 'Components', exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(primary.getByRole('link', { name: 'Components', exact: true })).toBeHidden();

  // Choosing a destination goes there, closes the menu, and marks the job and the page.
  await build.click();
  await primary.getByRole('link', { name: 'Policies', exact: true }).click();
  await expect(page).toHaveURL(/\/policies$/);
  await expect(primary.getByRole('link', { name: 'Policies', exact: true })).toBeHidden();
  await expect(build).toHaveClass(/active/);
  await build.click();
  await expect(primary.getByRole('link', { name: 'Policies', exact: true })).toHaveAttribute(
    'aria-current',
    'page'
  );
});

test('the registry, training, and model risk are one entry with three sections', async ({
  page
}) => {
  await landAs(page, 'modeler');
  const primary = page.getByRole('navigation', { name: 'Primary' });
  const models = primary.getByRole('link', { name: 'Models', exact: true });
  await expect(primary.getByRole('link', { name: 'Modeling', exact: true })).toHaveCount(0);
  await expect(primary.getByRole('link', { name: 'Model risk', exact: true })).toHaveCount(0);
  await models.click();
  const sections = page.getByRole('navigation', { name: 'Models' });
  await expect(sections.getByRole('link', { name: 'Registry' })).toHaveAttribute(
    'aria-current',
    'page'
  );
  // The one entry stays current on each of its sections.
  for (const [section, url] of [
    ['Modeling', /\/modeling$/],
    ['Model risk', /\/mrm$/]
  ] as const) {
    await sections.getByRole('link', { name: section }).click();
    await expect(page).toHaveURL(url);
    await expect(sections.getByRole('link', { name: section })).toHaveAttribute(
      'aria-current',
      'page'
    );
    await expect(models).toHaveAttribute('aria-current', 'page');
  }
});
