// The devices page, and choosing a sound track, with a pretend TV.

import type { Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { request } from 'node:http';
import { checkAccessibility } from './accessibility';
import { expect, expectPlaying, pressControl, seek, shownTime, test, type Server, type TV } from './server';

test.describe.configure({ timeout: 120_000 });

const patient = { timeout: 45_000 };

const row = (page: Page, name: string) => page.getByRole('list', { name: 'Devices' }).getByRole('listitem').filter({ hasText: name });
const dialog = (page: Page) => page.getByRole('dialog');

const address = '127.0.0.9';

/** Asks for something, as a TV at an address of its own does. Other tests' TVs have the usual one. */
const ask = (server: Server) =>
  new Promise<number | undefined>((done, failed) => {
    const service = 'urn:schemas-upnp-org:service:ContentDirectory:1';
    const headers = { 'User-Agent': 'DLNADOC/1.50 SEC_HHP_[TV] Attic/1.0', 'Content-Type': 'text/xml; charset="utf-8"', SOAPACTION: `"${service}#GetSystemUpdateID"` };
    request(`${server.dlna}/ContentDirectory/control`, { method: 'POST', localAddress: address, headers, agent: false }, (r) => {
      r.resume().on('end', () => done(r.statusCode));
    })
      .on('error', failed)
      .end(
        `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:GetSystemUpdateID xmlns:u="${service}"/></s:Body></s:Envelope>`,
      );
  });

async function openDevices(page: Page, server: Server) {
  await page.goto(`${server.url}/settings`);
  await page.getByRole('link', { name: 'Devices' }).click();
  await expect(page.getByRole('heading', { name: 'Devices', exact: true })).toBeVisible();
}

test('a TV is renamed, given a profile, and blocked', async ({ page, server, tv }) => {
  await server.prepare(page.request, 'videos');
  await openDevices(page, server);
  await expect(row(page, tv.name)).toContainText('here now', patient);
  await expect(row(page, tv.name)).toContainText('found by itself, not tested');
  await checkAccessibility(page);

  await page.getByRole('button', { name: `Edit ${tv.name}` }).click();
  await dialog(page).getByLabel('Name').fill('Kitchen');
  await dialog(page).getByLabel('Profile').selectOption('lg');
  await checkAccessibility(page);
  await dialog(page).getByRole('button', { name: 'Save' }).click();
  await expect(row(page, 'Kitchen')).toContainText('chosen here, not tested', patient);
  await expect(row(page, 'Kitchen')).toContainText(`Calls itself ${tv.name}`);

  // The new name is used wherever things are played.
  await page.goto(`${server.url}/search?q=long`);
  await page.getByRole('link', { name: /Long Film/ }).click();
  await page.getByRole('button', { name: 'Play on…' }).click();
  await dialog(page).getByRole('button', { name: 'Kitchen' }).click(patient);
  await expect(page.getByRole('region', { name: 'Playing on Kitchen' }).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);

  // Blocking it ends what it plays, and it's no longer offered.
  await openDevices(page, server);
  await page.getByRole('button', { name: 'Edit Kitchen' }).click();
  await dialog(page).getByLabel('Block this device').check();
  await dialog(page).getByRole('button', { name: 'Save' }).click();
  await expect(row(page, 'Kitchen')).toContainText('Blocked', patient);
  await expect(page.getByRole('region', { name: 'Playing on Kitchen' })).toHaveCount(0, patient);
  await expect.poll(async () => (await tv.status()).state, patient).toBe('STOPPED');
  await page.goto(`${server.url}/search?q=long`);
  await page.getByRole('link', { name: /Long Film/ }).click();
  await page.getByRole('button', { name: 'Play on…' }).click();
  await expect(dialog(page)).toBeVisible();
  await expect(dialog(page).getByRole('button', { name: 'Kitchen' })).toHaveCount(0);
});

test('a device that browses is recorded, and blocked', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  expect(await ask(server)).toBe(200);
  await openDevices(page, server);
  await expect(row(page, address)).toContainText('Only seen looking', patient);
  await expect(row(page, address)).toContainText('Profile: Samsung');

  await row(page, address).getByRole('button', { name: /^Record / }).click();
  await checkAccessibility(page);
  await dialog(page).getByRole('button', { name: 'Start recording' }).click();
  const recording = page.getByRole('region', { name: 'Recording' });
  await expect(recording).toContainText('It ends by itself', patient);
  expect(await ask(server)).toBe(200);
  await recording.getByRole('button', { name: 'Stop recording' }).click();
  await expect(recording).toContainText('It has ended, with 1 request.', patient);
  await expect(recording).toContainText('Look through it before you share it.');
  await checkAccessibility(page);
  const downloading = page.waitForEvent('download');
  await recording.getByRole('link', { name: 'Download' }).click();
  const zip = readFileSync(await (await downloading).path());
  expect(zip.subarray(0, 2).toString()).toBe('PK');
  expect(zip.toString('latin1')).toContain('001-in-request.http');
  await recording.getByRole('button', { name: 'Throw it away' }).click();
  await expect(recording).toHaveCount(0, patient);

  await row(page, address).getByRole('button', { name: /^Edit / }).click();
  await dialog(page).getByLabel('Block this device').check();
  await dialog(page).getByRole('button', { name: 'Save' }).click();
  await expect(row(page, address)).toContainText('Blocked', patient);
  expect(await ask(server)).toBe(403);

  await row(page, address).getByRole('button', { name: /^Forget / }).click();
  await expect(dialog(page)).toContainText('no longer blocked');
  await dialog(page).getByRole('button', { name: 'Forget device' }).click();
  await expect(row(page, address)).toHaveCount(0, patient);
  expect(await ask(server)).toBe(200);
});

const sound = (page: Page) => dialog(page).getByLabel('Sound', { exact: true });
const selected = (page: Page) => sound(page).locator('option:checked');

async function openVoices(page: Page, server: Server) {
  await page.goto(`${server.url}/search?q=voices`);
  await page.getByRole('link', { name: /Two Voices/ }).click();
}

test('another sound track plays from the same place, and is remembered', async ({ page, server }) => {
  await server.prepare(page.request, 'voices');
  await openVoices(page, server);
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expectPlaying(page, patient);
  await seek(page, 0.5);
  await expect.poll(() => shownTime(page), patient).toBeGreaterThan(35);

  await pressControl(page, 'Sound and subtitles');
  await expect(selected(page)).toHaveText('English (mono)');
  await checkAccessibility(page);
  const answer = page.waitForResponse((r) => r.url().endsWith('/playback'), patient);
  await sound(page).selectOption('German (mono)');
  const decision = (await (await answer).json()) as { method: string; reasons: string[]; video: { from: string; to?: string } };
  expect(decision.method).toBe('remux'); // the picture is as good as it was
  await page.keyboard.press('Escape');
  await expectPlaying(page, patient);
  const time = await shownTime(page);
  expect(time).toBeGreaterThan(30);
  expect(time).toBeLessThan(70);

  // Also for the next film, and on any browser of this person.
  await page.keyboard.press('Escape');
  await expect(page.locator('video')).toHaveCount(0);
  await page.reload();
  await page.getByRole('button', { name: /^Resume/ }).click();
  await expectPlaying(page, patient);
  await pressControl(page, 'Sound and subtitles');
  await expect(selected(page)).toHaveText('German (mono)');
});

const remote = async (page: Page, tv: TV) => {
  const bar = page.getByRole('region', { name: `Playing on ${tv.name}` });
  await expect(bar.getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  await bar.getByRole('button', { name: /Show the remote control/ }).click();
};

test('a TV plays another sound track', async ({ page, server, tv }) => {
  await server.prepare(page.request, 'voices');
  await openVoices(page, server);
  await page.getByRole('button', { name: 'Play on…' }).click();
  await dialog(page).getByRole('button', { name: tv.name }).click(patient);
  await remote(page, tv);
  await expect(selected(page)).toHaveText('English (mono)', patient);
  await checkAccessibility(page);
  const before = (await tv.status()).fetches?.length ?? 0;
  await sound(page).selectOption('German (mono)');
  await expect.poll(async () => (await tv.status()).fetches?.length ?? 0, patient).toBeGreaterThan(before);
  await expect(selected(page)).toHaveText('German (mono)');
  await expect.poll(async () => (await tv.status()).state, patient).toBe('PLAYING');
  await expect(dialog(page).getByRole('alert')).toHaveCount(0);
});
