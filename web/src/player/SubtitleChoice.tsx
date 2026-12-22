import { Captions, CaptionsOff } from 'lucide-react';
import { useId, useState } from 'react';
import type { ShownSubtitle, Subtitle } from '../api';
import { subtitleNames } from '../format';
import { Dialog } from '../parts/Dialog';
import { player, type State } from './player';

interface Props {
  tracks: (Subtitle & { method?: string })[];
  value: string; // the ID of a track, or 'off'
  onChange: (id: string) => void;
}

/** Lets people choose a track. */
export function SubtitleSelect({ tracks, value, onChange }: Props) {
  const id = useId();
  const names = subtitleNames(tracks);
  return (
    <div className="field">
      <label htmlFor={id}>Subtitles</label>
      <select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="off">Off</option>
        {tracks.map((track, i) => (
          <option key={track.id} value={track.id} disabled={track.method === 'hidden'}>
            {names[i]}
          </option>
        ))}
      </select>
    </div>
  );
}

/** Lets people have text made part of the picture. */
export function DrawChoice({ checked, onChange, hint }: { checked: boolean; onChange: (draw: boolean) => void; hint: string }) {
  const id = useId();
  return (
    <div className="field">
      <label className="check">
        <input type="checkbox" aria-describedby={id} checked={checked} onChange={(e) => onChange(e.target.checked)} />
        Draw them onto the picture
      </label>
      <small id={id}>{hint}</small>
    </div>
  );
}

/** Says why subtitles are shown the way they are. */
export function SubtitleNote({ of }: { of: ShownSubtitle | null | undefined }) {
  if (!of?.reason) return null;
  const reason = of.reason.charAt(0).toUpperCase() + of.reason.slice(1);
  return <p>{of.method === 'hidden' ? `They can't be shown: ${of.reason}.` : `${reason}.`}</p>;
}

/** Opens a box to choose subtitles for the film that's playing here. */
export function SubtitleButton({ state }: { state: State }) {
  const [open, setOpen] = useState(false);
  const tracks = state.decision?.subtitles ?? [];
  if (!tracks.length) return null;
  const shown = state.decision?.subtitle;
  const track = tracks.find((t) => t.id === shown?.id);
  const drawable = track?.method === 'text' && track.drawable;
  return (
    <>
      <button type="button" className="icon" onClick={() => setOpen(true)} aria-label="Subtitles">
        {shown && shown.method !== 'hidden' ? <Captions aria-hidden /> : <CaptionsOff aria-hidden />}
      </button>
      {open && (
        <Dialog title="Subtitles" onClose={() => setOpen(false)}>
          <div className="stack">
            <SubtitleSelect tracks={tracks} value={shown?.id ?? 'off'} onChange={(id) => player.setSubtitle(id)} />
            {drawable && (
              <DrawChoice
                checked={shown?.method === 'draw'}
                onChange={(draw) => player.setSubtitle(track.id, draw)}
                hint={
                  track.styled
                    ? 'These have a look of their own, which only shows this way. The server has to convert the film for it.'
                    : 'The server has to convert the film for this.'
                }
              />
            )}
            {!drawable && <SubtitleNote of={shown} />}
            {state.subtitleProblem && <p role="alert">{state.subtitleProblem}</p>}
          </div>
          <div className="actions end">
            <button type="button" onClick={() => setOpen(false)}>
              Close
            </button>
          </div>
        </Dialog>
      )}
    </>
  );
}
