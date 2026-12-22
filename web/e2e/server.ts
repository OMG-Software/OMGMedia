// Starts a server of its own for each test, with generated media.

import { test as base, expect, type APIRequestContext, type Page } from '@playwright/test';
import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import { cpSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join, resolve } from 'node:path';
import { makeMusic, makePhotos, makeRecording, makeVideos, makeVoices } from './media';

export { expect };
export const admin = { name: 'jo', password: 'password1' };

type Kind = 'videos' | 'music' | 'photos' | 'samples' | 'talks' | 'voices';
const libraryKinds: Partial<Record<Kind, Kind>> = { samples: 'videos', talks: 'music', voices: 'videos' }; // the rest are named after theirs
const expected: Record<Kind, number> = { videos: 6, music: 3, photos: 230, samples: 16, talks: 1, voices: 1 };

/** Waits for a program to print something, and returns the part in brackets. */
export function said(child: ChildProcess, what: RegExp): Promise<string> {
  let output = '';
  return new Promise((found, failed) => {
    const read = (data: Buffer) => {
      output += data.toString();
      const match = what.exec(output)?.[1];
      if (match) found(match);
    };
    child.stdout?.on('data', read);
    child.stderr?.on('data', read);
    child.on('error', failed);
    child.on('exit', () => failed(new Error(`it stopped: ${output}`)));
  });
}

export async function end(child?: ChildProcess) {
  if (!child || child.exitCode !== null) return;
  const stopped = new Promise((done) => child.on('exit', done));
  child.kill('SIGTERM');
  await stopped;
}

/** What the pretend TV is doing. */
interface Status {
  state: string;
  position: number; // nanoseconds
  volume: number;
  muted: boolean;
  fetches: number[] | null;
  subtitles: string; // the file it was given
  uri: string;
}

/** A pretend TV, Chromecast or FCast receiver, which only this machine can see. */
export class TV {
  private child?: ChildProcess;
  private remote = '';
  constructor(
    private program: string,
    readonly name: string,
    private args: string[] = [],
  ) {}

  async start() {
    this.child = spawn(this.program, ['-name', this.name, ...this.args], { stdio: ['ignore', 'pipe', 'pipe'] });
    this.remote = await said(this.child, /^(http:\S+)$/m);
  }

  stop() {
    return end(this.child);
  }

  /** Uses its own remote control: play, pause, stop, takeover or skip/50s. */
  async press(button: string) {
    expect((await fetch(`${this.remote}/${button}`, { method: 'POST' })).status).toBe(200);
  }

  async behave(behaviour: Record<string, unknown>) {
    expect((await fetch(`${this.remote}/behaviour`, { method: 'PUT', body: JSON.stringify(behaviour) })).status).toBe(200);
  }

  async status() {
    const status = (await (await fetch(`${this.remote}/status`)).json()) as Status;
    return { ...status, position: status.position / 1e9 };
  }
}

export class Server {
  url = '';
  dlna = ''; // the address that devices use
  private child?: ChildProcess;
  constructor(
    readonly data: string,
    readonly media: Record<Kind, string>,
    private program = resolve('../bin/omgmedia'),
    private env: Record<string, string> = {},
  ) {}

  async start(listen = '127.0.0.1:0') {
    // Listening only on this machine also keeps its search for TVs here.
    // However full this machine's drive is, copies of these films fit.
    const args = ['-data-dir', this.data, '-prepared-leave-gb', '0', '-web-listen', listen, '-dlna-listen', '127.0.0.1:0', '-log-format', 'json'];
    const child = spawn(this.program, args, { stdio: ['ignore', 'pipe', 'pipe'], env: { ...process.env, ...this.env } });
    this.child = child;
    const started = await said(child, /("msg":"started".*)"data_dir"/);
    const [, web, dlna] = /"web":"([^"]+)","dlna":"([^"]+)"/.exec(started) ?? [];
    this.url = `http://${web}`;
    this.dlna = `http://${dlna}`;
  }

  async stop() {
    await end(this.child);
  }

  /** Restarts at the same address, as an upgrade would. */
  async restart() {
    await this.stop();
    await this.start(new URL(this.url).host);
  }

  /** Creates the admin, and adds and scans libraries, without the browser. */
  async prepare(request: APIRequestContext, ...kinds: Kind[]): Promise<Record<string, number>> {
    const api = `${this.url}/api/v1`;
    expect((await request.post(`${api}/setup`, { data: admin })).status()).toBe(201);
    const ids: Record<string, number> = {};
    for (const kind of kinds) {
      const added = await request.post(`${api}/libraries`, { data: { kind: libraryKinds[kind] ?? kind, root: this.media[kind], dlna_visible: false } });
      ids[kind] = ((await added.json()) as { id: number }).id;
    }
    await expect
      // A small machine can take a while to scan hundreds of photos.
      .poll(async () => {
        const { libraries } = (await (await request.get(`${api}/libraries`)).json()) as { libraries: { items: number }[] };
        return libraries.map((l) => l.items);
      }, { timeout: 60_000 })
      .toEqual(kinds.map((kind) => expected[kind]));
    return ids;
  }
}

/** Adds a library whose files can be changed: its own copy of some media, as tests share the rest. */
export async function addWritable(request: APIRequestContext, server: Server, kind: Kind, folder: string, shared = false) {
  const root = join(folder, basename(server.media[kind]));
  cpSync(server.media[kind], root, { recursive: true, preserveTimestamps: true });
  const api = `${server.url}/api/v1/libraries`;
  const added = await request.post(api, { data: { kind: libraryKinds[kind] ?? kind, root, dlna_visible: shared } });
  const { id } = (await added.json()) as { id: number };
  const allowed = await request.patch(`${api}/${id}`, { data: { writable: true } });
  expect(allowed.status(), await allowed.text()).toBe(200);
  await expect
    .poll(async () => {
      const { libraries } = (await (await request.get(api)).json()) as { libraries: { id: number; items: number }[] };
      return libraries.find((l) => l.id === id)?.items;
    }, { timeout: 60_000 })
    .toBe(expected[kind]);
  return { id, root };
}

export async function logIn(page: Page, server: Server) {
  await page.goto(server.url);
  await page.getByLabel('Name').fill(admin.name);
  await page.getByLabel('Password').fill(admin.password);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByRole('heading', { name: /libraries|library/ })).toBeVisible();
}

/**
 * Collects what goes wrong in the page: errors that nothing caught, and what the
 * content policy refused.
 *
 * WebKit also counts a request that's cancelled because the page is left, and
 * blames "access control checks". The page may ask for something at any moment,
 * as when there's news of a prepared copy, so that isn't a fault. Nothing real is
 * missed, as those checks don't apply to requests to the page's own server.
 */
export function pageErrors(page: Page, server: Server): string[] {
  const errors: string[] = [];
  const { host } = new URL(server.url);
  page.on('pageerror', ({ message }) => {
    if (!(message.includes(`/${host}/`) && message.endsWith(' due to access control checks.'))) errors.push(message);
  });
  page.on('console', (m) => /Content.Security.Policy/i.test(m.text()) && errors.push(m.text()));
  return errors;
}

/** What the one media element is doing. */
export function playing(page: Page) {
  return page.locator('video').evaluate((v: HTMLVideoElement) => ({ time: v.currentTime, paused: v.paused, width: v.videoWidth }));
}

/**
 * Waits for an answer from the page, or says that there's none: WebKit
 * sometimes stops running everything in a page as it starts a converted film.
 * The test then fails either way, but the message tells which it was.
 */
async function answered(answer: Promise<string>): Promise<string> {
  let timer: NodeJS.Timeout | undefined;
  const silence = new Promise<string>((done) => {
    timer = setTimeout(() => done('the page has stopped answering'), 10_000);
  });
  answer.catch(() => undefined); // if it fails later, nobody is waiting
  try {
    return await Promise.race([answer, silence]);
  } finally {
    clearTimeout(timer);
  }
}

/** Waits until something plays. If it never does, the message says what the media element was doing. */
export async function expectPlaying(page: Page, options: { timeout: number }) {
  await expect
    .poll(
      () =>
        answered(page.locator('video').evaluate((v: HTMLVideoElement) => {
          if (v.currentTime > 0.3) return 'playing';
          const { currentTime, paused, seeking, readyState, networkState, buffered, error } = v;
          const ranges = Array.from({ length: buffered.length }, (_, i) => [buffered.start(i), buffered.end(i)]);
          const shown = document.querySelector('.film [role="alert"], .film [role="status"]');
          return JSON.stringify({ currentTime, paused, seeking, readyState, networkState, ranges, error: error?.message, shown: shown?.textContent || shown?.ariaLabel });
        })),
      options,
    )
    .toBe('playing');
}

/** The time the player shows, in seconds. */
export async function shownTime(page: Page): Promise<number> {
  return Number(await page.getByRole('slider', { name: 'Position' }).inputValue());
}

/** Shows the controls over a film, which hide themselves, and then can't be clicked. */
export async function showControls(page: Page) {
  await expect(async () => {
    await page.mouse.move(200, 200);
    await page.mouse.move(210, 210);
    await expect(page.locator('.film.idle')).toHaveCount(0, { timeout: 1000 });
  }).toPass({ timeout: 45_000 });
}

/**
 * Presses a button over a film. On a slow machine the controls can hide again
 * first, and a click would then wait until the film ends.
 */
export async function pressControl(page: Page, name: string) {
  await expect(async () => {
    await showControls(page);
    await page.getByRole('button', { name }).click({ timeout: 2000 });
  }).toPass({ timeout: 45_000 });
}

/** Moves to a point in what's playing, as a share of the whole. */
export async function seek(page: Page, share: number) {
  const slider = page.getByRole('slider', { name: 'Position' });
  await expect(async () => {
    if (await page.locator('.film').count()) await showControls(page);
    const box = await slider.boundingBox();
    if (!box) throw new Error('nothing to seek in');
    // Unlike the mouse alone, this never clicks what's behind the controls.
    await slider.click({ position: { x: box.width * share, y: box.height / 2 }, timeout: 2000 });
  }).toPass({ timeout: 45_000 });
}

async function borrow(tv: TV, use: (tv: TV) => Promise<void>) {
  await tv.start();
  await use(tv);
  await tv.stop();
}

export const test = base.extend<{ server: Server; tv: TV; chromecast: TV; speaker: TV; receiver: TV; olderReceiver: TV; folder: string }, { media: Record<Kind, string>; pretend: (program: 'faketv' | 'fakechromecast' | 'fakefcastreceiver', ...args: string[]) => TV }>({
  media: [
    // eslint-disable-next-line no-empty-pattern -- Playwright insists on the braces
    async ({}, use) => {
      const root = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-media-'));
      const media = { videos: join(root, 'Films'), music: join(root, 'Songs'), photos: join(root, 'Pictures'), samples: join(root, 'Samples'), talks: join(root, 'Talks'), voices: join(root, 'Voices') };
      makeVideos(media.videos);
      makeMusic(media.music);
      makePhotos(media.photos, expected.photos);
      makeRecording(media.talks);
      makeVoices(media.voices);
      mkdirSync(media.samples);
      execFileSync('go', ['run', './internal/testmedia/gensamples', '-out', media.samples], { cwd: resolve('..'), stdio: ['ignore', 'ignore', 'inherit'] });
      await use(media);
      rmSync(root, { recursive: true });
    },
    { scope: 'worker', timeout: 180_000 },
  ],
  // Makes devices, which have yet to be started.
  pretend: [
    // eslint-disable-next-line no-empty-pattern -- Playwright insists on the braces
    async ({}, use) => {
      const folder = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-tv-'));
      const programs = ['./internal/fakerenderer/faketv', './internal/fakecast/fakechromecast', './internal/fakefcast/fakefcastreceiver'];
      execFileSync('go', ['build', '-o', folder + '/', ...programs], { cwd: resolve('..'), stdio: 'inherit' });
      let made = 0;
      // Tests that run at the same time see each other's devices.
      await use((program, ...args) => new TV(join(folder, program), `${args.includes('-screen=false') ? 'Speaker' : 'TV'} ${process.pid}-${++made}`, args));
      rmSync(folder, { recursive: true });
    },
    { scope: 'worker', timeout: 180_000 },
  ],
  tv: ({ pretend }, use) => borrow(pretend('faketv'), use),
  chromecast: ({ pretend }, use) => borrow(pretend('fakechromecast'), use),
  speaker: ({ pretend }, use) => borrow(pretend('fakechromecast', '-screen=false', '-model', 'Google Home Mini'), use),
  receiver: ({ pretend }, use) => borrow(pretend('fakefcastreceiver'), use),
  olderReceiver: ({ pretend }, use) => borrow(pretend('fakefcastreceiver', '-version', '3'), use),
  // For files that a test makes or changes.
  // eslint-disable-next-line no-empty-pattern -- Playwright insists on the braces
  folder: async ({}, use) => {
    const folder = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-files-'));
    await use(folder);
    rmSync(folder, { recursive: true });
  },
  server: async ({ media }, use) => {
    const data = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-data-'));
    const server = new Server(data, media);
    await server.start();
    await use(server);
    await server.stop();
    rmSync(data, { recursive: true });
  },
});
