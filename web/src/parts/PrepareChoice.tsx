import type { Prepare } from '../api';

const choices: [Prepare, string][] = [
  ['off', 'None'],
  ['played', 'Those that had to be converted when someone played them'],
  ['all', "Every film that common devices can't play"],
];

/** Lets admins choose which films of a library get a copy that nearly every device can play. */
export function PrepareChoice({ value, onChange }: { value: Prepare; onChange: (prepare: Prepare) => void }) {
  return (
    <fieldset className="choices stacked">
      <legend>Which films should get a prepared copy?</legend>
      {choices.map(([choice, label]) => (
        <label key={choice}>
          <input type="radio" name="prepare" checked={value === choice} onChange={() => onChange(choice)} />
          {label}
        </label>
      ))}
      <small>Copies are made when the server has nothing better to do, and are kept apart from your files, which never change. For every film this can take days, and a lot of room.</small>
    </fieldset>
  );
}
