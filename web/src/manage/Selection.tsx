// Choosing several items in a list, to do the same to all of them.

import { useQuery } from '@tanstack/react-query';
import { FolderInput, Info, ListPlus, Pencil, Trash2, X } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';
import type { Item } from '../api';
import { client, librariesQuery, meQuery, pageQuery, pageSize } from '../data';
import { AddToPlaylist } from './AddToPlaylist';
import { canEditTogether, DeleteItems, EditItem, EditItems, MoveItems, RenameItem, useManageable } from './items';

const mostAtOnce = 2000;

export type Chosen = ReadonlyMap<number, Item>;

interface Props {
  path: string; // of the list
  total: number;
  chosen: Chosen;
  setChosen: (chosen: Chosen) => void;
  onClose: () => void;
}

type Doing = 'playlist' | 'edit' | 'move' | 'delete';

export function SelectionBar({ path, total, chosen, setChosen, onClose }: Props) {
  const admin = useQuery(meQuery).data?.role === 'admin';
  // The dialog keeps to what was chosen when it opened, as that shrinks when
  // some of it has been done.
  const [dialog, setDialog] = useState<{ doing: Doing; items: Item[] }>();
  const [loading, setLoading] = useState(false);
  const items = [...chosen.values()];
  const [first] = items;
  const { writable, oneLibrary } = useManageable(items);
  const kind = useQuery(librariesQuery).data?.find((l) => l.id === first?.library_id)?.kind;
  const single = items.length === 1;
  const editable = admin && (single || (oneLibrary && canEditTogether(kind)));

  const chooseAll = async () => {
    setLoading(true);
    try {
      const all = new Map<number, Item>();
      for (let page = 0; page * pageSize < Math.min(total, mostAtOnce); page++) {
        for (const e of (await client.fetchQuery(pageQuery(path, page))).entries) if (e.type === 'item') all.set(e.item.id, e.item);
      }
      setChosen(all);
    } catch {
      // Then they stay as they were, which can be seen.
    }
    setLoading(false);
  };
  // What failed stays chosen, to try something else.
  const onDone = (failed: number[]) => setChosen(new Map(items.filter((i) => failed.includes(i.id)).map((i) => [i.id, i])));
  const setDoing = (doing: Doing) => setDialog({ doing, items });
  return (
    <div className="selection" role="toolbar" aria-label="Selected items">
      <button type="button" className="icon" onClick={onClose} aria-label="Stop selecting">
        <X aria-hidden />
      </button>
      <strong role="status">{items.length.toLocaleString()} selected</strong>
      {total <= mostAtOnce && (
        <button type="button" onClick={() => void chooseAll()} disabled={loading}>
          Select all
        </button>
      )}
      <span className="spacer" />
      {first && (
        <>
          {single && (
            <Link className="button" to={`/item/${first.id}`}>
              <Info aria-hidden /> <span>Details</span>
            </Link>
          )}
          <button type="button" onClick={() => setDoing('playlist')}>
            <ListPlus aria-hidden /> <span>Add to playlist</span>
          </button>
          {editable && (
            <button type="button" onClick={() => setDoing('edit')}>
              <Pencil aria-hidden /> <span>Edit</span>
            </button>
          )}
          {admin && writable && oneLibrary && (
            <button type="button" onClick={() => setDoing('move')}>
              <FolderInput aria-hidden /> <span>{single ? 'Rename or move' : 'Move'}</span>
            </button>
          )}
          {admin && writable && (
            <button type="button" onClick={() => setDoing('delete')}>
              <Trash2 aria-hidden /> <span>Delete</span>
            </button>
          )}
        </>
      )}
      {dialog && <Doing {...dialog} onDone={onDone} onAdded={onClose} onClose={() => setDialog(undefined)} />}
    </div>
  );
}

interface DoingProps {
  doing: Doing;
  items: Item[];
  onDone: (failed: number[]) => void;
  onAdded: () => void;
  onClose: () => void;
}

function Doing({ doing, items, onDone, onAdded, onClose }: DoingProps) {
  const [first] = items;
  if (!first) return null;
  const single = items.length === 1;
  switch (doing) {
    case 'playlist':
      return <AddToPlaylist add={{ item_ids: items.map((i) => i.id) }} onDone={onAdded} onClose={onClose} />;
    case 'edit':
      return single ? <EditItem item={first} onClose={onClose} /> : <EditItems items={items} onDone={onDone} onClose={onClose} />;
    case 'move':
      return single ? <RenameItem item={first} onClose={onClose} /> : <MoveItems items={items} onDone={onDone} onClose={onClose} />;
    case 'delete':
      return <DeleteItems items={items} onDone={onDone} onClose={onClose} />;
  }
}
