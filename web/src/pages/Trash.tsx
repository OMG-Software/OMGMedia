import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { call, type BulkResult, type Trashed } from '../api';
import { librariesQuery, meQuery } from '../data';
import { ago, count, fileSize } from '../format';
import { BulkDialog } from '../manage/BulkDialog';
import { Message, NotFound, Problem } from '../parts/Message';
import { useTitle } from '../parts/useTitle';

const pageSize = 100;

export function Trash() {
  useTitle('Trash');
  const admin = useQuery(meQuery).data?.role === 'admin';
  const libraries = useQuery(librariesQuery).data;
  const trash = useInfiniteQuery({
    queryKey: ['trash'],
    queryFn: ({ pageParam, signal }) => call<{ entries: Trashed[]; total: number }>('GET', `/trash?offset=${pageParam}&limit=${pageSize}`, undefined, { signal }),
    initialPageParam: 0,
    getNextPageParam: (last, _, offset) => (offset + pageSize < last.total ? offset + pageSize : undefined),
    enabled: admin,
    staleTime: 0,
  });
  const [chosen, setChosen] = useState<ReadonlySet<string>>(new Set());
  const [doing, setDoing] = useState<'restore' | 'delete'>();
  if (!admin) return <NotFound />;
  if (trash.error && !trash.data) return <Problem error={trash.error} retry={() => void trash.refetch()} />;
  if (!trash.data) return <p className="loading">Loading…</p>;

  const entries = trash.data.pages.flatMap((p) => p.entries);
  const total = trash.data.pages.at(-1)?.total ?? 0;
  // Someone else may have put some back in the meantime.
  const ids = entries.filter((e) => chosen.has(e.id)).map((e) => e.id);
  const all = ids.length === entries.length;
  const toggle = (id: string) => {
    const next = new Set(chosen);
    if (!next.delete(id)) next.add(id);
    setChosen(next);
  };
  const run = (action: string) => (some: string[]) => call<BulkResult<string>>('POST', `/trash/${action}`, { ids: some });
  const onDone = (failed: string[]) => setChosen(new Set(failed));
  const close = () => setDoing(undefined);
  const what = ids.length === 1 ? `“${entries.find((e) => e.id === ids[0])?.title}”` : count(ids.length, 'item');
  return (
    <div className="narrow">
      <h1>Trash</h1>
      {entries.length === 0 ? (
        <Message title="The trash is empty">
          <p>What you delete from a library waits here until you put it back or delete it for good.</p>
        </Message>
      ) : (
        <>
          <p>These files are still on their drives, and take up room. Nothing here is deleted by itself.</p>
          <div className="actions" role="toolbar" aria-label="Selected items">
            <button type="button" onClick={() => setChosen(new Set(all ? [] : entries.map((e) => e.id)))}>
              {all ? 'Select none' : 'Select all'}
            </button>
            <button type="button" disabled={!ids.length} onClick={() => setDoing('restore')}>
              Put back
            </button>
            <button type="button" disabled={!ids.length} onClick={() => setDoing('delete')}>
              Delete for good
            </button>
          </div>
          <ul className="settings-list">
            {entries.map((e) => (
              <li key={e.id}>
                <label className="check wide">
                  <input type="checkbox" checked={chosen.has(e.id)} onChange={() => toggle(e.id)} />
                  <span>
                    <strong>{e.title}</strong>
                    <span className="path">{e.path}</span>
                    <span className="card-subtitle wrap">
                      {[
                        libraries?.find((l) => l.id === e.library_id)?.name,
                        fileSize(e.size),
                        e.others > 0 && `with ${count(e.others, 'other file')}`,
                        `deleted ${ago(e.deleted_at)}${e.user && ` by ${e.user}`}`,
                      ]
                        .filter(Boolean)
                        .join(' · ')}
                    </span>
                  </span>
                </label>
              </li>
            ))}
          </ul>
          {trash.hasNextPage && (
            <button type="button" onClick={() => void trash.fetchNextPage()} disabled={trash.isFetchingNextPage}>
              Show more ({(total - entries.length).toLocaleString()} left)
            </button>
          )}
        </>
      )}
      {doing === 'restore' && (
        <BulkDialog title={`Put back ${what}?`} action="Put back" did="put back" ids={ids} run={run('restore')} onDone={onDone} onClose={close}>
          <p>Files go back to where they were, with what was changed about them and what everyone has watched.</p>
        </BulkDialog>
      )}
      {doing === 'delete' && (
        <BulkDialog title={`Delete ${what} for good?`} action="Delete for good" did="deleted for good" ids={ids} run={run('delete')} onDone={onDone} onClose={close}>
          <p>
            <strong>This can't be undone.</strong> The files are removed from the drive, along with what everyone has watched and their places in playlists.
          </p>
        </BulkDialog>
      )}
    </div>
  );
}
