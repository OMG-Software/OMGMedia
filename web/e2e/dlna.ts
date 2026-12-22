// A small DLNA client, which does what a TV does while someone browses on it.

import { expect } from './server';

export interface Shown {
  id: string;
  title: string;
  url: string; // of an item's file, as it is
}

const field = (xml: string, name: string) => new RegExp(`<${name}>([^<]*)</${name}>`).exec(xml)?.[1] ?? '';
const plain = (xml: string) => xml.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&#34;|&quot;/g, '"').replace(/&#39;|&apos;/g, "'").replace(/&amp;/g, '&');

/** Lists a container, and checks that what's said about the list is right. */
export async function browse(server: string, id: string): Promise<{ containers: Shown[]; items: Shown[] }> {
  const service = 'urn:schemas-upnp-org:service:ContentDirectory:1';
  const response = await fetch(`${server}/ContentDirectory/control`, {
    method: 'POST',
    headers: { 'Content-Type': 'text/xml; charset="utf-8"', SOAPACTION: `"${service}#Browse"` },
    body: `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:Browse xmlns:u="${service}"><ObjectID>${id}</ObjectID><BrowseFlag>BrowseDirectChildren</BrowseFlag><Filter>*</Filter><StartingIndex>0</StartingIndex><RequestedCount>0</RequestedCount><SortCriteria></SortCriteria></u:Browse></s:Body></s:Envelope>`,
  });
  const answer = await response.text();
  if (response.status === 500 && ['701', '710'].includes(field(answer, 'errorCode'))) return { containers: [], items: [] }; // it has just gone
  expect(response.status, answer).toBe(200);
  const result = plain(field(answer, 'Result'));
  const all = (kind: string): Shown[] =>
    [...result.matchAll(new RegExp(`<${kind} id="([^"]+)".*?</${kind}>`, 'gs'))].map(([xml, id = '']) => ({
      id,
      title: plain(field(xml, 'dc:title')),
      url: plain(/<res [^>]*>([^<]+\/media\/[^<]+)<\/res>/.exec(xml)?.[1] ?? ''),
    }));
  const found = { containers: all('container'), items: all('item') };
  const number = String(found.containers.length + found.items.length);
  expect([field(answer, 'NumberReturned'), field(answer, 'TotalMatches')]).toEqual([number, number]);
  return found;
}

/** Goes through everything there is, and returns the items by ID. */
export async function browseAll(server: string): Promise<Map<string, Shown>> {
  const items = new Map<string, Shown>();
  const left = ['0'];
  for (let id; (id = left.pop()); ) {
    const found = await browse(server, id);
    left.push(...found.containers.map((c) => c.id));
    for (const item of found.items) items.set(item.id, item);
  }
  return items;
}

/** A TV that never stops browsing, and opens what it finds, apart from what it's told to leave alone. */
export class Browsing {
  rounds = 0;
  private going = true;
  private problem: unknown;
  private end: Promise<void>;
  constructor(
    private server: string,
    private leave: RegExp,
  ) {
    this.end = this.run().catch((problem: unknown) => {
      this.problem = problem;
    });
  }

  private async run() {
    while (this.going) {
      for (const { url, title } of (await browseAll(this.server)).values()) {
        if (this.leave.test(title)) continue;
        const response = await fetch(url, { headers: { Range: 'bytes=0-99' } });
        expect(response.status, title).toBe(206);
        expect((await response.arrayBuffer()).byteLength).toBe(100);
      }
      this.rounds++;
    }
  }

  /** Waits until it has been through everything again. */
  async goRound() {
    const from = this.rounds;
    await expect.poll(() => this.problem !== undefined || this.rounds > from + 1, { timeout: 60_000 }).toBe(true);
    if (this.problem) throw this.problem;
  }

  async stop() {
    this.going = false;
    await this.end;
    if (this.problem) throw this.problem;
  }
}
