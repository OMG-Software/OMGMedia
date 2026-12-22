import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Plus, Smartphone, Trash2, Tv } from 'lucide-react';
import { useState } from 'react';
import { Link, Navigate } from 'react-router';
import { call, type Library, type Role, type Scan, type User } from '../api';
import { forgetUser, librariesQuery, meQuery, refreshMedia, scansQuery } from '../data';
import { ago, count } from '../format';
import { AddLibrary } from '../parts/AddLibrary';
import { Dialog } from '../parts/Dialog';
import { Field } from '../parts/Field';
import { Confirm, FormDialog } from '../parts/FormDialog';
import { Problem } from '../parts/Message';
import { OnlineChoice } from '../parts/OnlineChoice';
import { PrepareChoice } from '../parts/PrepareChoice';
import { PublicChoice } from '../parts/PublicChoice';
import { useTitle } from '../parts/useTitle';
import { Converting } from './Converting';
import { CopiesSummary } from './Copies';
import { Guests } from './Guests';
import { OnlinePictures } from './OnlinePictures';

export function Settings() {
  useTitle('Settings');
  const me = useQuery(meQuery).data;
  if (!me) return null;
  // Not to the login form: someone who logs out here and goes on as a guest is
  // still at this address for a moment, and would end up there again.
  if (me.role === 'guest') return <Navigate to="/" replace />;
  return (
    <div className="narrow">
      <h1>Settings</h1>
      {me.role === 'admin' && <Libraries />}
      {me.role === 'admin' && <People me={me} />}
      {me.role === 'admin' && <Guests />}
      {me.role === 'admin' && <OnlinePictures />}
      {me.role === 'admin' && <Converting />}
      {me.role === 'admin' && <CopiesSummary />}
      {me.role === 'admin' && <DevicesLink />}
      <AppsLink />
      <Account me={me} />
    </div>
  );
}

function AppsLink() {
  return (
    <section>
      <h2>Music apps</h2>
      <p>Listen to the music here with an app on your phone or computer.</p>
      <div className="actions">
        <Link className="button" to="/apps">
          <Smartphone aria-hidden /> Music apps
        </Link>
      </div>
    </section>
  );
}

function DevicesLink() {
  return (
    <section>
      <h2>Devices</h2>
      <p>TVs, speakers and players on the network: which have been here, how each is treated, and which are blocked.</p>
      <div className="actions">
        <Link className="button" to="/devices">
          <Tv aria-hidden /> Devices
        </Link>
      </div>
    </section>
  );
}

function Libraries() {
  const libraries = useQuery(librariesQuery);
  const scans = useQuery(scansQuery).data ?? {};
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<Library>();
  const [removing, setRemoving] = useState<Library>();
  const scan = useMutation({ mutationFn: (id: number) => call('POST', `/libraries/${id}/scan`) });
  return (
    <section>
      <h2>Libraries</h2>
      {libraries.error && <Problem error={libraries.error} />}
      <ul className="settings-list">
        {libraries.data?.map((library) => (
          <li key={library.id}>
            <div>
              <strong>{library.name}</strong>
              <p className="path">{library.root}</p>
              <p>{state(library, scans[library.id])}</p>
            </div>
            <div className="actions">
              <button type="button" onClick={() => scan.mutate(library.id)} disabled={scans[library.id]?.scanning}>
                Scan now
              </button>
              <button type="button" onClick={() => setEditing(library)}>
                Edit
              </button>
              <button type="button" onClick={() => setRemoving(library)}>
                Remove
              </button>
            </div>
          </li>
        ))}
      </ul>
      {scan.error && <p role="alert">{scan.error.message}</p>}
      <div className="actions">
        <button type="button" onClick={() => setAdding(true)}>
          <Plus aria-hidden /> Add a library
        </button>
        <Link className="button" to="/trash">
          <Trash2 aria-hidden /> Trash
        </Link>
      </div>
      {adding && (
        <Dialog title="Add a library" onClose={() => setAdding(false)}>
          <AddLibrary onDone={() => setAdding(false)} />
        </Dialog>
      )}
      {editing && <EditLibrary library={editing} onClose={() => setEditing(undefined)} />}
      {removing && (
        <Confirm
          title={`Remove ${removing.name}?`}
          action="Remove library"
          run={() => call('DELETE', `/libraries/${removing.id}`)}
          onDone={refreshMedia}
          onClose={() => setRemoving(undefined)}
        >
          <p>The files stay where they are, and so does its trash, in a hidden folder. What everyone has watched, and what was changed here about its items, is forgotten.</p>
        </Confirm>
      )}
    </section>
  );
}

function state(library: Library, scan: Scan | undefined): string {
  const facts = [count(library.items, 'item')];
  if (library.missing) facts.push(`${library.missing.toLocaleString()} missing`);
  if (library.unreadable) facts.push(`${library.unreadable.toLocaleString()} unreadable`);
  facts.push(library.dlna_visible ? 'shared with devices' : 'not shared with devices');
  if (library.public) facts.push('public');
  if (library.online_pictures) facts.push(library.kind === 'music' ? 'gets album covers from the internet' : 'gets posters from the internet');
  facts.push(library.writable ? 'admins can change its files' : 'read-only');
  if (library.kind !== 'music') facts.push({ off: 'makes no copies of films', played: 'copies films that had to be converted', all: 'copies every film that needs it' }[library.prepare]);
  if (scan?.scanning) facts.push('scanning…');
  else if (scan?.unavailable) facts.push('folder unavailable');
  else if (scan?.failed) facts.push("the last scan failed; see the server's log");
  else if (scan?.last_scan) facts.push(`scanned ${ago(scan.last_scan)}`);
  return facts.join(' · ');
}

function EditLibrary({ library, onClose }: { library: Library; onClose: () => void }) {
  const [name, setName] = useState(library.name);
  const [visible, setVisible] = useState(library.dlna_visible);
  const [writable, setWritable] = useState(library.writable);
  const [prepare, setPrepare] = useState(library.prepare);
  const [open, setOpen] = useState(library.public);
  const [online, setOnline] = useState(library.online_pictures);
  return (
    <FormDialog
      title={`Edit ${library.name}`}
      action="Save"
      run={() => call('PATCH', `/libraries/${library.id}`, { name, dlna_visible: visible, ...(writable !== library.writable && { writable }), ...(prepare !== library.prepare && { prepare }), ...(open !== library.public && { public: open }), ...(online !== library.online_pictures && { online_pictures: online }) })}
      onDone={refreshMedia}
      onClose={onClose}
    >
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />
      <label className="check">
        <input type="checkbox" checked={visible} onChange={(e) => setVisible(e.target.checked)} />
        Share with every device on the network
      </label>
      <PublicChoice value={open} onChange={setOpen} />
      <OnlineChoice kind={library.kind} value={online} onChange={setOnline} />
      <label className="check">
        <input type="checkbox" checked={writable} onChange={(e) => setWritable(e.target.checked)} aria-describedby="writable-hint" />
        Let admins change the files
      </label>
      <small id="writable-hint">
        Admins can then upload, rename, move and delete files here. Deleted files wait in a trash folder. Without this the library is read-only, and its titles and pictures can still be edited.
      </small>
      {library.kind !== 'music' && <PrepareChoice value={prepare} onChange={setPrepare} />}
    </FormDialog>
  );
}

function People({ me }: { me: User }) {
  const client = useQueryClient();
  const users = useQuery({ queryKey: ['users'], queryFn: async () => (await call<{ users: User[] }>('GET', '/users')).users });
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<User>();
  const [removing, setRemoving] = useState<User>();
  const refresh = () => void client.invalidateQueries({ queryKey: ['users'] });
  return (
    <section>
      <h2>People</h2>
      {users.error && <Problem error={users.error} />}
      <ul className="settings-list">
        {users.data?.map((user) => (
          <li key={user.id}>
            <div>
              <strong>{user.name}</strong>
              <p>
                {user.role === 'admin' ? 'Admin' : 'Viewer'}
                {user.id === me.id && ' · you'}
              </p>
            </div>
            {user.id !== me.id && (
              <div className="actions">
                <button type="button" onClick={() => setEditing(user)}>
                  Edit
                </button>
                <button type="button" onClick={() => setRemoving(user)}>
                  Remove
                </button>
              </div>
            )}
          </li>
        ))}
      </ul>
      <button type="button" onClick={() => setAdding(true)}>
        <Plus aria-hidden /> Add a person
      </button>
      {adding && <EditUser onDone={refresh} onClose={() => setAdding(false)} />}
      {editing && <EditUser user={editing} onDone={refresh} onClose={() => setEditing(undefined)} />}
      {removing && (
        <Confirm
          title={`Remove ${removing.name}?`}
          action="Remove person"
          run={() => call('DELETE', `/users/${removing.id}`)}
          onDone={refresh}
          onClose={() => setRemoving(undefined)}
        >
          <p>They'll be logged out everywhere, and what they've watched is forgotten.</p>
        </Confirm>
      )}
    </section>
  );
}

function EditUser({ user, onDone, onClose }: { user?: User; onDone: () => void; onClose: () => void }) {
  const [name, setName] = useState(user?.name ?? '');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<Role>(user?.role ?? 'viewer');
  return (
    <FormDialog
      title={user ? `Edit ${user.name}` : 'Add a person'}
      action={user ? 'Save' : 'Add person'}
      run={() => (user ? call('PATCH', `/users/${user.id}`, { role, password }) : call('POST', '/users', { name, password, role }))}
      onDone={onDone}
      onClose={onClose}
    >
      {!user && (
        <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" required />
      )}
      <Field label={user ? 'New password' : 'Password'} hint={user ? 'Leave empty to keep the old one. A new one logs them out, and removes the passwords of their music apps.' : 'At least 8 characters.'} type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" minLength={8} required={!user} />
      <fieldset className="choices stacked">
        <legend>What can they do?</legend>
        <label>
          <input type="radio" name="role" checked={role === 'viewer'} onChange={() => setRole('viewer')} />
          Viewer: browse and play
        </label>
        <label>
          <input type="radio" name="role" checked={role === 'admin'} onChange={() => setRole('admin')} />
          Admin: also manage libraries and people
        </label>
      </fieldset>
    </FormDialog>
  );
}

function Account({ me }: { me: User }) {
  const [changing, setChanging] = useState(false);
  const [current, setCurrent] = useState('');
  const [password, setPassword] = useState('');
  const logout = useMutation({ mutationFn: () => call('POST', '/logout'), onSuccess: () => forgetUser(null) });
  return (
    <section>
      <h2>Your account</h2>
      <p>You're logged in as {me.name}.</p>
      <div className="actions">
        <button type="button" onClick={() => setChanging(true)}>
          Change password
        </button>
        <button type="button" onClick={() => logout.mutate()} disabled={logout.isPending}>
          Log out
        </button>
      </div>
      {logout.error && <p role="alert">{logout.error.message}</p>}
      {changing && (
        <FormDialog
          title="Change password"
          action="Change password"
          run={() => call('PUT', '/me/password', { current, password })}
          onDone={() => {
            setCurrent('');
            setPassword('');
          }}
          onClose={() => setChanging(false)}
        >
          <Field label="Current password" type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" required />
          <Field label="New password" hint="At least 8 characters. Your other browsers will be logged out." type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" minLength={8} required />
        </FormDialog>
      )}
    </section>
  );
}
