import { useEffect, useRef, useState } from 'react';

interface Props {
  label: string;
  value: number;
  max: number;
  step: number;
  text: string; // the value in words
  onChange: (value: number) => void;
}

export function Slider({ label, value, max, step, text, onChange }: Props) {
  return (
    <input
      type="range"
      min={0}
      max={max}
      step={step}
      value={Math.min(value, max)}
      style={{ '--filled': `${(Math.min(value, max) / max) * 100}%` }}
      onChange={(e) => onChange(Number(e.target.value))}
      aria-label={label}
      aria-valuetext={text}
    />
  );
}

/**
 * For a value that lives elsewhere and takes a moment to change. It returns
 * what to show, which is what the user last chose until that has been sent,
 * and a function to change it. That only sends once the user pauses.
 */
export function useSlow(value: number, send: (value: number) => Promise<unknown>, wait = 250): [number, (value: number) => void] {
  const [wanted, setWanted] = useState<number>();
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  const change = (next: number) => {
    setWanted(next);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => {
      // If it has changed again since, there's more to come.
      void send(next).finally(() => setWanted((now) => (now === next ? undefined : now)));
    }, wait);
  };
  return [wanted ?? value, change];
}
