// Playing what browsers can't, by converting it, with the real server.

import type { Page } from '@playwright/test';
import { checkAccessibility } from './accessibility';
import { expect, playing, pressControl, seek, shownTime, test, type Server } from './server';

test.describe.configure({ timeout: 150_000 });

const patient = { timeout: 45_000 }; // converting takes a small machine a while

const film = (page: Page) => page.getByRole('dialog').filter({ has: page.locator('video') });

async function openFilm(page: Page, server: Server, name: string) {
  await page.goto(`${server.url}/search?q=${name.split(' ')[0]}`);
  await page.getByRole('link', { name: new RegExp(name) }).click();
}

async function play(page: Page, server: Server, name: string) {
  await openFilm(page, server, name);
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(0.3);
}

/** What time the picture says it is. See makeVideos. */
function pictureTime(page: Page): Promise<number> {
  return page.locator('video').evaluate((video: HTMLVideoElement) => {
    const canvas = document.createElement('canvas');
    canvas.width = canvas.height = 1;
    const context = canvas.getContext('2d');
    context?.drawImage(video, 0, 0, 1, 1);
    const grey = context?.getImageData(0, 0, 1, 1).data[1] ?? 0;
    return ((grey * 219) / 255 + 16 - 20) / 2;
  });
}

/** Waits until it plays at a time, and checks that the picture agrees. */
async function expectAt(page: Page, time: number) {
  await expect.poll(async () => Math.abs((await shownTime(page)) - time), patient).toBeLessThan(6);
  await expect(page.getByRole('status', { name: 'Loading' })).toHaveCount(0, patient);
  await expect
    .poll(async () => {
      const [picture, shown] = [await pictureTime(page), await shownTime(page)];
      return Math.abs(picture - shown);
    }, patient)
    .toBeLessThan(2);
}

test('every kind of film plays', async ({ page, server }) => {
  test.setTimeout(400_000);
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => /Content.Security.Policy/i.test(m.text()) && errors.push(m.text()));
  const { samples } = await server.prepare(page.request, 'samples');
  const { items } = (await (await page.request.get(`${server.url}/api/v1/libraries/${samples}/items?limit=100`)).json()) as {
    items: { id: number; title: string; duration: number }[];
  };
  // What no browser plays has to say so. Whether others need it depends.
  const always: Record<string, RegExp> = {
    'h264-dts': /DTS sound isn't supported/,
    'mpeg2-ac3': /MPEG-2 video isn't supported/,
    'mpeg4-mp3': /AVI files aren't supported/,
    truncated: /DTS sound isn't supported/,
  };
  const never = ['h264-aac', 'vfr', 'rotated'];
  const seen: string[] = [];
  for (const item of items) {
    await test.step(item.title, async () => {
      await page.goto(`${server.url}/item/${item.id}`);
      const answer = page.waitForResponse((r) => r.url().endsWith(`/items/${item.id}/playback`), patient);
      await page.getByRole('button', { name: 'Play', exact: true }).click();
      const { method, reasons } = (await (await answer).json()) as { method: string; reasons: string[] };
      await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(0.3);
      expect((await playing(page)).width).toBeGreaterThan(0);
      seen.push(item.title);
      const converted = method !== 'direct';
      expect(reasons.length > 0).toBe(converted);
      if (converted) {
        await expect(film(page)).toContainText(`Converted: ${reasons.join(', ')}`);
      } else {
        await expect(film(page)).not.toContainText('Converted');
      }
      const why = Object.entries(always).find(([name]) => item.title.startsWith(name))?.[1];
      if (why) expect(reasons.join(', ')).toMatch(why);
      if (never.some((name) => item.title.startsWith(name))) expect(method).toBe('direct');
      const [width, height] = await page.locator('video').evaluate((v: HTMLVideoElement) => [v.videoWidth, v.videoHeight]);
      if (item.title.startsWith('rotated')) expect(height).toBeGreaterThan(width ?? 0);
    });
  }
  expect(seen.length).toBe(items.length);
  expect(seen.length).toBeGreaterThanOrEqual(12);
  expect(errors).toEqual([]);
});

test('a converted film goes anywhere, and resumes', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await play(page, server, 'Disc Film');
  await expect(film(page)).toContainText("Converted: DTS sound isn't supported");
  expect((await playing(page)).width).toBe(640);

  await seek(page, 0.7);
  await expectAt(page, 70);
  await seek(page, 0.2); // before where the server started again
  await expectAt(page, 20);
  const duration = await page.getByRole('slider', { name: 'Position' }).getAttribute('max');
  expect(Math.abs(Number(duration) - 100)).toBeLessThan(1);

  // The keyboard skips from where it says it is.
  const before = await shownTime(page);
  await page.keyboard.press('ArrowRight');
  await expectAt(page, before + 11);
  await seek(page, 0.5);
  await expectAt(page, 50);
  await page.keyboard.press('k');
  await expect.poll(async () => (await playing(page)).paused).toBe(true);
  await pressControl(page, 'Quality');
  await checkAccessibility(page);
  const box = page.getByRole('dialog', { name: 'Quality' });
  await expect(box).toContainText("DTS sound isn't supported");
  await expect(box).toContainText('The picture is the original');
  await box.getByLabel('Quality').selectOption('360p');
  await expect(box).toContainText('you chose at most 360p', patient);
  await expect(box).toContainText('The picture is converted to H.264, 480×360');
  await page.keyboard.press('Escape');
  await expect(box).toHaveCount(0);
  await expect.poll(async () => (await playing(page)).width, patient).toBe(480);
  expect((await playing(page)).paused).toBe(true); // as it was
  await page.keyboard.press('k');
  await expectAt(page, 52);

  await page.keyboard.press('Escape');
  await expect(page.locator('video')).toHaveCount(0);
  await expect(page.getByRole('button', { name: /Resume from 0:5\d/ })).toBeVisible();
  // Nothing is left running for it.
  const jobs = async () => ((await (await page.request.get(`${server.url}/api/v1/transcodes`)).json()) as { jobs: unknown[] }).jobs.length;
  await expect.poll(jobs, patient).toBe(0);

  await page.reload();
  await page.getByRole('button', { name: /Resume from 0:5\d/ }).click();
  await expectAt(page, 54);
  expect((await playing(page)).width).toBe(480); // this browser remembers

  await seek(page, 0.97);
  await expect.poll(async () => (await playing(page)).paused, patient).toBe(true);
  await expect.poll(() => shownTime(page), patient).toBeGreaterThan(97);
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Watched', exact: true })).toHaveAttribute('aria-pressed', 'true', patient);
});

test('a converted film carries on after the server has forgotten it', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  const asked = page.waitForRequest((r) => r.url().endsWith('/playback'));
  await play(page, server, 'Disc Film');
  const { player } = (await asked).postDataJSON() as { player: string };
  expect((await page.request.delete(`${server.url}/api/v1/players/${player}`)).status()).toBe(204);
  await seek(page, 0.8);
  await expectAt(page, 80);

  // The same goes for a server that has restarted.
  await server.restart();
  await seek(page, 0.3);
  await expectAt(page, 30);
  await expect(film(page).getByRole('alert')).toHaveCount(0);
});

for (const broken of ['0.m4s', '1.m4s']) {
  test(`a converted film plays on after ${broken} arrives damaged`, async ({ page, server }) => {
    await server.prepare(page.request, 'videos');
    let damaged = false;
    await page.route(`**/streams/**/${broken}`, async (route) => {
      if (damaged) return route.continue(); // some browsers skip it, and others ask again
      damaged = true;
      const response = await route.fetch();
      const body = await response.body();
      // Whole boxes, so that hls.js passes it on, but nonsense for the decoder.
      body.fill(0xff, body.indexOf('mdat') + 4);
      await route.fulfill({ response, body });
    });
    await openFilm(page, server, 'Disc Film');
    await page.getByRole('button', { name: 'Play', exact: true }).click();
    await expect.poll(() => shownTime(page), patient).toBeGreaterThan(8);
    expect(damaged).toBe(true);
    await expect(film(page).getByRole('alert')).toHaveCount(0);
  });
}

test('a converted film moves to a TV and back', async ({ page, server, tv }) => {
  await server.prepare(page.request, 'videos');
  await play(page, server, 'Disc Film');
  await seek(page, 0.4);
  await expectAt(page, 40);
  await pressControl(page, 'Play on a device');
  await page.getByRole('dialog', { name: 'Play on a device' }).getByRole('button', { name: tv.name }).click(patient);
  const bar = page.getByRole('region', { name: `Playing on ${tv.name}` });
  await expect(bar.getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  const onTV = async () => {
    const [minutes = 0, seconds = 0] = ((await bar.locator('.position span').first().textContent()) ?? '').split(':').map(Number);
    return minutes * 60 + seconds;
  };
  await expect.poll(onTV, patient).toBeGreaterThan(38);
  expect(await onTV()).toBeLessThan(75);

  await bar.getByRole('button', { name: /Show the remote control/ }).click();
  const remote = page.getByRole('dialog', { name: 'Disc Film' });
  await expect(remote).toContainText('The server converts this file while it plays');
  await checkAccessibility(page);
  await remote.getByLabel('Quality').selectOption('360p');
  await expect(remote).toContainText('you chose at most 360p', patient);
  await expect(remote.getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  await remote.getByRole('button', { name: 'Pause' }).click();
  await expect(remote).toContainText('Paused on', patient);
  const paused = await onTV();
  expect(paused).toBeGreaterThan(38);
  await remote.getByRole('button', { name: 'Play here instead' }).click();
  await expect(bar).toHaveCount(0, patient);
  await expectAt(page, paused);
});

test('a converted recording plays, and goes anywhere', async ({ page, server, browserName }) => {
  test.skip(browserName === 'webkit', 'it plays the original');
  await server.prepare(page.request, 'talks');
  await page.goto(`${server.url}/search?q=lecture`);
  await page.getByRole('main').getByRole('button', { name: /Lecture/ }).click();
  const bar = page.getByRole('region', { name: 'Now playing' });
  const time = () => shownTime(page);
  await expect.poll(time, patient).toBeGreaterThan(0);
  await bar.getByRole('button', { name: 'Why it is converted' }).click();
  const box = page.getByRole('dialog', { name: 'Why this is converted' });
  await expect(box).toContainText('ALAC sound');
  await checkAccessibility(page);
  await page.keyboard.press('Escape');
  await seek(page, 0.9);
  await expect.poll(time, patient).toBeGreaterThan(631);
  expect(await time()).toBeLessThan(645);
});

test('an admin sees what is converted, and can stop it', async ({ page, server, context }) => {
  await server.prepare(page.request, 'videos');
  await play(page, server, 'Disc Film');
  await pressControl(page, 'Quality');
  await page.getByRole('dialog', { name: 'Quality' }).getByLabel('Quality').selectOption('360p');
  await page.keyboard.press('Escape');
  await expect.poll(async () => (await playing(page)).width, patient).toBe(480);

  const settings = await context.newPage();
  await settings.goto(`${server.url}/settings`);
  const job = settings.getByRole('list', { name: 'Being converted' }).getByRole('listitem');
  await expect(job).toHaveCount(1);
  await expect(job).toContainText('Disc Film');
  await expect(job).toContainText('For jo');
  await expect(job).toContainText("Why: DTS sound isn't supported");
  await expect(job).toContainText('× as fast', patient);
  await checkAccessibility(settings);
  await job.getByRole('button', { name: 'Stop' }).click();
  await expect(job).toHaveCount(0);

  await seek(page, 0.9);
  await expect(film(page).getByRole('alert')).toContainText('stopped', patient);
  await checkAccessibility(page);
});
