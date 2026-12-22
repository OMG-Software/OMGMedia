import { useMutation, useQuery } from '@tanstack/react-query';
import { useId, useState } from 'react';
import { call, type Device, type DeviceChange, type Devices as All, type Profile, type Quality, type Recording } from '../api';
import { client, devicesQuery, meQuery, profilesQuery } from '../data';
import { ago, clock, count } from '../format';
import { Field } from '../parts/Field';
import { Confirm, FormDialog } from '../parts/FormDialog';
import { Message, NotFound, Problem } from '../parts/Message';
import { useTitle } from '../parts/useTitle';
import { QualityChoice } from '../player/Conversion';

const refreshEvery = 5000; // ms

const path = (d: Device) => `/devices/${encodeURIComponent(d.id)}`;
const refresh = () => client.invalidateQueries({ queryKey: ['devices'] });

/** Shows admins which devices have been here, and lets them change how each is treated. */
export function Devices() {
  useTitle('Devices');
  const admin = useQuery(meQuery).data?.role === 'admin';
  // Hardly anyone looks, so it's asked for and isn't among the live updates.
  const query = useQuery({ ...devicesQuery, enabled: admin, refetchInterval: refreshEvery });
  const profiles = useQuery({ ...profilesQuery, enabled: admin }).data?.profiles ?? [];
  if (!admin) return <NotFound />;
  if (query.error && !query.data) return <Problem error={query.error} retry={() => void query.refetch()} />;
  if (!query.data) return <p className="loading">Loading…</p>;
  const { available, devices, recording } = query.data;
  if (!available) {
    return (
      <div className="narrow">
        <h1>Devices</h1>
        <Message title="DLNA is turned off">
          <p>So no device can find this server, and nothing can be played on one, Chromecasts and FCast receivers included. The setting is dlna.enabled.</p>
        </Message>
      </div>
    );
  }
  return (
    <div className="narrow">
      <h1>Devices</h1>
      <p>Every TV, speaker or player that things can be played on, or that has looked at the shared libraries. What you change here counts from the device's next request.</p>
      {recording && <RecordingState recording={recording} now={query.dataUpdatedAt} device={devices.find((d) => d.id === recording.device)} />}
      {devices.length === 0 ? (
        <Message title="No devices yet">
          <p>Turn on a TV on the same network, and look for this server among its media sources.</p>
        </Message>
      ) : (
        <ul className="settings-list" aria-label="Devices">
          {devices.map((d) => (
            <Row key={d.id} device={d} profiles={profiles} recording={recording} />
          ))}
        </ul>
      )}
      <ProfileList />
    </div>
  );
}

function Row({ device: d, profiles, recording }: { device: Device; profiles: Profile[]; recording: All['recording'] }) {
  const [doing, setDoing] = useState<'edit' | 'forget' | 'record'>();
  const close = () => setDoing(undefined);
  const using = profiles.find((p) => p.id === d.using);
  const model = [d.maker, d.model].filter(Boolean).join(' ');
  return (
    <li>
      <div>
        <strong>{d.name}</strong>
        <p>
          {[
            d.blocked && 'Blocked',
            d.renderer ? 'Can be played on' : 'Only seen looking for things to play',
            d.here ? 'here now' : d.seen && `last seen ${ago(d.seen)}`,
            d.address,
          ]
            .filter(Boolean)
            .join(' · ')}
        </p>
        {(model || (d.label && d.says_name)) && <p>{[d.label && d.says_name && `Calls itself ${d.says_name}`, model].filter(Boolean).join(' · ')}</p>}
        {d.agent && <p className="path">{d.agent}</p>}
        <p>
          Profile: {using?.name ?? d.using} ({d.profile === d.using ? 'chosen here' : 'found by itself'}
          {using && `, ${using.tested ? 'tested' : 'not tested'}`})
        </p>
        {d.profile && d.profile !== d.using && <p role="alert">The profile that was chosen, {d.profile}, isn't there any more.</p>}
      </div>
      <div className="actions">
        <button type="button" onClick={() => setDoing('edit')} aria-label={`Edit ${d.name}`}>
          Edit
        </button>
        <button type="button" onClick={() => setDoing('record')} disabled={recording?.running} aria-label={`Record ${d.name}`}>
          Record
        </button>
        <button type="button" onClick={() => setDoing('forget')} aria-label={`Forget ${d.name}`}>
          Forget
        </button>
      </div>
      {doing === 'edit' && <Edit device={d} profiles={profiles} onClose={close} />}
      {doing === 'forget' && (
        <Confirm title={`Forget ${d.name}?`} action="Forget device" run={() => call('DELETE', path(d))} onDone={() => void refresh()} onClose={close}>
          <p>
            What was chosen for it is forgotten too{d.blocked && ', so it is no longer blocked'}. If it comes back, it's treated like a new device.
          </p>
        </Confirm>
      )}
      {doing === 'record' && (
        <Confirm title={`Record ${d.name}?`} action="Start recording" run={() => call('POST', `${path(d)}/recording`)} onDone={() => void refresh()} onClose={close}>
          <p>
            For at most 15 minutes, the server keeps what it and this device say to each other, so that someone can find out what goes wrong. Start it, and then do on the device what
            doesn't work.
          </p>
          {/^f?cast:/.test(d.id) && <p>Of a Chromecast or FCast receiver, that's only what it fetches. What it's told to do isn't kept.</p>}
          <p>It's only kept in memory, and takes the place of an earlier recording.</p>
        </Confirm>
      )}
    </li>
  );
}

function Edit({ device: d, profiles, onClose }: { device: Device; profiles: Profile[]; onClose: () => void }) {
  const id = useId();
  const [label, setLabel] = useState(d.label);
  const [profile, setProfile] = useState(d.profile);
  const [quality, setQuality] = useState<Quality>(d.quality);
  const [draw, setDraw] = useState(d.draw_subtitles);
  const [blocked, setBlocked] = useState(d.blocked);
  const change: DeviceChange = { label, profile, quality, draw_subtitles: draw, blocked };
  return (
    <FormDialog title={`Edit ${d.name}`} action="Save" run={() => call('PATCH', path(d), change)} onDone={() => void refresh()} onClose={onClose}>
      <Field label="Name" hint={d.says_name ? `Leave it empty to use its own: ${d.says_name}.` : 'Leave it empty to go by its address.'} value={label} onChange={(e) => setLabel(e.target.value)} maxLength={60} autoComplete="off" />
      <div className="field">
        <label htmlFor={`${id}-profile`}>Profile</label>
        <select id={`${id}-profile`} aria-describedby={`${id}-profile-hint`} value={profile} onChange={(e) => setProfile(e.target.value)}>
          <option value="">Find one that fits</option>
          {profile && !profiles.some((p) => p.id === profile) && <option value={profile}>{profile} (missing)</option>}
          {profiles.map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
              {!p.tested && ' (not tested)'}
            </option>
          ))}
        </select>
        <small id={`${id}-profile-hint`}>It says what the device can play, and what's unusual about it.</small>
      </div>
      {d.renderer && (
        <>
          <QualityChoice value={quality} onChange={setQuality} hint="The most to send when something is played on it from here." />
          <label className="check">
            <input type="checkbox" checked={draw} onChange={(e) => setDraw(e.target.checked)} />
            Draw subtitles onto the picture when playing on it from here
          </label>
        </>
      )}
      <label className="check">
        <input type="checkbox" checked={blocked} onChange={(e) => setBlocked(e.target.checked)} aria-describedby={`${id}-blocked`} />
        Block this device
      </label>
      <small id={`${id}-blocked`}>
        It can't open the libraries, nothing can be played on it from here, and what plays now stops. But the server only knows a device by its address, {d.address || "which isn't known yet"}.
        {d.renderer ? ' If that changes, the block follows once the device has been found again.' : ' If that changes, the device is no longer blocked, and whatever gets the address next is.'} To be sure that
        nobody sees a library, don't share it.
      </small>
    </FormDialog>
  );
}

function RecordingState({ recording, now, device }: { recording: Recording; now: number; device: Device | undefined }) {
  const name = device?.name ?? 'a device';
  const stop = useMutation({ mutationFn: () => call('POST', '/recording/stop'), onSettled: refresh });
  const discard = useMutation({ mutationFn: () => call('DELETE', '/recording'), onSettled: refresh });
  const error = stop.error ?? discard.error;
  const left = Math.max(0, (new Date(recording.ends).getTime() - now) / 1000);
  return (
    <section aria-label="Recording">
      <h2>Recording: {name}</h2>
      <p>
        {recording.running
          ? `${count(recording.exchanges, 'request')} so far. It ends by itself in ${clock(left)}.`
          : `It ${recording.full ? 'was full, so it has' : 'has'} ended, with ${count(recording.exchanges, 'request')}.`}
      </p>
      {!recording.running && recording.exchanges > 0 && (
        <p>
          The file leaves out titles, names, addresses, serial numbers and secrets, as far as a program can tell. <strong>Look through it before you share it.</strong> It's a ZIP file with
          plain text inside, and about.txt says what's in it.
        </p>
      )}
      <div className="actions">
        {recording.running ? (
          <button type="button" onClick={() => stop.mutate()} disabled={stop.isPending}>
            Stop recording
          </button>
        ) : recording.exchanges > 0 && (
          <a className="button" href="/api/v1/recording/bundle" download>
            Download
          </a>
        )}
        <button type="button" onClick={() => discard.mutate()} disabled={discard.isPending}>
          Throw it away
        </button>
      </div>
      {error && <p role="alert">{error.message}</p>}
    </section>
  );
}

function ProfileList() {
  const query = useQuery(profilesQuery);
  const reload = useMutation({
    mutationFn: () => call('POST', '/profiles/reload'),
    onSettled: () => Promise.all([client.invalidateQueries({ queryKey: ['profiles'] }), refresh()]),
  });
  const { profiles = [], problems = [], folder } = query.data ?? {};
  return (
    <section>
      <h2>Profiles</h2>
      <p>A profile says how to treat a kind of device. Those that haven't been tested come from what others wrote about the device, and may be wrong.</p>
      {query.error && <Problem error={query.error} />}
      {problems.map((p) => (
        <div key={p.file} role="alert" className="explanation">
          <p>
            <strong>{p.file}</strong> can't be used:
          </p>
          <ul>
            {p.error.split('\n').map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </div>
      ))}
      <ul className="settings-list" aria-label="Profiles">
        {profiles.map((p) => (
          <li key={p.id}>
            <div>
              <strong>{p.name}</strong>
              <p>
                {[p.id, p.tested ? 'tested' : 'not tested', p.own && 'your own'].filter(Boolean).join(' · ')}
              </p>
              {p.evidence && (
                <details>
                  <summary>Where it comes from</summary>
                  <p>{p.evidence}</p>
                </details>
              )}
            </div>
          </li>
        ))}
      </ul>
      <p>
        To add one, or to replace one of these, put a file in this folder on the server. The documentation says how to write it.
      </p>
      {folder && <p className="path">{folder}</p>}
      <div className="actions">
        <button type="button" onClick={() => reload.mutate()} disabled={reload.isPending}>
          Read the files again
        </button>
      </div>
      {reload.error && <p role="alert">{reload.error.message}</p>}
    </section>
  );
}
