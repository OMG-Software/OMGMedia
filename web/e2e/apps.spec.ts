import type { APIRequestContext } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import { checkAccessibility } from './accessibility';
import { admin, expect, test } from './server';

interface Song {
  id: string;
  title: string;
  albumId: string;
}

interface Answer {
  status: string;
  error?: { code: number };
  searchResult3?: { song: Song[] };
  playlist?: { id: string };
  playlists?: { playlist: { name: string; songCount: number }[] };
  starred2?: { album: { name: string }[]; song: Song[] };
}

/** Asks for things as a music app does, knowing only what the page shows. */
function connect(request: APIRequestContext, address: string, user: string, password: string) {
  return async (method: string, params: Record<string, string> = {}) => {
    const salt = randomBytes(8).toString('hex');
    const token = createHash('md5').update(password + salt).digest('hex');
    const query = new URLSearchParams({ u: user, t: token, s: salt, v: '1.16.1', c: 'Test Player', f: 'json', ...params });
    const answer = await request.get(`${address}/rest/${method}.view?${query}`);
    return ((await answer.json()) as { 'subsonic-response': Answer })['subsonic-response'];
  };
}

test('connecting a music app, and removing it again', async ({ page, server, playwright }) => {
  const { music } = await server.prepare(page.request, 'music');
  await page.goto(server.url);
  await page.getByRole('link', { name: 'Settings' }).click();
  await page.getByRole('link', { name: 'Music apps' }).click();
  await expect(page.getByRole('heading', { name: 'Connect an app' })).toBeVisible();
  await expect(page.getByText('nothing is encrypted')).toBeVisible();
  // This server only listens to its own machine, so there's no address to give.
  await expect(page.getByText('This server only listens to its own machine now')).toBeVisible();
  await checkAccessibility(page);

  await page.getByRole('button', { name: 'Make an app password' }).click();
  await page.getByLabel('What is it for?').fill('Phone');
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Make password' }).click();
  const shown = page.getByRole('dialog', { name: 'Your app password' });
  const password = (await shown.locator('code').textContent()) ?? '';
  expect(password).toMatch(/^[a-z2-9]{20}$/); // the gaps are only for the eye
  await checkAccessibility(page);
  await shown.getByRole('button', { name: 'Done' }).click();
  const list = page.getByRole('list', { name: 'App passwords' });
  await expect(list).toContainText('not used yet');

  // The app has none of the browser's cookies.
  const request = await playwright.request.newContext();
  const ask = connect(request, server.url, admin.name, password);
  expect((await ask('ping')).status).toBe('ok');
  await expect(list).toContainText('Used within the last hour by Test Player');
  await checkAccessibility(page);
  const songs = (await ask('search3', { query: '' })).searchResult3?.song ?? [];
  expect(songs).toHaveLength(3); // in no order that can be relied on
  const [first, second, third] = [1, 2, 3].map((n) => songs.find((s) => s.title === `Song ${n}`));
  if (!first || !second || !third) throw new Error('no songs');

  // What it changes shows here at once.
  await page.getByRole('link', { name: 'Playlists' }).first().click();
  await expect(page.getByText('No playlists yet')).toBeVisible();
  const made = await ask('createPlaylist', { name: 'From the phone', songId: first.id });
  await page.getByRole('link', { name: /From the phone.*1 item/ }).click();
  await expect(page.getByRole('main')).toContainText(first.title);
  await expect(page.getByRole('main')).not.toContainText(second.title);
  await ask('updatePlaylist', { playlistId: made.playlist?.id ?? '', songIdToAdd: second.id });
  await expect(page.getByRole('main')).toContainText(second.title);
  await expect(page.getByLabel('Starred')).toHaveCount(0);
  await ask('star', { id: second.id });
  await expect(page.getByLabel('Starred')).toHaveCount(1);
  await checkAccessibility(page);

  // And the other way round.
  await page.goto(`${server.url}/library/${music}`);
  await page.getByRole('link', { name: /First Album/ }).click();
  await page.getByRole('button', { name: 'Star', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Starred', exact: true })).toHaveAttribute('aria-pressed', 'true');
  await checkAccessibility(page);
  expect((await ask('getStarred2')).starred2).toMatchObject({ album: [{ name: 'First Album' }], song: [{ id: second.id }] });
  await ask('unstar', { albumId: second.albumId });
  await expect(page.getByRole('button', { name: 'Star', exact: true })).toBeVisible();

  // A song's page, by way of the player.
  await page.getByRole('button', { name: /Song 3/ }).click(); // which is long enough to stay there
  await page.getByRole('region', { name: 'Now playing' }).getByRole('link').click();
  await expect(page.getByRole('heading', { name: third.title })).toBeVisible();
  await ask('scrobble', { id: third.id });
  await expect(page.getByText('played 1 time in apps')).toBeVisible();
  await checkAccessibility(page);

  await page.goto(`${server.url}/apps`);
  await page.getByRole('button', { name: 'Remove Phone' }).click();
  await page.getByRole('button', { name: 'Remove app password' }).click();
  await expect(page.getByText('None yet.')).toBeVisible();
  expect((await ask('ping')).error?.code).toBe(40);
  await request.dispose();
});
