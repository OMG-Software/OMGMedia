import { useMutation } from '@tanstack/react-query';
import { Star } from 'lucide-react';
import { call } from '../api';
import { refreshStars, useGuest } from '../data';

/** Marks a song, an album or an artist as a favourite, here and in music apps. */
export function StarButton({ path, starred }: { path: string; starred: boolean }) {
  const change = useMutation({
    mutationFn: () => call('PUT', `${path}/star`, { starred: !starred }),
    onSuccess: refreshStars,
  });
  if (useGuest()) return null;
  return (
    <>
      <button type="button" aria-pressed={starred} disabled={change.isPending} onClick={() => change.mutate()}>
        <Star aria-hidden className={starred ? 'starred' : undefined} /> {starred ? 'Starred' : 'Star'}
      </button>
      {change.error && <p role="alert">{change.error.message}</p>}
    </>
  );
}
