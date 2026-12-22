import type { ReactNode } from 'react';
import { Link, useRouteError } from 'react-router';
import { useGuest } from '../data';

/** What to show in place of something that isn't there. */
export function Message({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="message">
      <h2>{title}</h2>
      {children}
    </div>
  );
}

export function Problem({ error, retry }: { error: Error; retry?: () => void }) {
  return (
    <div className="message" role="alert">
      <h2>That didn't work</h2>
      <p>{error.message}</p>
      {retry && (
        <button type="button" onClick={retry}>
          Try again
        </button>
      )}
    </div>
  );
}

export function NotFound() {
  const guest = useGuest();
  return (
    <Message title="There's nothing here">
      <p>It may have been moved or removed{guest && ', or only be there for people who log in'}.</p>
      <p>
        <Link to="/">Go to {guest ? 'the' : 'your'} libraries</Link>
      </p>
    </Message>
  );
}

/** Shown if a screen breaks, instead of an empty page. */
export function Crash() {
  const error = useRouteError();
  return (
    <Message title="This page stopped working">
      <p>{error instanceof Error ? error.message : 'The reason is unknown.'}</p>
      <button type="button" onClick={() => location.reload()}>
        Reload
      </button>
    </Message>
  );
}
