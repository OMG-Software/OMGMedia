// Sends files to the server, one after the other. It carries on while someone
// looks at other pages. After the page is reloaded a file has to be chosen
// again, as the browser won't open it by itself, and then goes on from where
// it was.

import { APIError, call, type Upload } from '../api';
import { client, uploadsQuery } from '../data';
import { crc32 } from './crc32';

const partSize = 8 << 20;
const longestWait = 30_000; // ms

export type JobState =
  | 'waiting' // for its turn
  | 'sending'
  | 'retrying' // the server can't be reached
  | 'checking' // the server looks at the whole file
  | 'paused'
  | 'failed'
  | 'done';

export interface Job {
  key: number;
  file: File;
  libraryID: number;
  folder: string;
  name: string; // in the library, which can be another than the file's own
  sent: number; // bytes
  state: JobState;
  problem?: string | undefined;
  taken?: boolean; // there's something with that name
  id?: string | undefined; // on the server
}

/** Sends one part, and reports how much of it has gone. */
export type SendPart = (path: string, part: ArrayBuffer, onProgress: (bytes: number) => void, signal: AbortSignal) => Promise<Upload>;

interface Tools {
  call: typeof call;
  send: SendPart;
  wait: (ms: number, signal: AbortSignal) => Promise<void>;
  unfinished: () => Promise<Upload[]>;
}

const tools: Tools = {
  call,
  send: sendPart,
  wait: (ms, signal) =>
    new Promise((done) => {
      if (signal.aborted) return done();
      const timer = setTimeout(done, ms);
      signal.addEventListener('abort', () => (clearTimeout(timer), done()));
    }),
  unfinished: () => client.fetchQuery(uploadsQuery),
};

/** Reports whether a file is the one that an upload was started with. */
export const isSame = (file: File, upload: Upload) =>
  file.size === upload.size && file.lastModified === upload.modified && file.name === upload.name;

export class Uploader {
  private jobs: Job[] = [];
  private listeners = new Set<() => void>();
  private nextKey = 1;
  private working = false;
  private current?: { key: number; abort: AbortController } | undefined;

  constructor(private readonly tools: Tools) {}

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  all = () => this.jobs;

  /** Adds files to send to a folder. Those that were cut off earlier go on. */
  async add(files: File[], libraryID: number, folder: string) {
    let unfinished: Upload[] = [];
    try {
      unfinished = await this.tools.unfinished();
    } catch {
      // Then they start again.
    }
    for (const file of files) {
      const before = unfinished.find(
        (u) => u.library_id === libraryID && u.folder === folder && isSame(file, u) && !this.jobs.some((j) => j.id === u.id && j.state !== 'done'),
      );
      this.insert(file, libraryID, folder, before);
    }
    void this.work();
  }

  /** Goes on with an upload, now that its file has been chosen again. */
  resumeWith(file: File, upload: Upload) {
    this.insert(file, upload.library_id, upload.folder, upload);
    void this.work();
  }

  private insert(file: File, libraryID: number, folder: string, before?: Upload) {
    const job: Job = { key: this.nextKey++, file, libraryID, folder, name: file.name, sent: before?.received ?? 0, state: 'waiting', id: before?.id };
    this.set([...this.jobs, job]);
  }

  pause(key: number) {
    this.change(key, { state: 'paused', problem: undefined });
    this.stop(key);
  }

  /** Goes on with an upload that was paused, or that failed. */
  resume(key: number, name?: string) {
    this.change(key, { state: 'waiting', problem: undefined, taken: false, ...(name && { name }) });
    void this.work();
  }

  /** Gives up an upload, or takes one that's done off the list. */
  async discard(key: number) {
    const job = this.jobs.find((j) => j.key === key);
    this.set(this.jobs.filter((j) => j.key !== key));
    this.stop(key);
    if (job?.id && job.state !== 'done') await this.tools.call('DELETE', `/uploads/${job.id}`);
  }

  /** Stops everything, such as on logging out. */
  close() {
    this.set([]);
    this.current?.abort.abort();
  }

  private stop(key: number) {
    if (this.current?.key === key) this.current.abort.abort();
  }

  private set(jobs: Job[]) {
    this.jobs = jobs;
    for (const listener of this.listeners) listener();
  }

  private change(key: number, change: Partial<Job>) {
    this.set(this.jobs.map((j) => (j.key === key ? { ...j, ...change } : j)));
  }

  private async work() {
    if (this.working) return;
    this.working = true;
    for (let job; (job = this.jobs.find((j) => j.state === 'waiting')); ) {
      const abort = new AbortController();
      this.current = { key: job.key, abort };
      const { key } = job;
      // Once it's paused or discarded, nothing more that happens to it counts.
      const change = (c: Partial<Job>) => !abort.signal.aborted && this.change(key, c);
      try {
        await this.send(job, change, abort.signal);
      } catch (error) {
        const taken = error instanceof APIError && error.code === 'exists';
        change({ state: 'failed', taken, problem: error instanceof Error ? error.message : 'It failed.' });
      }
      this.current = undefined;
    }
    this.working = false;
  }

  private async send(job: Job, change: (c: Partial<Job>) => void, signal: AbortSignal) {
    const { file, libraryID, folder } = job;
    let failures = 0;
    let { id, name } = job;
    let at: number | undefined; // unknown until the server says
    let asked = false; // whether we've asked for it to be put in the library
    for (;;) {
      if (signal.aborted) return;
      try {
        if (!id) {
          const upload = await this.tools.call<Upload>('POST', '/uploads', { library_id: libraryID, folder, name, size: file.size, modified: file.lastModified });
          if (signal.aborted) {
            // It was given up while it was starting.
            if (!this.jobs.some((j) => j.key === job.key)) await this.tools.call('DELETE', `/uploads/${upload.id}`);
            else this.change(job.key, { id: upload.id });
            return;
          }
          ({ id, name, received: at } = upload);
          change({ id });
        }
        if (at === undefined) at = (await this.tools.call<Upload>('GET', `/uploads/${id}`)).received;
        change({ state: 'sending', sent: at });
        if (at >= file.size) {
          change({ state: 'checking' });
          asked = true;
          await this.tools.call('POST', `/uploads/${id}/finish`, { name });
          change({ state: 'done', sent: file.size });
          return;
        }
        const from: number = at;
        const part = await read(file.slice(from, from + partSize));
        const sum = crc32(new Uint8Array(part)).toString(16);
        const upload = await this.tools.send(`/uploads/${id}?offset=${from}&crc32=${sum}`, part, (bytes) => change({ sent: from + bytes }), signal);
        at = upload.received;
        failures = 0;
      } catch (error) {
        if (signal.aborted) return;
        if (!(error instanceof APIError)) throw error;
        at = undefined; // so ask where to go on from
        const { status, code } = error;
        if (asked && !id && code === 'exists') {
          change({ state: 'done', sent: file.size, problem: undefined }); // only the answer got lost
          return;
        }
        if (status === 404 && id) id = undefined; // it was given up, so start again
        else if (code === 'offset' || code === 'changed') change({ state: 'sending' });
        else if (status === 0 || code === 'internal' || code === 'starting') change({ state: 'retrying', problem: error.message });
        else throw error;
        failures++;
        // Without the server, waiting is all there is to do. Anything else
        // that keeps going wrong won't get better.
        if (failures > 5 && status !== 0) throw error;
        await this.tools.wait(Math.min(1000 * 2 ** (failures - 1), longestWait), signal);
        change({ problem: undefined });
      }
    }
  }
}

async function read(part: Blob): Promise<ArrayBuffer> {
  try {
    return await part.arrayBuffer();
  } catch {
    throw new Error("The file can't be read any more. Has it been moved or changed?");
  }
}

/** Only this older way of sending things says how far it has got. */
function sendPart(path: string, part: ArrayBuffer, onProgress: (bytes: number) => void, signal: AbortSignal): Promise<Upload> {
  return new Promise((done, failed) => {
    const request = new XMLHttpRequest();
    request.open('PUT', '/api/v1' + path);
    request.setRequestHeader('Content-Type', 'application/octet-stream');
    request.responseType = 'json';
    request.upload.onprogress = (event) => onProgress(event.loaded);
    request.onload = () => {
      const answer = request.response as (Upload & { error?: { code: string; message: string } }) | null;
      if (request.status === 200 && answer) done(answer);
      else failed(new APIError(request.status, answer?.error?.code ?? 'unknown', answer?.error?.message ?? `The server answered with an error (${request.status}).`));
    };
    request.onerror = request.onabort = () => failed(new APIError(0, 'offline', "The server can't be reached."));
    signal.addEventListener('abort', () => request.abort());
    request.send(part);
  });
}

export const uploader = new Uploader(tools);

// Leaving the page stops them, so ask first.
if (typeof window !== 'undefined') {
  window.addEventListener('beforeunload', (event) => {
    if (uploader.all().some((j) => ['waiting', 'sending', 'retrying'].includes(j.state))) event.preventDefault();
  });
}
