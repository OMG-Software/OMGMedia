// Starts a server of its own for each test, with generated media.

import { test as base, expect, type APIRequestContext, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { makeMusic, makePhotos, makeVideos } from './media';

export { expect };
export const admin = { name: 'jo', password: 'password1' };

type Kind = 'videos' | 'music' | 'photos';
const expected: Record<Kind, number> = { videos: 5, music: 3, photos: 230 };

export class Server {
  url = '';
  private child?: ChildProcess;
  constructor(
    private data: string,
    readonly media: Record<Kind, string>,
  ) {}

  async start(listen = '127.0.0.1:0') {
    const args = ['-data-dir', this.data, '-web-listen', listen, '-dlna-enabled', 'false', '-log-format', 'json'];
    const child = spawn(resolve('../bin/omgmedia'), args, { stdio: ['ignore', 'pipe', 'pipe'] });
    this.child = child;
    let output = '';
    this.url = await new Promise<string>((found, failed) => {
      const read = (data: Buffer) => {
        output += data.toString();
        const address = /"msg":"started".*"web":"([^"]+)"/.exec(output)?.[1];
        if (address) found(`http://${address}`);
      };
      child.stdout.on('data', read);
      child.stderr.on('data', read);
      child.on('exit', () => failed(new Error(`the server stopped: ${output}`)));
    });
  }

  async stop() {
    const { child } = this;
    if (!child || child.exitCode !== null) return;
    const stopped = new Promise((done) => child.on('exit', done));
    child.kill('SIGTERM');
    await stopped;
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
      const added = await request.post(`${api}/libraries`, { data: { kind, root: this.media[kind], dlna_visible: false } });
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

export async function logIn(page: Page, server: Server) {
  await page.goto(server.url);
  await page.getByLabel('Name').fill(admin.name);
  await page.getByLabel('Password').fill(admin.password);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByRole('heading', { name: /libraries|library/ })).toBeVisible();
}

/** What the one media element is doing. */
export function playing(page: Page) {
  return page.locator('video').evaluate((v: HTMLVideoElement) => ({ time: v.currentTime, paused: v.paused, width: v.videoWidth }));
}

/** Moves to a point in what's playing, as a share of the whole. */
export async function seek(page: Page, share: number) {
  const box = await page.getByRole('slider', { name: 'Position' }).boundingBox();
  if (!box) throw new Error('nothing to seek in');
  await page.mouse.click(box.x + box.width * share, box.y + box.height / 2);
}

export const test = base.extend<{ server: Server }, { media: Record<Kind, string> }>({
  media: [
    // eslint-disable-next-line no-empty-pattern -- Playwright insists on the braces
    async ({}, use) => {
      const root = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-media-'));
      const media = { videos: join(root, 'Films'), music: join(root, 'Songs'), photos: join(root, 'Pictures') };
      makeVideos(media.videos);
      makeMusic(media.music);
      makePhotos(media.photos, expected.photos);
      await use(media);
      rmSync(root, { recursive: true });
    },
    { scope: 'worker', timeout: 60_000 },
  ],
  server: async ({ media }, use) => {
    const data = mkdtempSync(join(tmpdir(), 'omgmedia-e2e-data-'));
    const server = new Server(data, media);
    await server.start();
    await use(server);
    await server.stop();
    rmSync(data, { recursive: true });
  },
});
