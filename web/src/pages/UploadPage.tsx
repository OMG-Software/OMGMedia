import { useMutation, useQuery } from '@tanstack/react-query';
import { FileUp } from 'lucide-react';
import { useEffect, useState, type DragEvent } from 'react';
import { Link, useSearchParams } from 'react-router';
import { call, type Library, type Upload } from '../api';
import { client, librariesQuery, meQuery, uploadsQuery } from '../data';
import { ago, count, fileSize } from '../format';
import { LibraryFolders, pathOf, type Destination } from '../manage/LibraryFolders';
import { Field } from '../parts/Field';
import { Confirm } from '../parts/FormDialog';
import { Message, NotFound } from '../parts/Message';
import { useTitle } from '../parts/useTitle';
import { isSame, uploader, type Job } from '../upload/uploader';
import { useUploads } from '../upload/useUploads';

const refreshUploads = () => client.invalidateQueries({ queryKey: uploadsQuery.queryKey });

export function UploadPage() {
  useTitle('Upload');
  const admin = useQuery(meQuery).data?.role === 'admin';
  const libraries = useQuery(librariesQuery).data;
  const [search, setSearch] = useSearchParams();
  if (!admin) return <NotFound />;
  if (!libraries) return <p className="loading">Loading…</p>;
  const library = libraries.find((l) => l.id === Number(search.get('library'))) ?? libraries.find((l) => l.writable) ?? libraries[0];
  return (
    <div className="narrow">
      <h1>Upload</h1>
      {library ? (
        <Chooser
          key={library.id}
          library={library}
          all={libraries}
          start={search.get('folder') ?? ''}
          onLibrary={(id) => setSearch({ library: String(id) }, { replace: true })}
        />
      ) : (
        <Message title="There's no library yet">
          <p>
            Add one in <Link to="/settings">Settings</Link> first.
          </p>
        </Message>
      )}
      <Jobs />
      <Unfinished libraries={libraries} />
    </div>
  );
}

interface ChooserProps {
  library: Library;
  all: Library[];
  start: string; // the folder to begin with, or '' for the top
  onLibrary: (id: number) => void;
}

function Chooser({ library, all, start, onLibrary }: ChooserProps) {
  const [to, setTo] = useState<Destination>({ folder: start, added: '' });
  const [over, setOver] = useState(false);
  const add = (files: FileList | null) => {
    if (files?.length) void uploader.add([...files], library.id, pathOf(to));
  };
  const onDrag = (event: DragEvent) => {
    event.preventDefault(); // or the browser would open the files
    setOver(event.type === 'dragover');
    if (event.type === 'drop') add(event.dataTransfer.files);
  };
  return (
    <div className="stack">
      <div className="field">
        <label htmlFor="upload-library">Library</label>
        <select id="upload-library" value={library.id} onChange={(e) => onLibrary(Number(e.target.value))}>
          {all.map((l) => (
            <option key={l.id} value={l.id}>
              {l.name}
            </option>
          ))}
        </select>
      </div>
      {library.writable ? (
        <>
          <LibraryFolders libraryID={library.id} value={to} onChange={setTo} />
          <div className={over ? 'drop over' : 'drop'} onDragOver={onDrag} onDragLeave={onDrag} onDrop={onDrag}>
            <FileUp aria-hidden />
            <label className="button primary">
              Choose files
              <input
                type="file"
                multiple
                onChange={(e) => {
                  add(e.target.files);
                  e.target.value = '';
                }}
              />
            </label>
            <p>or drop them here. Subtitles can come along with films.</p>
          </div>
        </>
      ) : (
        <ReadOnly library={library} />
      )}
    </div>
  );
}

/** Libraries are read-only until an admin says otherwise. This is where they can. */
function ReadOnly({ library }: { library: Library }) {
  const [asking, setAsking] = useState(false);
  return (
    <>
      <p>{library.name} is read-only, so nothing can be uploaded to it yet.</p>
      <div className="actions">
        <button type="button" className="primary" onClick={() => setAsking(true)}>
          Allow uploads
        </button>
      </div>
      {asking && (
        <Confirm
          title={`Allow uploads to ${library.name}?`}
          action="Allow"
          run={() => call('PATCH', `/libraries/${library.id}`, { writable: true })}
          onDone={() => void client.invalidateQueries({ queryKey: librariesQuery.queryKey })}
          onClose={() => setAsking(false)}
        >
          <p>Admins can then also rename, move and delete the files in it. Deleted files wait in a trash folder. You can turn this off again in Settings.</p>
        </Confirm>
      )}
    </>
  );
}

function Jobs() {
  const jobs = useUploads();
  // The server's list changes as they come and go.
  const known = jobs.map((j) => `${j.id}${j.state === 'done'}`).join();
  useEffect(() => void refreshUploads(), [known]);
  if (!jobs.length) return null;
  const done = jobs.filter((j) => j.state === 'done');
  return (
    <section>
      <h2>Uploading</h2>
      <ul className="settings-list" aria-label="Uploading">
        {jobs.map((job) => (
          <JobRow key={job.key} job={job} />
        ))}
      </ul>
      {done.length > 0 && (
        <button type="button" onClick={() => done.forEach((j) => void uploader.discard(j.key))}>
          Clear finished
        </button>
      )}
    </section>
  );
}

function stateOf(job: Job): string {
  const sizes = `${fileSize(job.sent)} of ${fileSize(job.file.size)}`;
  switch (job.state) {
    case 'waiting':
      return `Waiting · ${fileSize(job.file.size)}`;
    case 'sending':
      return sizes;
    case 'retrying':
      return `${sizes} · Trying again…`;
    case 'checking':
      return 'Checking the file…';
    case 'paused':
      return `Paused at ${sizes}`;
    case 'failed':
      return `Stopped at ${sizes}`;
    case 'done':
      return `Done · ${fileSize(job.file.size)}`;
  }
}

function JobRow({ job }: { job: Job }) {
  const [name, setName] = useState(job.name);
  const discard = useMutation({ mutationFn: () => uploader.discard(job.key), onSettled: refreshUploads });
  const { state } = job;
  const active = state === 'waiting' || state === 'sending' || state === 'retrying';
  return (
    <li>
      <div>
        <strong className="path">{job.name}</strong>
        <p>{stateOf(job)}</p>
        {state !== 'done' && <progress max={Math.max(1, job.file.size)} value={state === 'checking' ? undefined : job.sent} aria-label={`Progress of ${job.name}`} />}
        {job.problem && <p role={state === 'failed' ? 'alert' : undefined}>{job.problem}</p>}
      </div>
      <div className="actions">
        {active && (
          <button type="button" onClick={() => uploader.pause(job.key)} aria-label={`Pause ${job.name}`}>
            Pause
          </button>
        )}
        {(state === 'paused' || (state === 'failed' && !job.taken)) && (
          <button type="button" onClick={() => uploader.resume(job.key)} aria-label={`Resume ${job.name}`}>
            Resume
          </button>
        )}
        {state !== 'done' && state !== 'checking' && (
          <button type="button" onClick={() => discard.mutate()} aria-label={`Discard ${job.name}`}>
            Discard
          </button>
        )}
      </div>
      {job.taken && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            uploader.resume(job.key, name);
          }}
        >
          <Field label="Upload it under another name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" spellCheck={false} required />
          <div className="actions">
            <button type="submit" disabled={name === job.name}>
              Use this name
            </button>
          </div>
        </form>
      )}
    </li>
  );
}

/** Uploads that were cut off, such as when the page was reloaded. */
function Unfinished({ libraries }: { libraries: Library[] }) {
  const jobs = useUploads();
  const uploads = useQuery({ ...uploadsQuery, refetchInterval: 10_000 }).data ?? [];
  const others = uploads.filter((u) => !jobs.some((j) => j.id === u.id));
  if (!others.length) return null;
  return (
    <section>
      <h2>Unfinished</h2>
      <p>The browser can't open a file again by itself. Choose the same one, and it goes on from where it was. After a week they're cleared away.</p>
      <ul className="settings-list" aria-label="Unfinished">
        {others.map((u) => (
          <UnfinishedRow key={u.id} upload={u} library={libraries.find((l) => l.id === u.library_id)} />
        ))}
      </ul>
    </section>
  );
}

function UnfinishedRow({ upload, library }: { upload: Upload; library: Library | undefined }) {
  const [wrong, setWrong] = useState(false);
  const discard = useMutation({ mutationFn: () => call('DELETE', `/uploads/${upload.id}`), onSettled: refreshUploads });
  return (
    <li>
      <div>
        <strong className="path">{upload.name}</strong>
        <p>
          {fileSize(upload.received)} of {fileSize(upload.size)} · {[library?.name, upload.folder].filter(Boolean).join('/')}
          {upload.user && ` · by ${upload.user}`}
          {` · file from ${ago(new Date(upload.modified).toISOString())}`}
        </p>
        {wrong && <p role="alert">That's another file. Choose the one this was started with, or start again.</p>}
        {discard.error && <p role="alert">{discard.error.message}</p>}
      </div>
      <div className="actions">
        <label className="button">
          Choose the file
          <input
            type="file"
            aria-label={`Choose the file for ${upload.name}`}
            onChange={(e) => {
              const [file] = e.target.files ?? [];
              e.target.value = '';
              if (!file) return;
              if (isSame(file, upload)) uploader.resumeWith(file, upload);
              else setWrong(true);
            }}
          />
        </label>
        <button type="button" onClick={() => discard.mutate()} disabled={discard.isPending} aria-label={`Discard ${upload.name}`}>
          Discard
        </button>
      </div>
    </li>
  );
}

/** What's being uploaded, along the bottom of other pages. */
export function UploadBar() {
  const jobs = useUploads();
  const left = jobs.filter((j) => j.state !== 'done');
  const [failed] = left.filter((j) => j.state === 'failed');
  if (!left.length) return null;
  const now = left.find((j) => j.state === 'sending' || j.state === 'retrying' || j.state === 'checking');
  const total = left.reduce((sum, j) => sum + j.file.size, 0);
  const sent = left.reduce((sum, j) => sum + j.sent, 0);
  return (
    <div className="notice">
      <span className="upload-line">
        {now ? `Uploading ${count(left.length, 'file')}: ${now.name}` : failed ? `${failed.name} couldn't be uploaded` : `${count(left.length, 'upload')} paused`}
        <progress max={Math.max(1, total)} value={sent} aria-label="Uploaded" />
      </span>
      <Link to="/upload">Show</Link>
    </div>
  );
}
