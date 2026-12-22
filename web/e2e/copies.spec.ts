// Copies of films that few devices play, made beforehand by the real server.

import type { Page } from '@playwright/test';
import { readdirSync } from 'node:fs';
import { join } from 'node:path';
import { checkAccessibility } from './accessibility';
import { addWritable, expect, expectPlaying, playing, pressControl, seek, shownTime, test, type Server } from './server';

test.describe.configure({ timeout: 150_000 });

const patient = { timeout: 60_000 }; // a small machine takes a while to make one

const film = (page: Page) => page.getByRole('dialog').filter({ has: page.locator('video') });

async function openFilm(page: Page, server: Server, name: string) {
  await page.goto(`${server.url}/search?q=${name.split(' ')[0]}`);
  await page.getByRole('link', { name: new RegExp(name) }).click();
}

/** How many conversions are running for people who are watching. */
async function conversions(page: Page, server: Server): Promise<number> {
  return ((await (await page.request.get(`${server.url}/api/v1/transcodes`)).json()) as { jobs: unknown[] }).jobs.length;
}

/** The files with copies, made or half-made. */
const copies = (server: Server) => readdirSync(join(server.data, 'prepared')).filter((name) => name !== 'omgmedia-copies.txt');

test('a film that had to be converted gets a copy, and plays from it', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server, 'Disc Film');
  await expect(page.getByRole('heading', { name: 'Prepared copy' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Make a copy now' })).toBeVisible();
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expectPlaying(page, patient);
  await expect(film(page)).toContainText("Converted: DTS sound isn't supported");
  await page.keyboard.press('Escape');

  // Nobody reloads the page.
  await expect(page.getByText(/made .* · not played yet/)).toBeVisible(patient);
  await checkAccessibility(page);
  await page.getByRole('button', { name: /^(Play|Resume.*|Play from the start)$/ }).first().click();
  await expectPlaying(page, patient);
  await expect(film(page)).toContainText("Prepared copy: DTS sound isn't supported");
  for (const share of [0.8, 0.3]) {
    await seek(page, share);
    await expect.poll(async () => Math.abs((await playing(page)).time - share * 100), patient).toBeLessThan(6);
    await expect.poll(async () => Math.abs((await shownTime(page)) - (await playing(page)).time), patient).toBeLessThan(2);
  }
  expect(await conversions(page, server)).toBe(0);
  await pressControl(page, 'Quality');
  const box = page.getByRole('dialog', { name: 'Quality' });
  await expect(box).toContainText('The server sends a copy that it converted beforehand, because:');
  await checkAccessibility(page);
  // A lower quality isn't what the copy has.
  await box.getByLabel('Quality').selectOption('360p');
  await expect(box).toContainText('The server converts this file while it plays, because:', patient);
  await expect(box).toContainText('The picture is converted to H.264, 480×360');
});

test('a copy that goes while it plays is made up for', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server, 'Disc Film');
  await page.getByRole('button', { name: 'Make a copy now' }).click();
  await expect(page.getByRole('button', { name: 'Delete the copy' })).toBeVisible(patient);
  // As if it couldn't be played, or were gone.
  await page.route('**/prepared/*', (route) => (/\/prepared\/\d+$/.test(route.request().url()) ? route.fulfill({ status: 200, contentType: 'video/mp4', body: 'nothing' }) : route.continue()));
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expectPlaying(page, patient);
  await expect(film(page)).toContainText("Converted: DTS sound isn't supported, the prepared copy didn't play");
});

test('an admin looks after the copies', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await page.goto(`${server.url}/settings`);
  await expect(page.getByText('copies films that had to be converted')).toBeVisible();
  await page.getByRole('button', { name: /Edit/ }).first().click();
  const box = page.getByRole('dialog');
  await expect(box.getByLabel('Those that had to be converted when someone played them')).toBeChecked();
  await box.getByLabel("Every film that common devices can't play").check();
  await checkAccessibility(page);
  await box.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('copies every film that needs it')).toBeVisible();

  await page.getByRole('link', { name: 'Prepared copies' }).click();
  const ready = page.getByRole('list', { name: 'Ready' });
  await expect(ready.getByRole('listitem')).toHaveCount(3, patient); // Disc, Old and Open Film
  await expect(page.getByText('3 copies', { exact: true })).toBeVisible();
  await expect(page.getByText(/used of at most 100/)).toBeVisible();
  await checkAccessibility(page);
  expect(copies(server)).toHaveLength(3);
  // Nothing sticks out on a phone.
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);

  await ready.getByRole('button', { name: 'Delete the copy of Old Film' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Delete the copy' }).click();
  await expect(ready.getByRole('listitem')).toHaveCount(2, patient);
  expect(copies(server)).toHaveLength(2);
  await page.getByRole('button', { name: 'Delete all' }).click();
  await checkAccessibility(page);
  await page.getByRole('dialog').getByRole('button', { name: 'Delete all copies' }).click();
  await expect(page.getByText('There are no copies yet')).toBeVisible(patient);
  expect(copies(server)).toHaveLength(0);
});

test('a film can be moved to the trash while its copy is made', async ({ page, server, folder }) => {
  await server.prepare(page.request);
  const { id } = await addWritable(page.request, server, 'videos', folder);
  const api = `${server.url}/api/v1`;
  const { items } = (await (await page.request.get(`${api}/libraries/${id}/items?limit=100`)).json()) as { items: { id: number; title: string }[] };
  const disc = items.find((i) => i.title === 'Disc Film')?.id;
  expect((await page.request.post(`${api}/items/${disc}/prepared`)).ok()).toBe(true);
  expect((await page.request.delete(`${api}/items/${disc}`)).ok()).toBe(true);
  // What's half-made goes, and nothing else is made of it.
  await expect.poll(() => copies(server), patient).toEqual([]);
  await expect.poll(async () => ((await (await page.request.get(`${api}/prepared`)).json()) as { making: unknown }).making, patient).toBeNull();
});
