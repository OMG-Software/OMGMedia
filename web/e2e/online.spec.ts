// Posters and album covers from the internet. No test contacts that: these use
// a server of their own, built to know only a program that pretends to be the
// services, on this machine.

import type { Locator, Page } from '@playwright/test';
import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { createInterface } from 'node:readline';
import { checkAccessibility } from './accessibility';
import { end, expect, pageErrors, said, Server, test as base } from './server';

const patient = { timeout: 30_000 };
const key = '0123456789abcdef'.repeat(2); // what the pretend TMDB takes
const catalogue = {
  Films: [
    { Title: 'Long Film', Year: 2020 },
    { Title: 'Disc Film', Year: 2003 },
  ],
  Series: [{ Title: 'Harbour', Year: 2010 }],
  Albums: [{ Artist: 'The Testers', Title: 'First Album', Year: 2001 }],
};

/** The pretend services, and what they were asked. */
class Internet {
  readonly heard: { host: string; path: string; query: Record<string, string[]> }[] = [];
  private child?: ChildProcess;
  constructor(
    private program: string,
    readonly authority: string,
  ) {}

  async start(): Promise<string> {
    const child = spawn(this.program, ['-ca', this.authority, '-key', key, '-catalogue', JSON.stringify(catalogue)], { stdio: ['ignore', 'pipe', 'pipe'] });
    this.child = child;
    createInterface({ input: child.stdout }).on('line', (line) => {
      const said = JSON.parse(line) as (typeof this.heard)[number];
      if (said.host) this.heard.push(said);
    });
    return said(child, /"address":"([^"]+)"/);
  }

  stop() {
    return end(this.child);
  }

  /** The services that were asked something. */
  hosts() {
    return [...new Set(this.heard.map((r) => r.host))].sort();
  }
}

const test = base.extend<{ internet: Internet }, { programs: string }>({
  programs: [
    // eslint-disable-next-line no-empty-pattern -- Playwright insists on the braces
    async ({}, use) => {
      const folder = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-online-'));
      execFileSync('go', ['build', '-tags', 'pretendonline', '-o', folder + '/', './cmd/omgmedia', './internal/fakeonline/pretendservices'], { cwd: resolve('..'), stdio: 'inherit' });
      await use(folder);
      rmSync(folder, { recursive: true });
    },
    { scope: 'worker', timeout: 180_000 },
  ],
  internet: async ({ programs, folder }, use) => {
    const internet = new Internet(join(programs, 'pretendservices'), join(folder, 'authority.pem'));
    await use(internet);
    await internet.stop();
  },
  server: async ({ media, programs, internet }, use) => {
    const data = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-data-'));
    const address = await internet.start();
    const server = new Server(data, media, join(programs, 'omgmedia'), { OMGMEDIA_PRETEND_ONLINE: address, OMGMEDIA_PRETEND_ONLINE_CA: internet.authority });
    await server.start();
    await use(server);
    await server.stop();
    rmSync(data, { recursive: true });
  },
});
test.describe.configure({ timeout: 90_000 });

const section = (page: Page) => page.locator('section').filter({ has: page.getByRole('heading', { name: 'Pictures from the internet' }) });
/** The poster-shaped picture in a card, as opposed to a frame of a film. */
const poster = (page: Page, name: RegExp): Locator => page.getByRole('link', { name }).locator('.picture.tall img');

async function editLibrary(page: Page, name: string, change: (dialog: Locator) => Promise<void>) {
  await page.getByRole('main').getByRole('listitem').filter({ hasText: name }).getByRole('button', { name: 'Edit' }).click();
  const dialog = page.getByRole('dialog');
  await change(dialog);
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog).toHaveCount(0);
}

/** The files with pictures that the server keeps. */
const kept = (server: Server) => readdirSync(join(server.data, 'online'));

test('one library gets posters, and no other', async ({ page, context, server, internet }) => {
  const errors = pageErrors(page, server);
  const ids = await server.prepare(page.request, 'videos', 'music');
  const watching = await context.newPage();
  await watching.goto(`${server.url}/library/${ids.videos}/series`);
  await expect(watching.locator('.wide').getByRole('link', { name: /Harbour/ })).toBeVisible();
  await expect(poster(watching, /Harbour/)).toHaveCount(0);

  await page.goto(`${server.url}/settings`);
  await expect(section(page)).toContainText('No library gets posters');
  await page.getByRole('button', { name: 'Add a library' }).click();
  const online = page.getByLabel('Get posters from the internet');
  await expect(online).not.toBeChecked();
  await page.getByLabel('Photos').check();
  await expect(online).toHaveCount(0);
  await expect(page.getByLabel(/from the internet/)).toHaveCount(0);
  await page.getByLabel('Music', { exact: true }).check();
  await expect(page.getByLabel('Get album covers from the internet')).toBeVisible();
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Cancel' }).click();
  expect(internet.heard).toEqual([]); // until a box is ticked, nothing leaves

  await editLibrary(page, 'Films', async (dialog) => {
    await dialog.getByLabel('Get posters from the internet').check();
    await expect(dialog).toContainText('Films also need a free key from TMDB');
    await checkAccessibility(page);
  });
  // Nobody reloads the page.
  await expect(poster(watching, /Harbour/)).toBeVisible(patient);
  await expect(section(page).getByRole('list', { name: /Libraries/ }).getByRole('listitem')).toContainText(/1 found · .* films can't be looked for without a key/, patient);
  await checkAccessibility(page);
  await checkAccessibility(watching);
  expect(internet.hosts()).toEqual(['api.tvmaze.com', 'static.tvmaze.com']);

  // Films need a key, which is tried out first.
  await watching.goto(`${server.url}/library/${ids.videos}`);
  await expect(watching.getByRole('link', { name: /Long Film/ })).toBeVisible();
  const field = section(page).getByLabel('Key for TMDB');
  await field.fill('f'.repeat(32));
  await section(page).getByRole('button', { name: 'Use this key' }).click();
  await expect(section(page).getByRole('alert')).toContainText("TMDB doesn't accept");
  await field.fill(key);
  await section(page).getByRole('button', { name: 'Use this key' }).click();
  await expect(section(page)).toContainText("There's a key for TMDB");
  await expect(field).toHaveCount(0);
  await expect(poster(watching, /Long Film/)).toBeVisible(patient);
  await expect(poster(watching, /Disc Film/)).toBeVisible(patient);
  // It's shown whole among the wide pictures.
  const [card, inside] = await Promise.all(['.card-picture', 'img'].map((part) => watching.getByRole('link', { name: /Long Film/ }).locator(part).boundingBox()));
  expect(inside?.height).toBeCloseTo(card?.height ?? 0, 0);
  await expect(poster(watching, /Long Film/)).toHaveCSS('object-fit', 'contain');
  await expect(poster(watching, /Open Film/)).toHaveCount(0); // TMDB doesn't know it
  await expect(poster(watching, /S1 E1|S01E01|Episode/)).toHaveCount(0);
  await checkAccessibility(watching);
  await page.reload();
  await expect(section(page)).toContainText("There's a key for TMDB");
  expect(await page.content()).not.toContain(key);
  expect(await (await page.request.get(`${server.url}/api/v1/online`)).text()).not.toContain(key);
  expect(statSync(join(server.data, 'tmdb.key')).mode & 0o777).toBe(0o600);

  // Not the right one.
  await watching.getByRole('link', { name: /Long Film/ }).click();
  await expect(watching.locator('.item .picture.tall')).toBeVisible();
  await watching.getByRole('button', { name: 'Edit' }).click();
  const dialog = watching.getByRole('dialog');
  await expect(dialog).toContainText('The server got its poster from the internet.');
  await checkAccessibility(watching);
  await dialog.getByRole('button', { name: 'Not this one' }).click();
  await expect(dialog).toContainText('You turned down its poster');
  await expect(watching.locator('.picture.tall')).toHaveCount(0);
  await dialog.getByRole('button', { name: 'Look again' }).click();
  await expect(dialog.locator('.picture.tall')).toBeVisible(patient);
  await expect(dialog.getByRole('button', { name: 'Not this one' })).toBeVisible();
  await dialog.getByRole('button', { name: 'Cancel' }).click();

  // Without the key, only what came from TMDB goes.
  await section(page).getByRole('button', { name: 'Remove key' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove key' }).click();
  await expect(section(page).getByLabel('Key for TMDB')).toBeVisible();
  await expect(watching.locator('.picture.tall')).toHaveCount(0);
  await expect.poll(() => kept(server).length).toBe(1);
  await watching.goto(`${server.url}/library/${ids.videos}/series`);
  await expect(poster(watching, /Harbour/)).toBeVisible();

  // Nor is anything left once the box is no longer ticked.
  await editLibrary(page, 'Films', (dialog) => dialog.getByLabel('Get posters from the internet').uncheck());
  await expect(poster(watching, /Harbour/)).toHaveCount(0);
  await expect(watching.getByRole('link', { name: /Harbour/ })).toBeVisible();
  await expect.poll(() => kept(server)).toEqual([]);
  expect(internet.hosts()).toEqual(['api.themoviedb.org', 'api.tvmaze.com', 'image.tmdb.org', 'static.tvmaze.com']); // and never one for music
  expect(errors).toEqual([]);
});

test('an album gets its cover, which guests see too', async ({ page, browser, server, internet }) => {
  const ids = await server.prepare(page.request, 'music');
  const api = `${server.url}/api/v1`;
  expect((await page.request.put(`${api}/guests`, { data: { enabled: true } })).status()).toBe(200);
  expect((await page.request.patch(`${api}/libraries/${ids.music}`, { data: { public: true } })).status()).toBe(200);
  const guests = await browser.newContext();
  const guest = await guests.newPage();
  await guest.goto(`${server.url}/library/${ids.music}`);
  const album = (p: Page) => p.getByRole('link', { name: /First Album/ });
  await expect(album(guest)).toBeVisible();
  await expect(album(guest).locator('img')).toHaveCount(0);

  await page.goto(`${server.url}/settings`);
  await editLibrary(page, 'Songs', (dialog) => dialog.getByLabel('Get album covers from the internet').check());
  await expect(album(guest).locator('img')).toBeVisible(patient);
  await album(guest).click();
  await expect(guest.getByRole('button', { name: 'Play' })).toBeVisible();
  await expect(guest.getByRole('button', { name: 'Picture' })).toHaveCount(0); // only for admins
  await guests.close();

  await page.goto(`${server.url}/library/${ids.music}`);
  await album(page).click();
  await expect(page.locator('.heading .picture img')).toBeVisible();
  await page.getByRole('button', { name: 'Picture' }).click();
  await expect(page.getByRole('dialog')).toContainText('The server got the cover of its album');
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Not this one' }).click();
  await expect(page.getByRole('dialog')).toContainText('You turned down');
  await expect(page.locator('.picture img')).toHaveCount(0);
  await expect.poll(() => kept(server)).toEqual([]);

  // Asked once, for all of its songs.
  expect(internet.heard.map((r) => r.host)).toEqual(['musicbrainz.org', 'coverartarchive.org', 'archive.org', 'pretend.archive.org']);
  expect(internet.heard[0]?.query.query).toEqual(['releasegroup:(first album) AND artist:(the testers)']);
});

test('the program that people get has no way to pretend', () => {
  expect(readFileSync(resolve('../bin/omgmedia')).includes('OMGMEDIA_PRETEND')).toBe(false);
});
