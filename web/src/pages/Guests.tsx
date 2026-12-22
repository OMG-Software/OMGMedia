import { useMutation, useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { call } from '../api';
import { client, guestsQuery, librariesQuery } from '../data';
import { Problem } from '../parts/Message';

/** Lets admins choose whether people can look around without logging in. */
export function Guests() {
  const guests = useQuery(guestsQuery);
  const open = useQuery(librariesQuery).data?.filter((l) => l.public).map((l) => l.name) ?? [];
  const [wanted, setWanted] = useState<boolean>(); // until the server has answered
  const change = useMutation({
    mutationFn: (enabled: boolean) => call<{ enabled: boolean }>('PUT', '/guests', { enabled }),
    onSuccess: (now) => client.setQueryData(guestsQuery.queryKey, now),
    onSettled: () => setWanted(undefined),
  });
  const enabled = wanted ?? guests.data?.enabled ?? false;
  return (
    <section>
      <h2>Guests</h2>
      {guests.error && <Problem error={guests.error} />}
      <label className="check">
        <input
          type="checkbox"
          checked={enabled}
          disabled={!guests.data || wanted !== undefined}
          onChange={(e) => {
            setWanted(e.target.checked);
            change.mutate(e.target.checked);
          }}
          aria-describedby="guests-hint"
        />
        Enable guest access
      </label>
      <small id="guests-hint">Anyone who can open this web page can then see and play what's in public libraries, without logging in. Guests can't change anything, or play to TVs.</small>
      {change.error && <p role="alert">{change.error.message}</p>}
      {enabled && (
        <p>{open.length ? `Guests see: ${open.join(', ')}.` : "No library is public yet, so guests don't see anything. Edit a library above to make it public."}</p>
      )}
    </section>
  );
}
