// What admins can do to items, one or many: change what's said about them,
// move them, and delete them.

import { useMutation, useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { call, sendPicture, type BulkResult, type EditableField, type Item, type ItemDetails, type LibraryKind } from '../api';
import { client, editsQuery, itemQuery, librariesQuery, refreshMedia } from '../data';
import { count } from '../format';
import { Dialog } from '../parts/Dialog';
import { Field } from '../parts/Field';
import { Picture } from '../parts/Picture';
import { picturesChanged } from '../parts/pictures';
import { BulkDialog } from './BulkDialog';
import { LibraryFolders, pathOf, type Destination } from './LibraryFolders';
import { OnlinePicture } from './OnlinePicture';

const change = (action: string, more?: object) => (ids: number[]) => call<BulkResult>('POST', '/items/bulk', { action, ids, ...more });

const nameOf = (items: Item[]) => (items.length === 1 ? `“${items[0]?.title}”` : count(items.length, 'item'));

interface Props {
  items: Item[];
  onDone?: (failed: number[]) => void;
  onClose: () => void;
}

/** Which of these an admin may move and delete, as that needs a library that can be changed. */
export function useManageable(items: Item[]): { writable: boolean; oneLibrary: boolean } {
  const libraries = useQuery(librariesQuery).data;
  const ids = [...new Set(items.map((i) => i.library_id))];
  return {
    writable: ids.length > 0 && ids.every((id) => libraries?.find((l) => l.id === id)?.writable),
    oneLibrary: ids.length === 1,
  };
}

export function DeleteItems({ items, onDone = () => undefined, onClose }: Props) {
  return (
    <BulkDialog
      title={`Delete ${nameOf(items)}?`}
      action="Move to the trash"
      did="moved to the trash"
      ids={items.map((i) => i.id)}
      run={change('delete')}
      onDone={onDone}
      onClose={onClose}
    >
      <p>{items.length === 1 ? 'The file goes' : 'The files go'} to the library's trash, along with any subtitles. An admin can put {items.length === 1 ? 'it' : 'them'} back.</p>
    </BulkDialog>
  );
}

export function MoveItems({ items, onDone = () => undefined, onClose }: Props) {
  const [to, setTo] = useState<Destination>({ folder: '', added: '' });
  const libraryID = items[0]?.library_id ?? 0;
  return (
    <BulkDialog
      title={`Move ${nameOf(items)}`}
      action="Move here"
      did="moved"
      ids={items.map((i) => i.id)}
      run={change('move', { folder: pathOf(to) })}
      onDone={onDone}
      onClose={onClose}
    >
      <LibraryFolders libraryID={libraryID} value={to} onChange={setTo} />
    </BulkDialog>
  );
}

/** Renames one item's file, or moves it to another folder. */
export function RenameItem({ item, onDone = () => undefined, onClose }: { item: Item; onDone?: () => void; onClose: () => void }) {
  const { data, error } = useQuery(itemQuery(item.id));
  return (
    <Dialog title={`Rename or move “${item.title}”`} onClose={onClose}>
      {error && <p role="alert">{error.message}</p>}
      {data && <RenameForm item={data} onDone={onDone} onClose={onClose} />}
    </Dialog>
  );
}

function RenameForm({ item, onDone, onClose }: { item: ItemDetails; onDone: () => void; onClose: () => void }) {
  const [, folder = '', stem = '', extension = ''] = /^(?:(.*)\/)?([^/]*?)(\.[^./]*)?$/.exec(item.file.path ?? '') ?? [];
  const [name, setName] = useState(stem);
  const [to, setTo] = useState<Destination>({ folder, added: '' });
  const save = useMutation({
    mutationFn: () => call('POST', `/items/${item.id}/move`, { ...(name !== stem && { name }), folder: pathOf(to) }),
    onSuccess: () => {
      refreshMedia();
      onDone();
      onClose();
    },
  });
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <Field label="File name" hint={`Without the ending, which stays ${extension}. Subtitles beside it are renamed too.`} value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" spellCheck={false} required />
      <LibraryFolders libraryID={item.library_id} value={to} onChange={setTo} />
      {save.error && <p role="alert">{save.error.message}</p>}
      <div className="actions">
        <button type="submit" className="primary" disabled={save.isPending}>
          Save
        </button>
        <button type="button" onClick={onClose}>
          Cancel
        </button>
      </div>
    </form>
  );
}

const labels: Record<string, string> = {
  title: 'Title',
  year: 'Year',
  series: 'Series',
  season: 'Season',
  episode: 'Episode',
  artist: 'Artist',
  album_artist: 'Album artist',
  album: 'Album',
  disc: 'Disc',
  track: 'Track',
  taken: 'Taken',
};
const numbers = ['year', 'season', 'episode', 'disc', 'track'];

/** Changes what's said about one item, and its picture. The file stays as it is. */
export function EditItem({ item, onClose }: { item: Item; onClose: () => void }) {
  const { data, error } = useQuery({ ...editsQuery(item.id), refetchOnWindowFocus: false });
  return (
    <Dialog title={`Edit “${item.title}”`} onClose={onClose}>
      {error && <p role="alert">{error.message}</p>}
      {data && (
        <>
          <PictureChoice item={item} chosen={data.picture} />
          <EditForm item={item} fields={data.fields} onClose={onClose} />
        </>
      )}
    </Dialog>
  );
}

function EditForm({ item, fields, onClose }: { item: Item; fields: EditableField[]; onClose: () => void }) {
  const [values, setValues] = useState(() => Object.fromEntries(fields.map((f) => [f.name, f.value])));
  const save = useMutation({
    mutationFn: () => {
      const changed = fields.filter((f) => values[f.name] !== f.value);
      const wanted = changed.map((f) => [f.name, values[f.name] === f.found ? null : values[f.name]]);
      return wanted.length ? call('PATCH', `/items/${item.id}`, { fields: Object.fromEntries(wanted) as unknown }) : Promise.resolve();
    },
    onSuccess: () => {
      refreshMedia();
      onClose();
    },
  });
  const set = (name: string, value: string) => setValues((v) => ({ ...v, [name]: value }));
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <p className="card-subtitle wrap">These changes are kept here, and the file stays as it is.</p>
      {fields.map((f) => {
        const value = values[f.name] ?? '';
        return (
          <div key={f.name} className="editable">
            <Field
              label={labels[f.name] ?? f.name}
              value={value}
              onChange={(e) => set(f.name, e.target.value)}
              autoComplete="off"
              {...(f.name === 'taken' ? { type: 'datetime-local', step: 1 } : numbers.includes(f.name) ? { inputMode: 'numeric' as const, pattern: '[0-9]*' } : {})}
            />
            {value !== f.found && (
              <button type="button" onClick={() => set(f.name, f.found)} aria-label={`Undo the change to ${labels[f.name] ?? f.name}`}>
                Back to {f.found ? `“${f.found}”` : 'nothing'}
              </button>
            )}
          </div>
        );
      })}
      {save.error && <p role="alert">{save.error.message}</p>}
      <div className="actions">
        <button type="submit" className="primary" disabled={save.isPending}>
          Save
        </button>
        <button type="button" onClick={onClose}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function PictureChoice({ item, chosen }: { item: Item; chosen: boolean }) {
  const set = useMutation({
    mutationFn: (file: File | null) => (file ? sendPicture(`/items/${item.id}/artwork`, file) : call('DELETE', `/items/${item.id}/artwork`)),
    onSuccess: () => {
      picturesChanged();
      void client.invalidateQueries({ queryKey: editsQuery(item.id).queryKey });
    },
  });
  if (item.kind === 'photo') return null;
  return (
    <div className="picture-choice">
      <Picture of={item} size="small" />
      <div className="actions">
        <label className="button">
          {set.isPending ? 'Sending…' : 'Choose a picture'}
          <input
            type="file"
            accept="image/*"
            disabled={set.isPending}
            onChange={(e) => {
              const [file] = e.target.files ?? [];
              e.target.value = ''; // so the same one can be chosen again
              if (file) set.mutate(file);
            }}
          />
        </label>
        {chosen && (
          <button type="button" disabled={set.isPending} onClick={() => set.mutate(null)}>
            Use the original
          </button>
        )}
      </div>
      {set.error && <p role="alert">{set.error.message}</p>}
      {!chosen && <OnlinePicture path={`/items/${item.id}`} libraryID={item.library_id} />}
    </div>
  );
}

// What several things can have in common.
const common: Record<LibraryKind, string[]> = {
  videos: ['year', 'series', 'season'],
  music: ['artist', 'album_artist', 'album', 'year', 'disc'],
  photos: [],
};

export const canEditTogether = (kind: LibraryKind | undefined) => kind !== undefined && common[kind].length > 0;

/** Changes what several items have in common. */
export function EditItems({ items, onDone = () => undefined, onClose }: Props) {
  const kind = useQuery(librariesQuery).data?.find((l) => l.id === items[0]?.library_id)?.kind ?? 'music';
  const [values, setValues] = useState<Record<string, string>>({});
  const fields = Object.fromEntries(Object.entries(values).filter(([, value]) => value.trim()));
  return (
    <BulkDialog
      title={`Edit ${nameOf(items)}`}
      action="Save"
      did="changed"
      ids={items.map((i) => i.id)}
      run={change('edit', { fields })}
      onDone={onDone}
      onClose={onClose}
      disabled={!Object.keys(fields).length}
    >
      <p className="card-subtitle wrap">What you leave empty stays as it is. The files aren't changed.</p>
      {common[kind].map((name) => (
        <Field
          key={name}
          label={labels[name] ?? name}
          value={values[name] ?? ''}
          onChange={(e) => setValues((v) => ({ ...v, [name]: e.target.value }))}
          autoComplete="off"
          {...(numbers.includes(name) && { inputMode: 'numeric' as const, pattern: '[0-9]*' })}
        />
      ))}
    </BulkDialog>
  );
}
