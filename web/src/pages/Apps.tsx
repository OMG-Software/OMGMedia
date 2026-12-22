import { useQuery } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { useState } from 'react';
import { call, type App } from '../api';
import { appsQuery, client, meQuery } from '../data';
import { ago } from '../format';
import { Dialog } from '../parts/Dialog';
import { Field } from '../parts/Field';
import { Confirm, FormDialog } from '../parts/FormDialog';
import { Problem } from '../parts/Message';
import { useTitle } from '../parts/useTitle';

const refresh = () => client.invalidateQueries({ queryKey: appsQuery.queryKey });
const thisMachine = ['localhost', '127.0.0.1', '[::1]'];

/** Helps people to connect a music app, and shows which are connected. */
export function Apps() {
  useTitle('Music apps');
  const me = useQuery(meQuery).data;
  const query = useQuery(appsQuery);
  const [adding, setAdding] = useState(false);
  const [made, setMade] = useState<string>();
  const [removing, setRemoving] = useState<App>();
  if (query.error && !query.data) return <Problem error={query.error} retry={() => void query.refetch()} />;
  if (!me || !query.data) return <p className="loading">Loading…</p>;
  const { apps, addresses } = query.data;
  // An address of this machine alone is no use to a phone.
  const local = thisMachine.includes(location.hostname);
  const reachable = local ? addresses : [location.origin];
  const encrypted = reachable.length > 0 && reachable.every((a) => a.startsWith('https:'));
  return (
    <div className="narrow">
      <h1>Music apps</h1>
      <p>
        Apps made for Subsonic, OpenSubsonic or Navidrome servers can play the music here, and use your playlists and stars. There are many for phones and computers. They only see music libraries, not films or photos.
      </p>
      <section>
        <h2>Connect an app</h2>
        <ol className="steps">
          <li>In the app, add a server. If it asks for the kind, choose OpenSubsonic, Subsonic or Navidrome.</li>
          <li>
            As the server's address, type{' '}
            {reachable.length > 0 ? (
              reachable.map((address, i) => (
                <span key={address}>
                  {i > 0 && ' or '}
                  <strong className="path">{address}</strong>
                </span>
              ))
            ) : (
              <strong>the address that you use for this page on another device</strong>
            )}
            {reachable.length > 1 && ', whichever is on the same network as the app'}.
            {local && reachable.length === 0 && " This server only listens to its own machine now, so other devices can't reach it. The setting is web.listen."}
          </li>
          <li>
            As the user name, type <strong className="path">{me.name}</strong>.
          </li>
          <li>As the password, use an app password that you make here. Your own password doesn't work in apps.</li>
        </ol>
        <button type="button" className="primary" onClick={() => setAdding(true)}>
          <Plus aria-hidden /> Make an app password
        </button>
        {!encrypted && (
          <p className="warning">
            This server's address starts with http, so nothing is encrypted: anyone who can listen in on the network can get the app password, and use it. It only opens music and playlists, never this website. Use apps only on a network that you trust, unless you've set up HTTPS.
          </p>
        )}
      </section>
      <section>
        <h2>Your app passwords</h2>
        {apps.length === 0 ? (
          <p>None yet. Make one for each app, so that you can remove one without the others. They keep working if you change your own password.</p>
        ) : (
          <ul className="settings-list" aria-label="App passwords">
            {apps.map((app) => (
              <li key={app.id}>
                <div>
                  <strong>{app.name}</strong>
                  <p>{state(app)}</p>
                </div>
                <div className="actions">
                  <button type="button" onClick={() => setRemoving(app)} aria-label={`Remove ${app.name}`}>
                    Remove
                  </button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>
      {adding && <MakePassword onMade={setMade} onClose={() => setAdding(false)} />}
      {made && <ShowPassword password={made} onClose={() => setMade(undefined)} />}
      {removing && (
        <Confirm
          title={`Remove ${removing.name}?`}
          action="Remove app password"
          run={() => call('DELETE', `/me/apps/${removing.id}`)}
          onDone={() => void refresh()}
          onClose={() => setRemoving(undefined)}
        >
          <p>Apps that use it are cut off at once. Music that they've already saved stays with them.</p>
        </Confirm>
      )}
    </div>
  );
}

function state(app: App): string {
  if (!app.works) return "It doesn't work any more, as the server lost the key for it. Remove it, and make another.";
  const at = (seconds: number) => ago(new Date(seconds * 1000).toISOString());
  if (!app.used) return `Made ${at(app.created)} · not used yet`;
  // The server only writes this down once an hour.
  const recent = Date.now() / 1000 - app.used < 3600;
  return `Used ${recent ? 'within the last hour' : at(app.used)}${app.used_by ? ` by ${app.used_by}` : ''}`;
}

function MakePassword({ onMade, onClose }: { onMade: (password: string) => void; onClose: () => void }) {
  const [name, setName] = useState('');
  return (
    <FormDialog
      title="Make an app password"
      action="Make password"
      run={async () => onMade((await call<App & { password: string }>('POST', '/me/apps', { name })).password)}
      onDone={() => void refresh()}
      onClose={onClose}
    >
      <Field label="What is it for?" hint="Such as the app and the device, to tell it from others." value={name} onChange={(e) => setName(e.target.value)} maxLength={64} autoComplete="off" required />
    </FormDialog>
  );
}

function ShowPassword({ password, onClose }: { password: string; onClose: () => void }) {
  return (
    <Dialog title="Your app password" onClose={onClose}>
      <div className="stack">
        <p>
          <code className="secret">
            {password.match(/.{1,5}/g)?.map((part, i) => (
              <span key={i}>{part}</span>
            ))}
          </code>
        </p>
        <p>Type it in the app without spaces and in lower case. This is the only time that it's shown. If you lose it, remove it and make another.</p>
        <div className="actions">
          <button type="button" className="primary" onClick={onClose}>
            Done
          </button>
        </div>
      </div>
    </Dialog>
  );
}
