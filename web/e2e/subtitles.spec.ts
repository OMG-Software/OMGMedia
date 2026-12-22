// Subtitles here and on a TV, with the real server.

import type { ConsoleMessage, Page } from '@playwright/test';
import { checkAccessibility } from './accessibility';
import { expect, playing, pressControl, seek, shownTime, test, type Server } from './server';

test.describe.configure({ timeout: 150_000 });

const patient = { timeout: 45_000 };

/** The lines that the browser shows now. */
const lines = (page: Page) =>
  page.locator('video').evaluate((video: HTMLVideoElement) =>
    Array.from(video.textTracks)
      .filter((t) => t.mode === 'showing')
      .flatMap((t) => Array.from(t.activeCues ?? []))
      .map((cue) => (cue as VTTCue).getCueAsHTML().textContent),
  );

async function openFilm(page: Page, server: Server, name: string) {
  await page.goto(`${server.url}/search?q=${name.split(' ')[0]}`);
  await page.getByRole('link', { name: new RegExp(name) }).click();
}

async function play(page: Page, server: Server, name: string) {
  await openFilm(page, server, name);
  await page.getByRole('button', { name: /^(Play|Resume.*)$/ }).click();
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(0.3);
}

/**
 * What the browser says against its own list boxes. WebKit gives them a style
 * sheet, and then holds it to our content policy.
 */
async function aboutLists(page: Page): Promise<string[]> {
  const said: string[] = [];
  const listen = (m: ConsoleMessage) => said.push(m.text());
  page.on('console', listen);
  const done = page.waitForEvent('console', (m) => m.text() === 'seen');
  await page.evaluate(async () => {
    const list = document.body.appendChild(document.createElement('select'));
    for (let i = 0; i < 3; i++) await new Promise(requestAnimationFrame);
    list.remove();
    console.log('seen');
  });
  await done;
  page.off('console', listen);
  return said;
}

/** Checks that one line is shown, and that it says what time it is. */
async function expectLine(page: Page, say: string) {
  await expect
    .poll(async () => {
      const [shown, time] = [await lines(page), await shownTime(page)];
      const said = shown.length === 1 && shown[0]?.startsWith(say) ? Number(shown[0].slice(say.length)) : NaN;
      return time >= said - 1 && time <= said + 6;
    }, patient)
    .toBe(true);
}

const box = (page: Page) => page.getByRole('dialog', { name: 'Subtitles' });

test('text subtitles switch without a break, and are remembered', async ({ page, server }) => {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => /Content.Security.Policy/i.test(m.text()) && errors.push(m.text()));
  let asked = 0;
  page.on('request', (r) => r.url().endsWith('/playback') && asked++);
  await server.prepare(page.request, 'videos');
  await openFilm(page, server, 'Long Film');
  const known = await aboutLists(page);
  await play(page, server, 'Long Film');
  expect(await lines(page)).toEqual([]);

  await pressControl(page, 'Subtitles');
  await checkAccessibility(page);
  await box(page).getByLabel('Subtitles').selectOption('English');
  await page.keyboard.press('Escape');
  await expectLine(page, 'The time is ');
  await seek(page, 0.5);
  await expect.poll(() => shownTime(page), patient).toBeGreaterThan(40);
  await expectLine(page, 'The time is ');
  await pressControl(page, 'Subtitles');
  await box(page).getByLabel('Subtitles').selectOption('German');
  await page.keyboard.press('Escape');
  await expectLine(page, 'Es ist spät, schöne Grüße: '); // which isn't in UTF-8
  expect((await playing(page)).paused).toBe(false);
  expect(asked).toBe(1);

  await page.keyboard.press('c');
  await expect.poll(() => lines(page)).toEqual([]);
  await page.keyboard.press('c');
  await expectLine(page, 'Es ist spät, schöne Grüße: ');

  // The next film gets the same, or none if it isn't there.
  await page.keyboard.press('Escape');
  await expect(page.locator('video')).toHaveCount(0);
  await page.reload();
  await page.getByRole('button', { name: /^Resume/ }).click();
  await expectLine(page, 'Es ist spät, schöne Grüße: ');
  await page.keyboard.press('Escape');
  await play(page, server, 'Disc Film');
  await expect(page.locator('video')).toHaveCount(1);
  expect(await lines(page)).toEqual([]);
  expect(errors.filter((e) => !known.includes(e))).toEqual([]);
});

test('subtitles keep time in a converted film, and can be drawn', async ({ page, server }) => {
  await server.prepare(page.request, 'videos');
  await play(page, server, 'Disc Film');
  await pressControl(page, 'Subtitles');
  await box(page).getByLabel('Subtitles').selectOption('English');
  await page.keyboard.press('Escape');
  await expectLine(page, 'The time is ');
  await seek(page, 0.7); // the server starts again from there
  await expect.poll(async () => Math.abs((await shownTime(page)) - 70), patient).toBeLessThan(6);
  await expect(page.getByRole('status', { name: 'Loading' })).toHaveCount(0, patient);
  await expectLine(page, 'The time is ');

  // Drawn onto the picture, they're seen only once. The film is dark there.
  const brightest = () =>
    page.locator('video').evaluate((video: HTMLVideoElement) => {
      if (!video.videoWidth) return NaN; // it's between two versions of the film
      const canvas = document.createElement('canvas');
      [canvas.width, canvas.height] = [video.videoWidth, video.videoHeight];
      const context = canvas.getContext('2d');
      context?.drawImage(video, 0, 0);
      const data = Array.from(context?.getImageData(0, canvas.height * 0.75, canvas.width, canvas.height * 0.25).data ?? []);
      return data.reduce((most, value, i) => (i % 4 === 3 ? most : Math.max(most, value)), 0);
    });
  expect(await brightest()).toBeLessThan(210);
  await pressControl(page, 'Subtitles');
  await box(page).getByLabel('Draw them onto the picture').check();
  await expect.poll(brightest, patient).toBeGreaterThan(230);
  expect(await lines(page)).toEqual([]);
  expect(Math.abs((await shownTime(page)) - 72)).toBeLessThan(15);
  await expect(box(page).getByLabel('Draw them onto the picture')).toBeChecked();
  await checkAccessibility(page);
  await box(page).getByLabel('Draw them onto the picture').uncheck();
  await expect.poll(brightest, patient).toBeLessThan(210);
  await page.keyboard.press('Escape');
  await expectLine(page, 'The time is ');
});

test('subtitles inside a film, and those that are pictures', async ({ page, server }) => {
  await server.prepare(page.request, 'samples');
  await openFilm(page, server, 'subs-text');
  await expect(page.getByRole('article')).toContainText('Subtitles');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await pressControl(page, 'Subtitles');
  const choice = box(page).getByLabel('Subtitles');
  const names = await choice.locator('option').allTextContents();
  expect(names.length).toBe(4);
  await choice.selectOption({ index: 1 });
  await page.keyboard.press('Escape');
  const all = () => page.locator('video').evaluate((v: HTMLVideoElement) => v.textTracks[0]?.cues?.length ?? 0);
  await expect.poll(all, patient).toBeGreaterThan(0);
  await page.keyboard.press('Escape');

  await openFilm(page, server, 'subs-pgs');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await pressControl(page, 'Subtitles');
  const answer = page.waitForResponse((r) => r.url().endsWith('/playback') && r.request().postData()?.includes('"subtitle":"e') === true, patient);
  await choice.selectOption({ index: 1 });
  await answer;
  await expect(box(page)).toContainText('The subtitles are pictures, which have to be drawn onto the film.', patient);
  await checkAccessibility(page);
  await page.keyboard.press('Escape');
  // They're a white box at the bottom, for most of the film.
  await expect
    .poll(
      () =>
        page.locator('video').evaluate(async (video: HTMLVideoElement) => {
          video.pause();
          if (Math.abs(video.currentTime - 1) > 0.1) {
            const there = new Promise((done) => video.addEventListener('seeked', done, { once: true }));
            video.currentTime = 1;
            await Promise.race([there, new Promise((done) => setTimeout(done, 2000))]);
          }
          const canvas = document.createElement('canvas');
          [canvas.width, canvas.height] = [320, 180];
          const context = canvas.getContext('2d');
          context?.drawImage(video, 0, 0, 320, 180);
          return Math.min(...[100, 160, 220].map((x) => Math.min(...(context?.getImageData(x, 152, 1, 1).data.slice(0, 3) ?? [0]))));
        }),
      patient,
    )
    .toBeGreaterThan(220);
});

test('subtitles go along to a TV', async ({ page, server, tv }) => {
  await server.prepare(page.request, 'videos');
  await play(page, server, 'Long Film');
  await pressControl(page, 'Subtitles');
  await box(page).getByLabel('Subtitles').selectOption('German');
  await page.keyboard.press('Escape');
  await pressControl(page, 'Play on a device');
  await page.getByRole('dialog', { name: 'Play on a device' }).getByRole('button', { name: tv.name }).click(patient);
  const bar = page.getByRole('region', { name: `Playing on ${tv.name}` });
  await expect(bar.getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  const given = async () => (await tv.status()).subtitles;
  await expect.poll(given, patient).toContain('00:00:05,000 --> 00:00:10,000\r\nEs ist spät, schöne Grüße: 5');

  await bar.getByRole('button', { name: /Show the remote control/ }).click();
  const remote = page.getByRole('dialog', { name: 'Long Film' });
  await expect(remote).toContainText(`${tv.name} doesn't say whether it shows subtitles`);
  await checkAccessibility(page);
  await remote.getByLabel('Subtitles').selectOption('English');
  await expect.poll(given, patient).toContain('<i>time</i> is 5');
  await expect(remote.getByLabel('Subtitles')).toHaveValue(/^s\d+$/);
  await expect(remote.getByRole('button', { name: 'Pause' })).toBeEnabled(patient);

  await remote.getByLabel('Draw them onto the picture').click();
  await expect(remote.getByLabel('Draw them onto the picture')).toBeChecked();
  await expect(remote).toContainText('you chose to have the subtitles drawn onto the film', patient);
  await expect.poll(given, patient).toBe('');
  await expect(remote.getByRole('button', { name: 'Pause' })).toBeEnabled(patient);
  await remote.getByLabel('Subtitles').selectOption('Off');
  await expect(remote).toContainText('The file is sent as it is', patient);
  await remote.getByRole('button', { name: 'Stop' }).click();
  await expect(bar).toHaveCount(0, patient);
});
