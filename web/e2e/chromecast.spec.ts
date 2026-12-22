// Playing on a Chromecast, with the real server and a pretend one. The last
// test is a page like the one that a real one plays things in.

import type { Page } from '@playwright/test';
import { createServer } from 'node:http';
import { readFileSync } from 'node:fs';
import type { AddressInfo } from 'node:net';
import { checkAccessibility } from './accessibility';
import { expect, expectPlaying, playing, pressControl, seek, shownTime, test, type Server, type TV } from './server';

test.describe.configure({ timeout: 150_000 });

const patient = { timeout: 45_000 };

const bar = (page: Page, device: TV) => page.getByRole('region', { name: `Playing on ${device.name}` });
const list = (page: Page) => page.getByRole('dialog', { name: 'Play on a device' });
const shown = async (page: Page, device: TV) => {
  const [minutes = 0, seconds = 0] = ((await bar(page, device).locator('.position span').first().textContent()) ?? '').split(':').map(Number);
  return minutes * 60 + seconds;
};

async function openFilm(page: Page, server: Server, name: string) {
  await page.goto(`${server.url}/search?q=${name.split(' ')[0]}`);
  await page.getByRole('link', { name: new RegExp(name) }).click();
}

test('a film moves to a Chromecast and back', async ({ page, server, chromecast, speaker }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server, 'Long Film');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expectPlaying(page, patient);
  await seek(page, 0.3);
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(20);

  await pressControl(page, 'Play on a device');
  await expect(list(page).getByRole('button', { name: chromecast.name })).toContainText('Chromecast', patient);
  const sound = list(page).getByRole('button', { name: speaker.name });
  await expect(sound).toContainText('Only plays sound', patient);
  await expect(sound).toBeDisabled();
  await checkAccessibility(page);
  const { time: left } = await playing(page);
  await list(page).getByRole('button', { name: chromecast.name }).click();
  await expect(bar(page, chromecast)).toContainText('Long Film', patient);
  await expect(page.locator('video')).toHaveCount(0);
  await expect.poll(async () => (await chromecast.status()).position, patient).toBeGreaterThan(left - 1);
  expect((await chromecast.status()).uri).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/cast\/[^/]+\/media\.mp4$/);
  await expect(bar(page, chromecast).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);

  // Someone else's phone, or its own remote control, pauses it.
  await chromecast.press('pause');
  await expect(bar(page, chromecast)).toContainText('Paused on', patient);
  const paused = (await chromecast.status()).position;
  expect(Math.abs((await shown(page, chromecast)) - paused)).toBeLessThan(3);
  await checkAccessibility(page);

  await bar(page, chromecast).getByRole('button', { name: /Show the remote control/ }).click();
  await page.getByRole('dialog', { name: 'Long Film' }).getByRole('button', { name: 'Play here instead' }).click();
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(paused - 1);
  expect((await playing(page)).time).toBeLessThan(paused + 6);
  await expect(bar(page, chromecast)).toHaveCount(0);
  expect((await chromecast.status()).state).not.toBe('PLAYING');
});

test('a converted film with subtitles moves to a Chromecast and back', async ({ page, server, chromecast }) => {
  await server.prepare(page.request, 'videos');
  await openFilm(page, server, 'Disc Film');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expectPlaying(page, patient);
  await pressControl(page, 'Subtitles');
  await page.getByRole('dialog', { name: 'Subtitles' }).getByLabel('Subtitles').selectOption('English');
  await page.keyboard.press('Escape');
  await seek(page, 0.4);
  await expect.poll(async () => Math.abs((await shownTime(page)) - 40), patient).toBeLessThan(6);
  await expectPlaying(page, patient);
  await pressControl(page, 'Play on a device');
  await list(page).getByRole('button', { name: chromecast.name }).click(patient);
  await expect(bar(page, chromecast).getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  await expect.poll(() => shown(page, chromecast), patient).toBeGreaterThan(38);
  expect(await shown(page, chromecast)).toBeLessThan(75);

  // What it has starts part-way, and so do the subtitles.
  const status = await chromecast.status();
  expect(status.uri).toMatch(/\/index\.m3u8$/);
  expect(status.subtitles).toMatch(/^WEBVTT/);
  expect(status.subtitles).toMatch(/\n00:00:0\d\.\d+ --> [^\n]*\nThe time is (35|40|45)\n/);
  expect(status.subtitles).not.toContain('The time is 5\n');

  await chromecast.press('pause');
  await expect(bar(page, chromecast)).toContainText('Paused on', patient);
  await bar(page, chromecast).getByRole('button', { name: /Show the remote control/ }).click();
  const remote = page.getByRole('dialog', { name: 'Disc Film' });
  await expect(remote).toContainText('The server converts this file while it plays');
  await checkAccessibility(page);
  const paused = await shown(page, chromecast);
  await remote.getByRole('button', { name: 'Play here instead' }).click();
  await expect(bar(page, chromecast)).toHaveCount(0, patient);
  await expect.poll(async () => Math.abs((await shownTime(page)) - paused), patient).toBeLessThan(6);
});

test('a page from elsewhere plays what a Chromecast is given, and gets nothing else', async ({ page, server, chromecast, context, browserName }) => {
  test.skip(browserName === 'firefox' || browserName === 'webkit', 'a Chromecast is Chromium');
  const { videos } = await server.prepare(page.request, 'videos');
  const { items } = (await (await page.request.get(`${server.url}/api/v1/libraries/${videos}/items?limit=100`)).json()) as { items: { id: number; title: string }[] };
  let device: string | undefined;
  await expect
    .poll(async () => {
      const { renderers } = (await (await page.request.get(`${server.url}/api/v1/renderers`)).json()) as { renderers: { id: string; name: string }[] };
      return (device = renderers.find((r) => r.name === chromecast.name)?.id);
    }, patient)
    .toBeTruthy();

  // It stands for Google's page: another site, which knows only the address.
  const player = readFileSync('node_modules/hls.js/dist/hls.min.js');
  const site = createServer((request, response) => {
    const script = request.url === '/hls.js';
    response.setHeader('Content-Type', script ? 'text/javascript' : 'text/html');
    response.end(script ? player : '<!doctype html><title>Elsewhere</title><script src="/hls.js"></script><video muted crossorigin="anonymous"></video>');
  });
  await new Promise<void>((ready) => site.listen(0, '127.0.0.1', ready));
  try {
    const elsewhere = await context.newPage();
    await elsewhere.goto(`http://localhost:${(site.address() as AddressInfo).port}/`);

    for (const title of ['Long Film', 'Disc Film']) {
      const item = items.find((i) => i.title === title)?.id;
      const started = await page.request.post(`${server.url}/api/v1/cast/sessions`, { data: { renderer_id: device, item_id: item } });
      expect(started.status(), await started.text()).toBe(201);
      await expect.poll(async () => (await chromecast.status()).state, patient).toBe('PLAYING');
      const { uri } = await chromecast.status();
      expect(uri).toMatch(title === 'Long Film' ? /media\.mp4$/ : /index\.m3u8$/);
      await elsewhere.evaluate((address) => {
        interface Hls {
          loadSource(address: string): void;
          attachMedia(video: HTMLVideoElement): void;
        }
        const video = document.querySelector('video');
        if (!video) return;
        if (address.endsWith('.m3u8')) {
          const hls = new (window as unknown as { Hls: new () => Hls }).Hls();
          hls.loadSource(address);
          hls.attachMedia(video);
        } else {
          video.src = address;
        }
        void video.play();
      }, uri);
      const video = elsewhere.locator('video');
      await expect.poll(() => video.evaluate((v: HTMLVideoElement) => v.currentTime), patient).toBeGreaterThan(1);
      // Reading the picture is only allowed if the headers say so.
      expect(await video.evaluate((v: HTMLVideoElement) => {
        const canvas = document.createElement('canvas');
        canvas.getContext('2d')?.drawImage(v, 0, 0);
        return canvas.toDataURL().length;
      })).toBeGreaterThan(100);
    }

    /** Whether the page may read an address, and whether it may show what's there. */
    const may = (address: string) =>
      elsewhere.evaluate(async (a) => {
        const works = (mode: RequestMode, headers?: HeadersInit) => fetch(a, { mode, headers }).then(() => true, () => false);
        return [await works('cors'), await works('cors', { Range: 'bytes=5-' }), await works('no-cors')];
      }, address);
    const { uri } = await chromecast.status();
    expect(await may(uri)).toEqual([true, true, true]);
    for (const path of ['/device.xml', '/icons/48.png', '/nothing', '/cast/guess/media.mp4', '/cast/guess/index.m3u8']) {
      expect(await may(server.dlna + path), path).toEqual([false, false, false]);
    }
    // Any page can send the web interface a request, but not read the answer.
    for (const path of ['/api/v1/libraries', '/api/v1/setup']) {
      expect((await may(server.url + path)).slice(0, 2), path).toEqual([false, false]);
    }
  } finally {
    site.closeAllConnections();
    site.close();
  }
});
