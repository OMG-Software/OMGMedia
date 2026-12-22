import { useMutation, useQuery } from '@tanstack/react-query';
import { CornerLeftUp, Folder, FolderOpen } from 'lucide-react';
import { useState } from 'react';
import { call, type Folders, type Library, type LibraryKind } from '../api';
import { refreshMedia } from '../data';
import { Dialog } from './Dialog';
import { Field } from './Field';
import { OnlineChoice } from './OnlineChoice';
import { PublicChoice } from './PublicChoice';

const kinds: [LibraryKind, string][] = [
  ['videos', 'Videos'],
  ['music', 'Music'],
  ['photos', 'Photos'],
];

export function AddLibrary({ onDone }: { onDone?: () => void }) {
  const [kind, setKind] = useState<LibraryKind>('videos');
  const [root, setRoot] = useState('');
  const [name, setName] = useState('');
  const [visible, setVisible] = useState<boolean>();
  const [open, setOpen] = useState(false);
  const [online, setOnline] = useState(false);
  const [choosing, setChoosing] = useState(false);
  const add = useMutation({
    mutationFn: () => call<Library>('POST', '/libraries', { kind, root: root.trim(), name: name.trim(), dlna_visible: visible, public: open, online_pictures: online && kind !== 'photos' }),
    onSuccess: () => {
      refreshMedia();
      onDone?.();
    },
  });
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        add.mutate();
      }}
    >
      <fieldset className="choices">
        <legend>What's in it?</legend>
        {kinds.map(([value, label]) => (
          <label key={value}>
            <input type="radio" name="kind" checked={kind === value} onChange={() => setKind(value)} />
            {label}
          </label>
        ))}
      </fieldset>
      <div className="field">
        <label htmlFor="library-root">Folder on the server</label>
        <span className="with-button">
          <input
            id="library-root"
            value={root}
            onChange={(e) => setRoot(e.target.value)}
            placeholder="/home/you/Videos"
            autoComplete="off"
            spellCheck={false}
            required
          />
          <button type="button" onClick={() => setChoosing(true)}>
            <FolderOpen aria-hidden /> Browse
          </button>
        </span>
      </div>
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} placeholder="The folder's own name" autoComplete="off" maxLength={100} />
      <fieldset className="choices stacked">
        <legend>Should TVs and other devices see it?</legend>
        <label>
          <input type="radio" name="visible" required checked={visible === true} onChange={() => setVisible(true)} />
          Yes, share it with every device on the network
        </label>
        <label>
          <input type="radio" name="visible" checked={visible === false} onChange={() => setVisible(false)} />
          No, only this web page
        </label>
        <small>TVs can't log in, so sharing means anyone on your network can open it.</small>
      </fieldset>
      <PublicChoice value={open} onChange={setOpen} />
      <OnlineChoice kind={kind} value={online} onChange={setOnline} />
      {add.error && <p role="alert">{add.error.message}</p>}
      <div className="actions">
        <button type="submit" className="primary" disabled={add.isPending}>
          Add library
        </button>
        {onDone && (
          <button type="button" onClick={onDone}>
            Cancel
          </button>
        )}
      </div>
      {choosing && (
        <FolderPicker
          start={root.trim()}
          onChoose={(path) => {
            setRoot(path);
            setChoosing(false);
          }}
          onClose={() => setChoosing(false)}
        />
      )}
    </form>
  );
}

function FolderPicker({ start, onChoose, onClose }: { start: string; onChoose: (path: string) => void; onClose: () => void }) {
  const [path, setPath] = useState(start);
  const listing = useQuery({
    queryKey: ['folders', path],
    queryFn: ({ signal }) => call<Folders>('GET', `/folders?path=${encodeURIComponent(path)}`, undefined, { signal }),
    placeholderData: (previous) => previous,
    staleTime: 0,
    retry: false,
  });
  const { data, error } = listing;
  return (
    <Dialog title="Choose a folder" onClose={onClose}>
      <p className="path">{data?.path ?? path}</p>
      {error && (
        <p role="alert">
          {error.message}{' '}
          {path && (
            <button type="button" onClick={() => setPath('')}>
              Start from the home folder
            </button>
          )}
        </p>
      )}
      <ul className="folders">
        {data?.parent && (
          <li>
            <button type="button" onClick={() => setPath(data.parent ?? '')}>
              <CornerLeftUp aria-hidden /> Up one level
            </button>
          </li>
        )}
        {data?.folders.map((f) => (
          <li key={f.path}>
            <button type="button" onClick={() => setPath(f.path)}>
              <Folder aria-hidden /> {f.name}
            </button>
          </li>
        ))}
        {data?.folders.length === 0 && <li className="none">No folders inside this one</li>}
      </ul>
      <div className="actions">
        <button type="button" className="primary" disabled={!data || !!error} onClick={() => data && onChoose(data.path)}>
          Use this folder
        </button>
        <button type="button" onClick={onClose}>
          Cancel
        </button>
      </div>
    </Dialog>
  );
}
