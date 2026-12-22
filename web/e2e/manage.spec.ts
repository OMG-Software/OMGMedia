// Changing what's in the libraries, and playlists. The tests that change files
// have a copy of their own.

import type { Locator, Page } from '@playwright/test';
import { copyFileSync, existsSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { checkAccessibility } from './accessibility';
import { Browsing, browseAll } from './dlna';
import { addWritable, admin, expect, logIn, playing, test } from './server';

test.describe.configure({ timeout: 120_000 });

const patient = { timeout: 30_000 }; // for whatever makes the server read files
const part = 8 << 20;

/** The files in a library, without the folder that's the server's own. */
const files = (root: string) =>
  readdirSync(root, { recursive: true, withFileTypes: true })
    .filter((f) => f.isFile())
    .map((f) => join(f.parentPath, f.name).slice(root.length + 1))
    .filter((name) => !name.startsWith('.omgmedia'))
    .sort();


/** Chooses files to upload. */
const choose = (page: Page, ...paths: string[]) => page.getByLabel('Choose files').setInputFiles(paths);
const jobs = (page: Page) => page.getByRole('list', { name: 'Uploading' }).getByRole('listitem');

/** Fills in a dialog that's open. */
async function answer(page: Page, button: string, fields: Record<string, string> = {}) {
  const dialog = page.getByRole('dialog');
  for (const [name, value] of Object.entries(fields)) await dialog.getByLabel(name, { exact: true }).fill(value);
  await dialog.getByRole('button', { name: button, exact: true }).click();
  await expect(dialog).toHaveCount(0, patient);
}

// The exit check of milestone M8, with a pretend TV.
test('a film is uploaded, edited, renamed, deleted and restored while a TV browses', async ({ page, server, folder }) => {
  await server.prepare(page.request);
  const library = await addWritable(page.request, server, 'videos', folder, true);
  const film = join(folder, 'New Film (2022).mp4');
  copyFileSync(join(library.root, 'Harbour/Harbour S01E01.mp4'), film);
  writeFileSync(join(folder, 'New Film (2022).en.srt'), '1\n00:00:00,000 --> 00:00:02,000\nHello\n\n');
  const before = files(library.root);
  // It opens the other files. This one can't be changed while a TV has it open.
  const ours = /New|Better/;
  const tv = new Browsing(server.dlna, ours);
  const seen = async () => [...(await browseAll(server.dlna)).values()].filter((i) => ours.test(i.title));
  await tv.goRound();
  expect(await seen()).toEqual([]);

  // Upload it, with its subtitles, to a new folder.
  await page.goto(`${server.url}/library/${library.id}`);
  await page.getByRole('link', { name: 'Upload' }).click();
  await page.getByLabel('New folder here').fill('Added');
  await checkAccessibility(page);
  await choose(page, film, join(folder, 'New Film (2022).en.srt'));
  await expect(jobs(page).filter({ hasText: 'Done' })).toHaveCount(2, patient);
  await checkAccessibility(page);
  await expect.poll(async () => (await seen()).map((i) => i.title), patient).toEqual(['New Film']);
  const [first] = await seen();
  await tv.goRound();

  // Edit it, and choose a picture.
  await page.goto(`${server.url}/library/${library.id}`);
  await page.getByRole('link', { name: /New Film/ }).click();
  await page.getByRole('button', { name: 'Mark as watched' }).click();
  await page.getByRole('button', { name: 'Edit' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('Title')).toHaveValue('New Film');
  await checkAccessibility(page);
  await dialog.getByLabel('Choose a picture').setInputFiles({ name: 'cover.png', mimeType: 'image/png', buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64') });
  await expect(dialog.getByRole('button', { name: 'Use the original' })).toBeVisible(patient);
  await answer(page, 'Save', { Title: 'Better Film' });
  await expect(page.getByRole('heading', { name: 'Better Film' })).toBeVisible();
  await expect.poll(async () => (await seen()).map((i) => i.title), patient).toEqual(['Better Film']);
  await tv.goRound();

  // Rename it. Its subtitles go with it.
  await page.getByRole('button', { name: 'Rename or move' }).click();
  await expect(dialog.getByLabel('File name')).toHaveValue('New Film (2022)');
  await checkAccessibility(page);
  await dialog.getByLabel('File name').fill('../Out');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog.getByRole('alert')).toBeVisible();
  await answer(page, 'Save', { 'File name': 'Renamed Film (2022)' });
  await expect(page.getByText('Added/Renamed Film (2022).mp4')).toBeVisible();
  expect(files(library.root)).toEqual([...before, 'Added/Renamed Film (2022).en.srt', 'Added/Renamed Film (2022).mp4'].sort());
  expect((await seen())[0]?.id).toBe(first?.id);
  await tv.goRound();

  // Delete it.
  await page.getByRole('button', { name: 'Delete' }).click();
  await checkAccessibility(page);
  await answer(page, 'Move to the trash');
  await expect(page.getByRole('heading', { name: 'Films' })).toBeVisible();
  await expect(page.getByRole('link', { name: /Better Film/ })).toHaveCount(0);
  expect(await seen()).toEqual([]);
  expect(files(library.root)).toEqual(before);
  await tv.goRound();

  // And bring it back.
  await page.getByRole('link', { name: 'Trash' }).click();
  await page.getByRole('checkbox', { name: /Better Film/ }).check();
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Put back' }).click();
  await checkAccessibility(page);
  await answer(page, 'Put back');
  await expect(page.getByText('The trash is empty')).toBeVisible();
  await page.goBack();
  const again = page.getByRole('link', { name: /Better Film/ });
  await expect(again.getByLabel('Watched')).toBeVisible();
  await again.click();
  await expect(page.getByText('English, in a separate file')).toBeVisible();

  // A full scan changes nothing.
  await page.request.post(`${server.url}/api/v1/libraries/${library.id}/scan`);
  await tv.goRound();
  const [last] = await seen();
  expect(last).toEqual({ ...first, title: 'Better Film' });
  expect(readFileSync(join(library.root, 'Added/Renamed Film (2022).mp4')).equals(readFileSync(film))).toBe(true);
  await tv.stop();
});

test('files are uploaded from the library that they go to', async ({ page, server, folder }) => {
  await server.prepare(page.request);
  const library = await addWritable(page.request, server, 'videos', folder);
  const readOnly = (writable: boolean) => page.request.patch(`${server.url}/api/v1/libraries/${library.id}`, { data: { writable } });
  expect((await readOnly(false)).status()).toBe(200);
  const before = files(library.root);
  const [film, episode] = [join(folder, 'Brought Along (2021).mp4'), join(folder, 'Harbour S09E09.mp4')];
  copyFileSync(join(library.root, 'Harbour/Harbour S01E01.mp4'), film);
  copyFileSync(film, episode);

  // The library is read-only, as every new one is.
  await page.goto(`${server.url}/library/${library.id}`);
  await page.getByRole('link', { name: 'Upload' }).click();
  await expect(page.getByLabel('Library', { exact: true })).toHaveValue(String(library.id));
  await expect(page.getByText('is read-only')).toBeVisible();
  await expect(page.getByLabel('Choose files')).toHaveCount(0);
  await checkAccessibility(page);
  await page.getByRole('button', { name: 'Allow uploads' }).click();
  await checkAccessibility(page);
  await answer(page, 'Allow');
  await choose(page, film);
  await expect(jobs(page).filter({ hasText: 'Done' })).toHaveCount(1, patient);

  // From a folder, they go to that folder.
  await page.goto(`${server.url}/library/${library.id}/folders`);
  await page.getByRole('main').getByRole('link', { name: 'Harbour Folder' }).click();
  await expect(page.getByRole('heading', { name: 'Harbour', exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Upload' }).click();
  await expect(page.getByText('Folder: Harbour')).toBeVisible();
  await choose(page, episode);
  await expect(jobs(page).filter({ hasText: 'Done' })).toHaveCount(1, patient);
  expect(files(library.root)).toEqual([...before, 'Brought Along (2021).mp4', 'Harbour/Harbour S09E09.mp4'].sort());
});

test('an upload goes on after a reload and a restart', async ({ page, server, folder }) => {
  await server.prepare(page.request);
  const library = await addWritable(page.request, server, 'videos', folder);
  // A film with 20 MB of nothing at the end, as its format allows.
  const film = join(folder, 'Big Film.mp4');
  const start = readFileSync(join(library.root, 'Harbour/Harbour S01E01.mp4'));
  const free = Buffer.alloc(20 << 20);
  free.writeUInt32BE(free.length);
  free.write('free', 4);
  writeFileSync(film, Buffer.concat([start, free]));

  await page.goto(`${server.url}/upload`);
  await page.getByLabel('Choose files').waitFor();
  // The first part arrives, and then the connection is lost.
  await page.route(/offset=[1-9]/, (route) => route.abort());
  await choose(page, film);
  await expect(jobs(page)).toContainText('Trying again', patient);
  await page.getByRole('link', { name: 'Settings' }).click();
  await expect(page.getByText('Uploading 1 file: Big Film.mp4')).toBeVisible();
  await page.getByRole('link', { name: 'Show' }).click();
  await page.getByRole('button', { name: 'Pause Big Film.mp4' }).click();
  await expect(jobs(page)).toContainText('Paused at 8.4 MB of 21 MB');
  await checkAccessibility(page);

  await server.restart();
  await page.unroute(/offset=[1-9]/);
  await page.reload();
  const unfinished = page.getByRole('list', { name: 'Unfinished' }).getByRole('listitem');
  await expect(unfinished).toContainText('8.4 MB of 21 MB');
  expect(files(library.root)).not.toContain('Big Film.mp4');
  await checkAccessibility(page);
  const pick = unfinished.getByLabel('Choose the file for Big Film.mp4');
  await pick.setInputFiles(join(library.root, 'Harbour/Harbour S01E01.mp4'));
  await expect(unfinished.getByRole('alert')).toContainText('another file');

  const offsets: string[] = [];
  page.on('request', (r) => {
    const offset = /offset=(\d+)/.exec(r.url())?.[1];
    if (offset) offsets.push(offset);
  });
  await pick.setInputFiles(film);
  await expect(jobs(page)).toContainText('Done', patient);
  expect(offsets).toEqual([String(part), String(2 * part)]);
  expect(statSync(join(library.root, 'Big Film.mp4')).size).toBe(start.length + free.length);
  await expect(unfinished).toHaveCount(0);

  // The same name again is refused, and another works.
  await choose(page, film);
  await expect(jobs(page).last().getByRole('alert')).toBeVisible(patient);
  await jobs(page).last().getByLabel('Upload it under another name').fill('Bigger Film.mp4');
  await page.getByRole('button', { name: 'Use this name' }).click();
  await expect(jobs(page).last()).toContainText('Done', patient);
  // And what isn't a film doesn't get in.
  writeFileSync(join(folder, 'Fake.mp4'), '#EXTM3U\n#EXTINF:1,\nfile:///etc/hostname\n');
  await choose(page, join(folder, 'Fake.mp4'));
  await expect(jobs(page).last().getByRole('alert')).toBeVisible(patient);
  await page.getByRole('button', { name: 'Discard Fake.mp4' }).click();
  await expect(jobs(page)).toHaveCount(2);
  expect(files(library.root).filter((f) => /Big|Fake/.test(f))).toEqual(['Big Film.mp4', 'Bigger Film.mp4']);
});

test('several songs are edited, moved and deleted together', async ({ page, server, folder }) => {
  await server.prepare(page.request);
  await page.request.post(`${server.url}/api/v1/libraries`, { data: { kind: 'music', root: server.media.talks, dlna_visible: false } });
  const library = await addWritable(page.request, server, 'music', folder);
  await page.goto(`${server.url}/library/${library.id}/songs`);
  await page.getByRole('button', { name: 'Select' }).click();
  await page.getByRole('checkbox', { name: 'Song 1' }).click();
  const bar = page.getByRole('toolbar', { name: 'Selected items' });
  await expect(bar).toContainText('1 selected');
  await expect(bar.getByRole('link', { name: 'Details' })).toBeVisible();
  await bar.getByRole('button', { name: 'Select all' }).click();
  await expect(bar).toContainText('3 selected');
  await checkAccessibility(page);

  await bar.getByRole('button', { name: 'Edit' }).click();
  await checkAccessibility(page);
  await answer(page, 'Save', { Album: 'Second Album' });
  await page.goto(`${server.url}/library/${library.id}`);
  await expect(page.getByRole('link', { name: /Second Album/ })).toBeVisible();
  await expect(page.getByRole('link', { name: /First Album/ })).toHaveCount(0);

  // One of them is in the way.
  copyFileSync(join(library.root, 'The Testers/First Album/02.mp3'), join(library.root, '02.mp3'));
  await page.goto(`${server.url}/library/${library.id}/songs`);
  await page.getByRole('button', { name: 'Select' }).click();
  for (const song of ['Song 1', 'Song 2', 'Song 3']) await page.getByRole('checkbox', { name: song }).first().click();
  await bar.getByRole('button', { name: 'Move' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByRole('button', { name: 'The Testers' })).toBeVisible();
  await dialog.getByRole('button', { name: 'Move here' }).click();
  await expect(dialog.getByRole('alert')).toContainText('1 item couldn', patient);
  await expect(dialog.getByRole('alert')).toContainText('Song 2');
  await checkAccessibility(page);
  await dialog.getByRole('button', { name: 'Close' }).click();
  await expect(bar).toContainText('1 selected');
  expect(files(library.root)).toEqual(['01.mp3', '02.mp3', '03.mp3', 'The Testers/First Album/02.mp3']);
  await bar.getByRole('button', { name: 'Delete' }).click();
  await answer(page, 'Move to the trash');
  expect(files(library.root)).toEqual(['01.mp3', '02.mp3', '03.mp3']);

  // Deleting for good is a separate step.
  await page.goto(`${server.url}/trash`);
  await page.getByRole('button', { name: 'Select all' }).click();
  await page.getByRole('button', { name: 'Delete for good' }).click();
  await expect(dialog).toContainText("can't be undone");
  await answer(page, 'Delete for good');
  await expect(page.getByText('The trash is empty')).toBeVisible();
  expect(readdirSync(join(library.root, '.omgmedia/trash'))).toEqual([]);
});

test('files stay when their library is read-only, or while they play', async ({ page, server, folder, browser }) => {
  await server.prepare(page.request);
  const library = await addWritable(page.request, server, 'videos', folder);
  const path = join(library.root, 'Long Film (2020).mp4');
  await page.goto(`${server.url}/search?q=long`);
  await page.getByRole('link', { name: /Long Film/ }).click();
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await expect.poll(async () => (await playing(page)).time, patient).toBeGreaterThan(0.5);

  const context = await browser.newContext();
  const other = await context.newPage();
  await logIn(other, server);
  await other.goto(`${server.url}/search?q=long`);
  await other.getByRole('link', { name: /Long Film/ }).click();
  await other.getByRole('button', { name: 'Delete' }).click();
  const dialog = other.getByRole('dialog');
  await dialog.getByRole('button', { name: 'Move to the trash' }).click();
  await expect(dialog.getByRole('alert')).toContainText(admin.name, patient);
  await dialog.getByRole('button', { name: 'Close' }).click();
  expect(existsSync(path)).toBe(true);

  await page.keyboard.press('Escape');
  await expect(page.locator('.film')).toHaveCount(0);
  await other.goto(`${server.url}/settings`);
  await other.getByRole('listitem').filter({ hasText: library.root }).getByRole('button', { name: 'Edit' }).click();
  await checkAccessibility(other);
  await dialog.getByLabel('Let admins change the files').uncheck();
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(other.getByText(/read-only/).first()).toBeVisible();
  await page.reload();
  await expect(page.getByText('This library is read-only')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Delete' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Edit' })).toBeVisible();
  await context.close();
});

const names = (page: Page) => page.getByRole('main').locator('.rows .card-title');
const grip = (page: Page, name: string): Locator => page.getByRole('button', { name: `Move ${name}`, exact: true });

/** Drags with a finger, where the browser can be told to. */
async function dragByTouch(page: Page, from: { x: number; y: number }, to: { x: number; y: number }) {
  const session = await page.context().newCDPSession(page);
  await session.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [from] });
  for (const share of [0.3, 0.6, 1]) {
    await session.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: from.x, y: from.y + (to.y - from.y) * share }] });
  }
  await session.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
}

test('a playlist is made, put in order, and played here and on a TV', async ({ page, server, tv, browser, hasTouch, browserName }) => {
  await server.prepare(page.request, 'music', 'videos');
  await page.goto(server.url);
  await page.getByRole('link', { name: 'Playlists' }).click();
  await expect(page.getByText('No playlists yet')).toBeVisible();
  await page.goto(`${server.url}/search?q=song`);
  await page.getByRole('button', { name: 'Select' }).click();
  for (const song of ['Song 1', 'Song 2', 'Song 3']) await page.getByRole('checkbox', { name: song }).click();
  await page.getByRole('button', { name: 'Add to playlist' }).click();
  await checkAccessibility(page);
  await answer(page, 'Make and add', { 'New playlist': 'Mix' });
  await expect(page.getByRole('status').filter({ hasText: 'Added 3 items to Mix' })).toBeVisible();

  await page.getByRole('link', { name: 'Playlists' }).click();
  await checkAccessibility(page);
  await page.getByRole('main').getByRole('link', { name: /Mix/ }).click();
  await expect(names(page)).toHaveText(['Song 1', 'Song 2', 'Song 3']);
  await checkAccessibility(page);

  // By keyboard, and then by dragging.
  await grip(page, 'Song 1').focus();
  await page.keyboard.press('ArrowDown');
  await expect(names(page)).toHaveText(['Song 2', 'Song 1', 'Song 3']);
  await expect(page.getByText('Song 1 is now 2 of 3')).toBeAttached();
  await expect(grip(page, 'Song 1')).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(names(page)).toHaveText(['Song 2', 'Song 3', 'Song 1']);
  await expect(grip(page, 'Song 1')).toBeFocused();
  const box = await grip(page, 'Song 1').boundingBox();
  const target = await grip(page, 'Song 2').boundingBox();
  if (!box || !target) throw new Error('nothing to drag');
  const middle = (b: typeof box) => ({ x: b.x + b.width / 2, y: b.y + b.height / 2 });
  if (hasTouch && browserName === 'chromium') {
    await dragByTouch(page, middle(box), middle(target));
  } else {
    await page.mouse.move(middle(box).x, middle(box).y);
    await page.mouse.down();
    await page.mouse.move(middle(target).x, middle(target).y, { steps: 5 });
    await page.mouse.up();
  }
  await expect(names(page)).toHaveText(['Song 1', 'Song 2', 'Song 3']);

  // It plays in that order, and goes on when what plays is taken out.
  await page.getByRole('main').getByRole('button', { name: 'Play', exact: true }).click();
  const music = page.getByRole('region', { name: 'Now playing' });
  await expect(music).toContainText('Song 1');
  await expect(music).toContainText('Song 2', patient);
  await page.getByRole('button', { name: 'Take out Song 2' }).click();
  await expect(names(page)).toHaveText(['Song 1', 'Song 3']);
  await music.getByRole('button', { name: 'Next' }).click();
  await expect(music).toContainText('Song 3');
  await music.getByRole('button', { name: /Close|Stop/ }).click();
  await page.getByRole('button', { name: 'Shuffle' }).click();
  await expect(music).toContainText(/Song [13]/);
  await music.getByRole('button', { name: /Close|Stop/ }).click();

  // Sharing lets others play it, and devices see it, but not change it.
  await page.getByRole('main').getByRole('button', { name: 'Edit' }).click();
  await checkAccessibility(page);
  await page.getByLabel('Share it').check();
  await answer(page, 'Save');
  await page.request.post(`${server.url}/api/v1/users`, { data: { name: 'sam', password: 'password2', role: 'viewer' } });
  const context = await browser.newContext();
  const theirs = await context.newPage();
  await theirs.goto(`${server.url}/playlists`);
  await theirs.getByLabel('Name').fill('sam');
  await theirs.getByLabel('Password').fill('password2');
  await theirs.getByRole('button', { name: 'Log in' }).click();
  await theirs.getByRole('main').getByRole('link', { name: /Mix/ }).click();
  await expect(names(theirs)).toHaveText(['Song 1', 'Song 3']);
  await expect(theirs.getByRole('button', { name: /^(Edit|Delete|Move|Take out)/ })).toHaveCount(0);
  await context.close();

  // On a TV it goes from one to the next.
  await page.getByRole('button', { name: 'Play on…' }).click();
  await page.getByRole('dialog', { name: 'Play on a device' }).getByRole('button', { name: tv.name }).click(patient);
  const remote = page.getByRole('region', { name: `Playing on ${tv.name}` });
  await expect(remote).toContainText('Song 1', patient);
  await expect(remote).toContainText('Song 3', { timeout: 60_000 });
  await remote.getByRole('button', { name: 'Stop' }).first().click();

  await page.getByRole('main').getByRole('button', { name: 'Delete' }).click();
  await answer(page, 'Delete playlist');
  await expect(page.getByText('No playlists yet')).toBeVisible();
});
