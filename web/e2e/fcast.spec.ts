// Playing on an FCast receiver, with the real server and a pretend one that
// speaks the newest version of the protocol, or the one before.

import type { Page } from '@playwright/test';
import { checkAccessibility } from './accessibility';
import { expect, expectPlaying, playing, pressControl, seek, shownTime, test, type Server, type TV } from './server';

test.describe.configure({ timeout: 150_000 });

const patient = { timeout: 45_000 };

const bar = (page: Page, name: string) => page.getByRole('region', { name: `Playing on ${name}` });
const list = (page: Page) => page.getByRole('dialog', { name: 'Play on a device' });

async function openFilm(page: Page, server: Server, name: string) {
  await page.goto(`${server.url}/search?q=${name.split(' ')[0]}`);
  await page.getByRole('link', { name: new RegExp(name) }).click();
}

async function moveThereAndBack(page: Page, server: Server, receiver: TV) {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server, 'Long Film');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expectPlaying(page, patient);
  await seek(page, 0.3);
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(20);

  await pressControl(page, 'Play on a device');
  await expect(list(page).getByRole('button', { name: receiver.name })).toBeVisible(patient);
  await checkAccessibility(page);
  const { time: left } = await playing(page);
  await list(page).getByRole('button', { name: receiver.name }).click();
  await expect(bar(page, receiver.name)).toContainText('Long Film', patient);
  await expect.poll(async () => (await receiver.status()).position, patient).toBeGreaterThan(left - 1);
  expect((await receiver.status()).uri).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/cast\/[^/]+\/media\.mp4$/);
  await expect(bar(page, receiver.name).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);

  // Someone else's phone pauses it.
  await receiver.press('pause');
  await expect(bar(page, receiver.name)).toContainText('Paused on', patient);
  const paused = (await receiver.status()).position;
  await bar(page, receiver.name).getByRole('button', { name: /Show the remote control/ }).click();
  const remote = page.getByRole('dialog', { name: 'Long Film' });
  await remote.getByRole('slider', { name: 'Volume' }).fill('35');
  await expect.poll(async () => (await receiver.status()).volume, patient).toBe(35);
  await remote.getByRole('button', { name: 'Play here instead' }).click();
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(paused - 1);
  expect((await playing(page)).time).toBeLessThan(paused + 6);
  await expect(bar(page, receiver.name)).toHaveCount(0);
  await expect.poll(async () => (await receiver.status()).state, patient).toBe('IDLE');
}

test('a film moves to an FCast receiver and back', async ({ page, server, receiver }) => {
  await moveThereAndBack(page, server, receiver);
});

test('a film moves to an older FCast receiver and back', async ({ page, server, olderReceiver }) => {
  await moveThereAndBack(page, server, olderReceiver);
});

test('a converted film with subtitles moves to an FCast receiver', async ({ page, server, receiver, olderReceiver }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server, 'Disc Film');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expectPlaying(page, patient);
  await pressControl(page, 'Subtitles');
  await page.getByRole('dialog', { name: 'Subtitles' }).getByLabel('Subtitles').selectOption('English');
  await page.keyboard.press('Escape');
  await seek(page, 0.4);
  await expect.poll(async () => Math.abs((await shownTime(page)) - 40), patient).toBeLessThan(6);
  await pressControl(page, 'Play on a device');
  await list(page).getByRole('button', { name: receiver.name }).click(patient);
  await expect(bar(page, receiver.name).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  await expect.poll(async () => (await receiver.status()).subtitles, patient).toMatch(/00:00:0\d,\d+ --> [^\n]*\nThe time is (35|40|45)\r?\n/);
  expect((await receiver.status()).uri).toMatch(/\/index\.m3u8$/);
  await bar(page, receiver.name).getByRole('button', { name: /Show the remote control/ }).click();
  const remote = page.getByRole('dialog', { name: 'Disc Film' });
  await expect(remote).toContainText(`${receiver.name} doesn't say whether it shows subtitles`);
  await checkAccessibility(page);
  await remote.getByRole('button', { name: 'Stop' }).click();
  await expect(bar(page, receiver.name)).toHaveCount(0, patient);

  // An older one has no way to be given them.
  await page.getByRole('button', { name: 'Play on…' }).click();
  await list(page).getByRole('button', { name: olderReceiver.name }).click(patient);
  await expect(bar(page, olderReceiver.name).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  await bar(page, olderReceiver.name).getByRole('button', { name: /Show the remote control/ }).click();
  await expect(remote).toContainText("the device doesn't show subtitles, so they have to be drawn onto the film", patient);
  expect((await olderReceiver.status()).subtitles).toBe('');
  await remote.getByRole('button', { name: 'Stop' }).click();
  await expect(bar(page, olderReceiver.name)).toHaveCount(0, patient);
});

test('an album plays on an FCast receiver with every browser closed, until another app takes over', async ({ page, server, receiver, context }) => {
  await server.prepare(page.request, 'music');
  await page.goto(server.url);
  await page.getByRole('main').getByRole('link', { name: /Songs/ }).click();
  await page.getByRole('link', { name: /First Album/ }).click();
  await page.getByRole('main').getByRole('button', { name: 'Play', exact: true }).click();
  const music = page.getByRole('region', { name: 'Now playing' });
  await expect(music).toContainText('Song 1');
  await music.getByRole('button', { name: 'Play on a device' }).click();
  await list(page).getByRole('button', { name: receiver.name }).click(patient);
  await expect(bar(page, receiver.name)).toBeVisible(patient);
  await page.close();

  const fetched = async () => (await receiver.status()).fetches?.length;
  await expect.poll(fetched, patient).toBe(2);
  await expect.poll(async () => (await receiver.status()).state, patient).toBe('PLAYING');
  await receiver.press('skip/28s');
  await expect.poll(fetched, patient).toBe(3);
  const again = await context.newPage();
  await again.goto(server.url);
  await expect(bar(again, receiver.name)).toContainText('Song 3', patient);
  await receiver.press('takeover');
  await expect(bar(again, receiver.name)).toHaveCount(0, patient);
  expect((await receiver.status()).state).toBe('PLAYING'); // what the other app gave it
});

test('an FCast receiver is renamed, blocked, and refuses', async ({ page, server, receiver }) => {
  await server.prepare(page.request, 'videos');
  await receiver.behave({ OnlyPlays: '.m3u8' });
  await openFilm(page, server, 'Long Film');
  await page.getByRole('button', { name: 'Play on…' }).click();
  await list(page).getByRole('button', { name: receiver.name }).click(patient);
  // It turns the original down, so it gets a converted one.
  await expect.poll(async () => (await receiver.status()).uri, patient).toMatch(/\/index\.m3u8$/);
  await expect(bar(page, receiver.name).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);

  await page.goto(`${server.url}/devices`);
  await page.getByRole('button', { name: `Edit ${receiver.name}` }).click();
  await page.getByRole('dialog').getByLabel('Name').fill('Workshop');
  await page.getByRole('dialog').getByLabel('Block this device').check();
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('region', { name: /Playing on/ })).toHaveCount(0, patient);
  await expect.poll(async () => (await receiver.status()).state, patient).toBe('IDLE');
  await openFilm(page, server, 'Long Film');
  await page.getByRole('button', { name: 'Play on…' }).click();
  await expect(list(page)).toBeVisible();
  await expect(list(page).getByRole('button', { name: /Workshop/ })).toHaveCount(0);
});
