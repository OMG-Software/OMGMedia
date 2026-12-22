import { useMutation, useQuery } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { call, type Online } from '../api';
import { librariesQuery, onlineQuery, refreshOnline } from '../data';
import { count } from '../format';
import { Field } from '../parts/Field';
import { Confirm } from '../parts/FormDialog';
import { Problem } from '../parts/Message';

/** The part of the settings about posters and album covers from the internet. */
export function OnlinePictures() {
  const { data, error } = useQuery(onlineQuery);
  const libraries = useQuery(librariesQuery).data?.filter((l) => l.online_pictures) ?? [];
  const again = useMutation({ mutationFn: (id: number) => call('POST', `/libraries/${id}/online`), onSettled: refreshOnline });
  return (
    <section>
      <h2>Pictures from the internet</h2>
      <p>
        {libraries.length
          ? 'These libraries get posters or album covers for whatever has no picture of its own.'
          : 'No library gets posters or album covers from the internet. Edit a library above to change that.'}
      </p>
      {error && <Problem error={error} />}
      {again.error && <p role="alert">{again.error.message}</p>}
      {data?.problems.map((problem) => (
        <p key={problem} role="alert">
          {problem}
        </p>
      ))}
      {data && libraries.length > 0 && (
        <ul className="settings-list" aria-label="Libraries that get pictures from the internet">
          {libraries.map((library) => (
            <li key={library.id}>
              <div>
                <strong>{library.name}</strong>
                <p>{progress(data.libraries.find((l) => l.id === library.id))}</p>
              </div>
              <button type="button" onClick={() => again.mutate(library.id)} disabled={again.isPending} aria-label={`Look again for ${library.name}`}>
                Look again
              </button>
            </li>
          ))}
        </ul>
      )}
      {data && <TMDBKey present={data.key} />}
      <Credits />
    </section>
  );
}

function progress(of: Online['libraries'][number] | undefined): string {
  if (!of) return 'Everything here has a picture of its own, or there is nothing to look for.';
  const { found, none, refused, failed, waiting, need_key } = of;
  return [
    `${found.toLocaleString()} found`,
    none > 0 && `${none.toLocaleString()} without a certain match`,
    refused > 0 && `${refused.toLocaleString()} turned down`,
    failed > 0 && `${failed.toLocaleString()} to be tried again later`,
    waiting > 0 && `${waiting.toLocaleString()} still to look for`,
    need_key > 0 && `${count(need_key, 'film')} can't be looked for without a key`,
  ]
    .filter(Boolean)
    .join(' · ');
}

const Away = ({ to, children }: { to: string; children: ReactNode }) => (
  <a href={to} target="_blank" rel="noreferrer">
    {children}
  </a>
);

/** Takes a key for TMDB. The server never sends it back. */
function TMDBKey({ present }: { present: boolean }) {
  const [key, setKey] = useState('');
  const [replacing, setReplacing] = useState(false);
  const [removing, setRemoving] = useState(false);
  const save = useMutation({
    mutationFn: () => call('PUT', '/online/key', { key: key.trim() }),
    onSuccess: async () => {
      setKey('');
      await refreshOnline();
      setReplacing(false);
    },
  });
  return (
    <>
      <h3>Posters of films</h3>
      {present ? (
        <p>There's a key for TMDB. It's kept on this server, and isn't shown again.</p>
      ) : (
        <p>
          These come from TMDB, which wants a key from everyone. It's free for personal use: make an account at <Away to="https://www.themoviedb.org/signup">TMDB</Away>, ask for a key in its{' '}
          <Away to="https://www.themoviedb.org/settings/api">API settings</Away>, and paste it here.
        </p>
      )}
      {(!present || replacing) && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            save.mutate();
          }}
        >
          <Field
            label="Key for TMDB"
            hint="Either the API key or the API read access token. It's tried out with TMDB when you save it."
            type="password"
            value={key}
            onChange={(e) => setKey(e.target.value)}
            autoComplete="off"
            spellCheck={false}
            maxLength={2000}
            required
          />
          {save.error && <p role="alert">{save.error.message}</p>}
          <div className="actions">
            <button type="submit" className="primary" disabled={save.isPending}>
              {save.isPending ? 'Trying it…' : 'Use this key'}
            </button>
            {present && (
              <button type="button" onClick={() => setReplacing(false)}>
                Cancel
              </button>
            )}
          </div>
        </form>
      )}
      {present && !replacing && (
        <div className="actions">
          <button type="button" onClick={() => setReplacing(true)}>
            Replace key
          </button>
          <button type="button" onClick={() => setRemoving(true)}>
            Remove key
          </button>
        </div>
      )}
      {removing && (
        <Confirm title="Remove the key for TMDB?" action="Remove key" run={() => call('DELETE', '/online/key')} onDone={() => void refreshOnline()} onClose={() => setRemoving(false)}>
          <p>The posters that came from TMDB are deleted with it. Those of series stay, as they come from TVmaze.</p>
        </Confirm>
      )}
    </>
  );
}

/** Who the pictures come from. TMDB and TVmaze ask for this. */
function Credits() {
  return (
    <>
      <h3>Credits</h3>
      <ul className="credits">
        <li>
          Posters of films: <Away to="https://www.themoviedb.org">TMDB</Away>. This product uses the TMDB API but is not endorsed or certified by TMDB.
        </li>
        <li>
          Posters of series: <Away to="https://www.tvmaze.com">TVmaze</Away>, under the <Away to="https://creativecommons.org/licenses/by-sa/4.0/">CC BY-SA</Away> licence. They're made smaller here.
        </li>
        <li>
          Album covers: <Away to="https://coverartarchive.org">Cover Art Archive</Away>, found with <Away to="https://musicbrainz.org">MusicBrainz</Away>.
        </li>
      </ul>
    </>
  );
}
