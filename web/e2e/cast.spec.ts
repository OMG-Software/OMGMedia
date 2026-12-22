// Playing on another device, with the real server and a pretend TV.

import type { Page } from '@playwright/test';
import { checkAccessibility } from './accessibility';
import { admin, expect, playing, pressControl, seek, test, type TV } from './server';

test.describe.configure({ timeout: 120_000 });

const patient = { timeout: 30_000 }; // a TV takes a few seconds, and a small machine more

const bar = (page: Page, tv: TV) => page.getByRole('region', { name: `Playing on ${tv.name}` });
const shown = async (page: Page, tv: TV) => {
  const [minutes = 0, seconds = 0] = ((await bar(page, tv).locator('.position span').first().textContent()) ?? '').split(':').map(Number);
  return minutes * 60 + seconds;
};

async function openFilm(page: Page, url: string) {
  await page.goto(`${url}/search?q=long`);
  await page.getByRole('link', { name: /Long Film/ }).click();
}

/** Picks the TV in the box that lists them. */
async function choose(page: Page, tv: TV) {
  await page.getByRole('dialog', { name: 'Play on a device' }).getByRole('button', { name: tv.name }).click(patient);
}

test('a film moves to a TV and back', async ({ page, server, tv }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server.url);
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(0.5);
  await seek(page, 0.3);
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(20);

  // To the TV.
  await pressControl(page, 'Play on a device');
  await expect(page.getByRole('dialog', { name: 'Play on a device' }).getByRole('button', { name: tv.name })).toBeVisible(patient);
  await checkAccessibility(page);
  const { time: left } = await playing(page);
  await choose(page, tv);
  await expect(bar(page, tv)).toContainText('Long Film', patient);
  await expect(page.locator('video')).toHaveCount(0);
  await expect.poll(async () => (await tv.status()).position, patient).toBeGreaterThan(left - 1);
  expect((await tv.status()).position).toBeLessThan(left + 10);
  expect((await tv.status()).fetches).toEqual([206]); // from a library that isn't shared
  await expect(bar(page, tv).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  await checkAccessibility(page);

  // The TV's own remote control pauses it.
  await tv.press('pause');
  await expect(bar(page, tv)).toContainText('Paused on', patient);
  const paused = (await tv.status()).position;
  expect(Math.abs((await shown(page, tv)) - paused)).toBeLessThan(3);

  // And back again.
  await bar(page, tv).getByRole('button', { name: /Show the remote control/ }).click();
  const remote = page.getByRole('dialog', { name: 'Long Film' });
  await checkAccessibility(page);
  await remote.getByRole('button', { name: 'Play here instead' }).click();
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(paused - 1);
  expect((await playing(page)).time).toBeLessThan(paused + 5);
  await expect(bar(page, tv)).toHaveCount(0);
  expect((await tv.status()).state).toBe('STOPPED');
});

test('two browsers control the same TV', async ({ page, server, tv, browser }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server.url);
  await page.getByRole('button', { name: 'Play on…' }).click();
  await choose(page, tv);
  await expect(bar(page, tv).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);

  const context = await browser.newContext();
  const other = await context.newPage();
  await other.goto(server.url);
  await other.getByLabel('Name').fill(admin.name);
  await other.getByLabel('Password').fill(admin.password);
  await other.getByRole('button', { name: 'Log in' }).click();
  await expect(bar(other, tv)).toContainText('Long Film', patient);
  await bar(other, tv).getByRole('button', { name: 'Pause' }).click();
  await expect(bar(page, tv)).toContainText('Paused on', patient);
  await expect(bar(other, tv)).toContainText('Paused on', patient);

  // The remote control works by keyboard.
  await bar(page, tv).getByRole('button', { name: /Show the remote control/ }).focus();
  await page.keyboard.press('Enter');
  const remote = page.getByRole('dialog', { name: 'Long Film' });
  const volume = remote.getByRole('slider', { name: 'Volume' });
  await volume.focus();
  for (let i = 0; i < 5; i++) await page.keyboard.press('ArrowRight');
  await expect.poll(async () => (await tv.status()).volume, patient).toBe(25);
  await remote.getByRole('button', { name: 'Mute' }).press('Enter');
  await expect.poll(async () => (await tv.status()).muted, patient).toBe(true);
  await page.keyboard.press('Escape');
  await expect(remote).toHaveCount(0);

  // Moving takes effect once it plays, and shows at once everywhere.
  const position = bar(other, tv).getByRole('slider', { name: 'Position' });
  await position.focus();
  await other.keyboard.press('Home');
  for (let i = 0; i < 30; i++) await other.keyboard.press('ArrowRight');
  await expect.poll(() => shown(page, tv), patient).toBe(30);
  await bar(page, tv).getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await tv.status()).position, patient).toBeGreaterThan(30);

  await tv.press('takeover');
  await expect(page.getByRole('status')).toContainText(`Another app is using ${tv.name}`, patient);
  await expect(bar(page, tv)).toHaveCount(0);
  await expect(bar(other, tv)).toHaveCount(0);
  await context.close();
});

test('an album plays on with every browser closed', async ({ page, server, tv, context }) => {
  await server.prepare(page.request, 'music');
  await page.goto(server.url);
  await page.getByRole('main').getByRole('link', { name: /Songs/ }).click();
  await page.getByRole('link', { name: /First Album/ }).click();
  await page.getByRole('main').getByRole('button', { name: 'Play', exact: true }).click();
  const music = page.getByRole('region', { name: 'Now playing' });
  await expect(music).toContainText('Song 1');
  await music.getByRole('button', { name: 'Play on a device' }).click();
  await choose(page, tv);
  await expect(music).toHaveCount(0, patient);
  await expect(bar(page, tv)).toBeVisible(patient);
  await page.close();

  const fetched = async () => (await tv.status()).fetches?.length;
  await expect.poll(fetched, patient).toBe(2);
  await expect.poll(async () => (await tv.status()).state, patient).toBe('PLAYING');
  await tv.press('skip/28s');
  await expect.poll(fetched, patient).toBe(3);
  const again = await context.newPage();
  await again.goto(server.url);
  await expect(bar(again, tv)).toContainText('Song 3', patient);
  await tv.press('skip/28s');
  await expect(bar(again, tv)).toHaveCount(0, patient); // the end of the album
});

test('TVs come and go, and can refuse', async ({ page, server, tv }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server.url);
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time).toBeGreaterThan(0.5);
  await tv.behave({ Refuse: { SetAVTransportURI: 716 } });
  await pressControl(page, 'Play on a device');
  await choose(page, tv);
  const dialog = page.getByRole('dialog', { name: 'Play on a device' });
  await expect(dialog.getByRole('alert')).toContainText(`${tv.name}: the device refused`, patient);
  await expect.poll(async () => (await playing(page)).paused).toBe(false); // it carries on here

  await tv.stop();
  await expect(dialog.getByRole('button', { name: tv.name })).toBeDisabled(patient);
  await expect(dialog.getByRole('button', { name: tv.name })).toContainText('It has gone');
  await tv.start();
  await expect(dialog.getByRole('button', { name: tv.name })).toBeEnabled(patient);
  await page.keyboard.press('Escape'); // closes the box, not the film
  await expect(dialog).toHaveCount(0);
  await expect(page.locator('video')).toHaveCount(1);
});

test('nothing moves in the list while someone chooses', async ({ page, server, pretend }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server.url);
  const [first, second] = [pretend('faketv'), pretend('faketv')].sort((a, b) => (a.name < b.name ? -1 : 1)) as [TV, TV];
  try {
    await Promise.all([first.start(), second.start()]);
    await expect.poll(async () => (await page.request.get(`${server.url}/api/v1/renderers`)).text(), patient).toMatch(new RegExp(`${first.name}.*${second.name}`));
    await page.getByRole('button', { name: 'Play on…' }).click();
    const button = (tv: TV) => page.getByRole('dialog', { name: 'Play on a device' }).getByRole('button', { name: tv.name });
    await expect(button(first)).toBeEnabled(patient);
    await expect(button(second)).toBeEnabled(patient);
    const place = await button(second).boundingBox();

    await first.stop();
    await expect(button(first)).toBeDisabled(patient);
    expect(await button(second).boundingBox()).toEqual(place);
    await first.start();
    await expect(button(first)).toBeEnabled(patient);
    expect(await button(second).boundingBox()).toEqual(place);
  } finally {
    await first.stop();
    await second.stop();
  }
});
