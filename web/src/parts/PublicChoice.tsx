/** Lets admins choose whether guests see a library. */
export function PublicChoice({ value, onChange }: { value: boolean; onChange: (open: boolean) => void }) {
  return (
    <>
      <label className="check">
        <input type="checkbox" checked={value} onChange={(e) => onChange(e.target.checked)} aria-describedby="public-hint" />
        Make this library public
      </label>
      <small id="public-hint">People can then see and play what's in it without logging in, while guest access is enabled in Settings.</small>
    </>
  );
}
