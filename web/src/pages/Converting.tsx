import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router';
import { call, type Transcode, type Transcodes } from '../api';
import { clock, describeConversion } from '../format';
import { Problem } from '../parts/Message';

const refreshEvery = 2000; // ms

/** Shows admins what the server is converting, and lets them stop it. */
export function Converting() {
  const client = useQueryClient();
  // It changes all the time, but hardly anyone looks, so it's asked for and
  // isn't among the live updates.
  const query = useQuery({ queryKey: ['transcodes'], queryFn: () => call<Transcodes>('GET', '/transcodes'), refetchInterval: refreshEvery, staleTime: 0 });
  const stop = useMutation({
    mutationFn: (id: string) => call('DELETE', `/transcodes/${id}`),
    onSettled: () => client.invalidateQueries({ queryKey: ['transcodes'] }),
  });
  const { data, error } = query;
  return (
    <section>
      <h2>Converting</h2>
      <p>Films and music that a browser or a device can't play are converted while they play.</p>
      {error && <Problem error={error} />}
      {data && <p>{summary(data)}</p>}
      {data && data.jobs.length > 0 && (
        <ul className="settings-list" aria-label="Being converted">
          {data.jobs.map((job) => (
            <li key={job.id}>
              <div>
                <strong>
                  <Link to={`/item/${job.item_id}`}>{job.title}</Link>
                </strong>
                <p>For {job.for.join(', ') || 'nobody now'}</p>
                <p>{progress(job)}</p>
                <p>Why: {job.reasons.join(', ')}</p>
                <p>
                  {describeConversion(job)}
                  {job.encoder && ` Pictures are converted by ${encoderName(job.encoder)}.`}
                </p>
              </div>
              <div className="actions">
                <button type="button" onClick={() => stop.mutate(job.id)} disabled={stop.isPending} aria-label={`Stop converting ${job.title}`}>
                  Stop
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {stop.error && <p role="alert">{stop.error.message}</p>}
    </section>
  );
}

function summary({ limit, hardware, checked, jobs }: Transcodes): string {
  if (!limit) return "Converting is turned off, so they can't be played.";
  const now = jobs.length ? `${jobs.length} now, and at most ${limit} at once.` : `Nothing now. At most ${limit} at once.`;
  if (!checked) return `${now} Trying out what the hardware can do…`;
  return `${now} Pictures are converted by ${hardware.length ? `${encoderName(hardware[0] ?? '')}, or else by the processor` : 'the processor, as no graphics hardware passed a test'}.`;
}

function encoderName(name: string): string {
  const names: Record<string, string> = {
    software: 'the processor',
    NVENC: 'NVIDIA graphics (NVENC)',
    QSV: 'Intel graphics (Quick Sync)',
    VAAPI: 'graphics hardware (VA-API)',
  };
  const [kind = ''] = name.split(' '); // there may be more than one of a kind
  return name.replace(kind, names[kind] ?? kind);
}

function progress({ state, start, reached, duration, speed }: Transcode): string {
  const place = `${clock(reached)} of ${clock(duration)}${start >= 1 ? `, starting from ${clock(start)}` : ''}`;
  const fast = speed ? `, ${speed < 10 ? speed.toFixed(1) : Math.round(speed)}× as fast as it plays` : '';
  switch (state) {
    case 'starting':
      return 'Starting…';
    case 'converting':
      return `At ${place}${fast}`;
    case 'waiting':
      return `At ${place}${fast} · waiting for the player to catch up`;
    case 'finished':
      return `Done${fast}`;
  }
}
