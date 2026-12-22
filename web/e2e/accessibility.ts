import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { expect } from './server';

/** Checks the page as it is, and that its colours can be read in both themes. */
export async function checkAccessibility(page: Page) {
  const problems: string[] = [];
  for (const colorScheme of ['dark', 'light'] as const) {
    await page.emulateMedia({ colorScheme });
    const axe = new AxeBuilder({ page });
    if (colorScheme === 'dark') axe.withRules('color-contrast'); // the rest is the same in both
    const { violations } = await axe.analyze();
    problems.push(...violations.map((v) => `${v.id} (${colorScheme}): ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`));
  }
  expect(problems).toEqual([]);
}
