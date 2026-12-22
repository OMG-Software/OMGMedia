import { useQuery } from '@tanstack/react-query';
import { CornerLeftUp, Folder } from 'lucide-react';
import { call } from '../api';
import { Field } from '../parts/Field';

export interface Destination {
  folder: string; // in the library, or '' for the top
  added: string; // a new folder in that one, or ''
}

export const pathOf = ({ folder, added }: Destination) => [folder, added.trim()].filter(Boolean).join('/');

/** Chooses a folder in a library, or makes a new one. */
export function LibraryFolders({ libraryID, value, onChange }: { libraryID: number; value: Destination; onChange: (to: Destination) => void }) {
  const { folder } = value;
  const { data, error } = useQuery({
    queryKey: ['library-folders', libraryID, folder],
    queryFn: async ({ signal }) =>
      (await call<{ folders: string[] }>('GET', `/libraries/${libraryID}/folders?path=${encodeURIComponent(folder)}`, undefined, { signal })).folders,
    placeholderData: (previous) => previous,
    staleTime: 0,
    retry: false,
  });
  const go = (to: string) => onChange({ ...value, folder: to });
  return (
    <div>
      <p id="chosen-folder">
        Folder: {folder ? <span className="path">{folder}</span> : 'the top of the library'}
      </p>
      {error && <p role="alert">{error.message}</p>}
      <ul className="folders small" aria-labelledby="chosen-folder">
        {folder && (
          <li>
            <button type="button" onClick={() => go(folder.split('/').slice(0, -1).join('/'))}>
              <CornerLeftUp aria-hidden /> Up one level
            </button>
          </li>
        )}
        {data?.map((name) => (
          <li key={name}>
            <button type="button" onClick={() => go(folder ? `${folder}/${name}` : name)}>
              <Folder aria-hidden /> {name}
            </button>
          </li>
        ))}
        {data?.length === 0 && <li className="none">No folders inside this one</li>}
      </ul>
      <Field label="New folder here" hint="Leave empty to use the folder above." value={value.added} onChange={(e) => onChange({ ...value, added: e.target.value })} autoComplete="off" />
    </div>
  );
}
