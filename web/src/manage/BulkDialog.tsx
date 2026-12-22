import { useState, type ReactNode } from 'react';
import type { BulkResult } from '../api';
import { refreshMedia } from '../data';
import { count } from '../format';
import { Dialog } from '../parts/Dialog';
import { useBulk } from './bulk';

interface Props<ID> {
  title: string;
  action: string; // on the button
  /** What was done, such as "moved to the trash". */
  did: string;
  ids: ID[];
  run: (some: ID[]) => Promise<BulkResult<ID>>;
  /** Called at the end, with those that failed. */
  onDone: (failed: ID[]) => void;
  onClose: () => void;
  disabled?: boolean;
  children: ReactNode;
}

/** Asks about something to do to one or more things, does it, and says what couldn't be done. */
export function BulkDialog<ID extends string | number>({ title, action, did, ids: wanted, run, onDone, onClose, disabled = false, children }: Props<ID>) {
  const { state, start, stop } = useBulk(run);
  const [ids] = useState(wanted); // the selection behind this shrinks as things go
  const begin = async () => {
    const end = await start(ids);
    refreshMedia();
    onDone(end.failed.map((f) => f.id));
    if (!end.failed.length && !end.problem && end.done === end.total) onClose();
  };
  if (!state) {
    return (
      <Dialog title={title} onClose={onClose}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void begin();
          }}
        >
          {children}
          <div className="actions">
            <button type="submit" className="primary" disabled={disabled}>
              {action}
            </button>
            <button type="button" onClick={onClose}>
              Cancel
            </button>
          </div>
        </form>
      </Dialog>
    );
  }
  const { running, total, done, failed, problem } = state;
  const single = total === 1;
  return (
    <Dialog title={title} onClose={() => (running ? stop() : onClose())}>
      <div className="stack">
        {!(single && failed.length) && (
          <p role="status">
            {done.toLocaleString()} of {count(total, 'item')} {did}
            {running && '…'}
          </p>
        )}
        {running && <progress max={total} value={done + failed.length} aria-label="Progress" />}
        {problem && <p role="alert">{problem}</p>}
        {failed.length > 0 && (
          <div role="alert">
            {!single && <p>{count(failed.length, 'item')} couldn't be:</p>}
            <ul className="failures">
              {failed.map((f) => (
                <li key={f.id}>
                  {f.title && <strong>{f.title}: </strong>}
                  {f.message}
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
      <div className="actions">
        <button type="button" onClick={running ? stop : onClose}>
          {running ? 'Stop' : 'Close'}
        </button>
      </div>
    </Dialog>
  );
}
