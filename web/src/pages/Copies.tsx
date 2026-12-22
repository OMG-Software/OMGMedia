import { useInfiniteQuery, useMutation, useQuery } from '@tanstack/react-query';
import { Files } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';
import { call, type CopyEntry, type CopyMaking, type CopyState, type Copies as Status, type ItemDetails } from '../api';
import { copiesQuery, meQuery, refreshCopies } from '../data';
import { ago, clock, count, fileSize } from '../format';
import { Confirm } from '../parts/FormDialog';
import { Message, NotFound, Problem } from '../parts/Message';
import { useTitle } from '../parts/useTitle';

const pageSize = 50;
const refreshEvery = 2000; // ms, while one is being made

/** How things are with the copies. How far one has got isn't among the live updates. */
function useCopies(enabled = true) {
  return useQuery({ ...copiesQuery, enabled, refetchInterval: (query) => (query.state.data?.making ? refreshEvery : false) });
}

/** The part of the settings about prepared copies. */
export function CopiesSummary() {
  const { data, error } = useCopies();
  return (
    <section>
      <h2>Prepared copies</h2>
      <p>Films that many devices can't play can have a copy that nearly all can. It starts faster, and moving about in it works everywhere. The originals stay as they are. Each library has a setting for it.</p>
      {error && <Problem error={error} />}
      {data && <Overview of={data} />}
      <div className="actions">
        <Link className="button" to="/copies">
          <Files aria-hidden /> Prepared copies
        </Link>
      </div>
    </section>
  );
}

function Overview({ of }: { of: Status }) {
  const { on, problem, limit, used, free, ready, waiting, failed, making } = of;
  const facts = [count(ready, 'copy', 'copies'), waiting > 0 && `${waiting.toLocaleString()} waiting`, failed > 0 && `${failed.toLocaleString()} failed`];
  return (
    <>
      {problem && <p role="alert">{problem}</p>}
      {!on && <p>No copies are made: converting is turned off, or there's no room set aside for them.</p>}
      <p>{facts.filter(Boolean).join(' · ')}</p>
      {limit > 0 && (
        <p>
          {fileSize(used)} used of at most {fileSize(limit)}
          {free !== null && (free > 0 ? `, with room on the drive for ${fileSize(free)} more` : ', but the drive has no room for more')}.
        </p>
      )}
      {making && <Making of={making} />}
    </>
  );
}

/** What's being made, and how far that is. */
export function Making({ of, titled = true }: { of: CopyMaking; titled?: boolean }) {
  const { item_id, title, step, reached, duration, speed } = of;
  const percent = duration ? Math.min(100, Math.round((reached / duration) * 100)) : 0;
  const fast = speed ? `, ${speed < 10 ? speed.toFixed(1) : Math.round(speed)}× as fast as it plays` : '';
  const how = {
    converting: `At ${clock(reached)} of ${clock(duration)}${fast}`,
    paused: `At ${clock(reached)} of ${clock(duration)} · waiting while something is converted for someone who's playing it`,
    finishing: 'Nearly done…',
    no_room: 'Done converting · waiting for room, as the other copies are being played',
  }[step];
  return (
    <div className="making">
      {titled && (
        <p>
          Making a copy of <Link to={`/item/${item_id}`}>{title}</Link>
        </p>
      )}
      <progress max={100} value={step === 'finishing' ? 100 : percent} aria-label={`Making a copy of ${title}`} />
      <p>{how}</p>
    </div>
  );
}

/** Everything about the copies, for admins. */
export function CopiesPage() {
  useTitle('Prepared copies');
  const admin = useQuery(meQuery).data?.role === 'admin';
  const { data, error, refetch } = useCopies(admin);
  const [deleting, setDeleting] = useState(false);
  const [kept, setKept] = useState(0);
  if (!admin) return <NotFound />;
  if (error && !data) return <Problem error={error} retry={() => void refetch()} />;
  if (!data) return <p className="loading">Loading…</p>;
  const { ready, waiting, failed, folder } = data;
  return (
    <div className="narrow">
      <h1>Prepared copies</h1>
      <Overview of={data} />
      <p>
        They're in <span className="path">{folder}</span>
      </p>
      {ready + waiting + failed === 0 && (
        <Message title="There are no copies yet">
          <p>A film gets one after someone plays it and it has to be converted. A library can also be set to prepare every film that needs it, in its settings.</p>
        </Message>
      )}
      {ready + waiting > 0 && (
        <div className="actions">
          <button type="button" onClick={() => setDeleting(true)}>
            Delete all
          </button>
        </div>
      )}
      {kept > 0 && <p role="status">{count(kept, 'copy is', 'copies are')} being played, so {kept > 1 ? 'they were' : 'it was'} kept.</p>}
      <CopyList state="waiting" title="Waiting" total={waiting} />
      <CopyList state="failed" title="Failed" total={failed} />
      <CopyList state="ready" title="Ready" total={ready} />
      {deleting && (
        <Confirm
          title="Delete all copies?"
          action="Delete all copies"
          run={async () => setKept((await call<{ in_use: number }>('DELETE', '/prepared')).in_use)}
          onDone={refreshCopies}
          onClose={() => setDeleting(false)}
        >
          <p>Only the copies go, and the list of films waiting for one. Your own files stay. Films that need it are converted while they play again, and playing one makes a new copy unless its library is set not to.</p>
        </Confirm>
      )}
    </div>
  );
}

function CopyList({ state, title, total }: { state: Exclude<CopyState, 'deleted'>; title: string; total: number }) {
  const list = useInfiniteQuery({
    queryKey: ['copies', state],
    queryFn: ({ pageParam, signal }) => call<{ copies: CopyEntry[]; total: number }>('GET', `/prepared/${state}?offset=${pageParam}&limit=${pageSize}`, undefined, { signal }),
    initialPageParam: 0,
    getNextPageParam: (last, _, offset) => (offset + pageSize < last.total ? offset + pageSize : undefined),
    enabled: total > 0,
    staleTime: 0,
  });
  const [deleting, setDeleting] = useState<CopyEntry>();
  const entries = list.data?.pages.flatMap((p) => p.copies) ?? [];
  const left = (list.data?.pages.at(-1)?.total ?? 0) - entries.length;
  if (!total) return null;
  return (
    <section>
      <h2>{title}</h2>
      {list.error && <Problem error={list.error} />}
      <ul className="settings-list" aria-label={title}>
        {entries.map((e, i) => (
          <li key={e.item_id ?? `gone-${i}`}>
            <div>
              <strong>{e.item_id ? <Link to={`/item/${e.item_id}`}>{e.title}</Link> : 'A film that is no longer here'}</strong>
              <p>{describeCopy(e)}</p>
            </div>
            {e.item_id && (
              <div className="actions">
                {state === 'failed' && <AskButton item={e.item_id} text="Try again" label={`Try again to copy ${e.title}`} />}
                {state !== 'failed' && (
                  <button type="button" onClick={() => setDeleting(e)} aria-label={`${state === 'ready' ? 'Delete the copy of' : "Don't copy"} ${e.title}`}>
                    {state === 'ready' ? 'Delete' : 'Cancel'}
                  </button>
                )}
              </div>
            )}
          </li>
        ))}
      </ul>
      {list.hasNextPage && (
        <button type="button" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
          Show more ({left.toLocaleString()} left)
        </button>
      )}
      {deleting?.item_id && <DeleteCopy item={deleting.item_id} title={deleting.title} ready={state === 'ready'} onClose={() => setDeleting(undefined)} />}
    </section>
  );
}

/** Says how things are with a copy. */
export function describeCopy({ state, error, note, size = 0, made, played, making }: Pick<CopyEntry, 'state' | 'error' | 'note' | 'size' | 'made' | 'played' | 'making'>): string {
  switch (state) {
    case 'ready':
      return [fileSize(size), made && `made ${ago(made)}`, played ? `last played ${ago(played)}` : 'not played yet'].filter(Boolean).join(' · ');
    case 'waiting':
      if (making) return 'Being made now';
      return note ? `Can't be made for now: ${note}.` : 'Waiting for its turn';
    case 'failed':
      return error || "It can't be made.";
    case 'deleted':
      return 'Deleted. Playing the film may lead to another.';
  }
}

function AskButton({ item, text, label }: { item: number; text: string; label?: string }) {
  const ask = useMutation({ mutationFn: () => call('POST', `/items/${item}/prepared`), onSettled: refreshCopies });
  return (
    <>
      <button type="button" onClick={() => ask.mutate()} disabled={ask.isPending} aria-label={label}>
        {text}
      </button>
      {ask.error && <p role="alert">{ask.error.message}</p>}
    </>
  );
}

function DeleteCopy({ item, title, ready, onClose }: { item: number; title: string; ready: boolean; onClose: () => void }) {
  return (
    <Confirm
      title={ready ? `Delete the copy of ${title}?` : `Don't make a copy of ${title}?`}
      action={ready ? 'Delete the copy' : "Don't make it"}
      run={() => call('DELETE', `/items/${item}/prepared`)}
      onDone={refreshCopies}
      onClose={onClose}
    >
      <p>Your own file stays as it is. Devices that can't play it get it converted while it plays, and that may lead to another copy.</p>
    </Confirm>
  );
}

/** What admins see about the copy of a film, on its own page. */
export function ItemCopy({ item }: { item: ItemDetails }) {
  const [deleting, setDeleting] = useState(false);
  if (!item.prepared) return null;
  const { needed, copy } = item.prepared;
  if (!needed && !copy) return null;
  const ready = copy?.state === 'ready';
  const waiting = copy?.state === 'waiting';
  return (
    <section className="item-copy">
      <h2>Prepared copy</h2>
      <p>{copy ? describeCopy(copy) : "Many devices can't play this file as it is. With a copy they can, without it being converted each time."}</p>
      {copy?.making && <Making of={copy.making} titled={false} />}
      <div className="actions">
        {!ready && !waiting && <AskButton item={item.id} text={copy?.state === 'failed' ? 'Try again' : 'Make a copy now'} />}
        {(ready || waiting) && (
          <button type="button" onClick={() => setDeleting(true)}>
            {ready ? 'Delete the copy' : "Don't make it"}
          </button>
        )}
      </div>
      {deleting && <DeleteCopy item={item.id} title={item.title} ready={ready} onClose={() => setDeleting(false)} />}
    </section>
  );
}
