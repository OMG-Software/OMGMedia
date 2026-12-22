import { Info, SlidersHorizontal } from 'lucide-react';
import { useId, useState } from 'react';
import { qualities, type Decision, type Item, type Method, type Quality, type Track } from '../api';
import { describeConversion, qualityName } from '../format';
import { Dialog } from '../parts/Dialog';
import { player } from './player';

/** Lets people choose the most to send. */
export function QualityChoice({ value, onChange, hint }: { value: Quality; onChange: (quality: Quality) => void; hint: string }) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>Quality</label>
      <select id={id} aria-describedby={`${id}-hint`} value={value} onChange={(e) => onChange(e.target.value as Quality)}>
        {qualities.map((q) => (
          <option key={q} value={q}>
            {qualityName(q)}
          </option>
        ))}
      </select>
      <small id={`${id}-hint`}>{hint}</small>
    </div>
  );
}

interface Conversion {
  method: Method;
  reasons: string[];
  video?: Track | undefined;
  audio?: Track | undefined;
}

export const isConverted = ({ method }: { method: Method }) => method === 'remux' || method === 'transcode';

/** Says that something is converted, how, and why. */
export function Explanation({ of }: { of: Conversion }) {
  const prepared = of.method === 'prepared';
  if (!isConverted(of) && !prepared) return <p>The file is sent as it is.</p>;
  return (
    <div className="explanation">
      <p>{prepared ? 'The server sends a copy that it converted beforehand, because:' : 'The server converts this file while it plays, because:'}</p>
      <ul>
        {of.reasons.map((reason) => (
          <li key={reason}>{reason}</li>
        ))}
      </ul>
      {(of.video ?? of.audio) && <p>{describeConversion(of)}</p>}
    </div>
  );
}

/** Opens a box about how a film or song is played here. */
export function ConversionButton({ item, decision, quality }: { item: Item; decision: Decision | undefined; quality: Quality }) {
  const [open, setOpen] = useState(false);
  const film = item.kind === 'video';
  if (!film && !(decision && isConverted(decision))) return null;
  const name = film ? 'Quality' : 'Why it is converted';
  return (
    <>
      <button type="button" className="icon" onClick={() => setOpen(true)} aria-label={name}>
        {film ? <SlidersHorizontal aria-hidden /> : <Info aria-hidden />}
      </button>
      {open && (
        <Dialog title={film ? 'Quality' : 'Why this is converted'} onClose={() => setOpen(false)}>
          <div className="stack">
            {film && (
              <QualityChoice value={quality} onChange={(q) => player.setQuality(q)} hint="Less suits a slow connection. This browser remembers it." />
            )}
            {decision && <Explanation of={decision} />}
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
