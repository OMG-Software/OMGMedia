import { useMutation } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { Dialog } from './Dialog';

interface Props {
  title: string;
  action: string; // on the button
  run: () => Promise<unknown>;
  onDone: () => void;
  onClose: () => void;
  disabled?: boolean;
  children: ReactNode;
}

/** A box with a form, or a question, and what to do about it. */
export function FormDialog({ title, action, run, onDone, onClose, disabled = false, children }: Props) {
  const submit = useMutation({
    mutationFn: run,
    onSuccess: () => {
      onDone();
      onClose();
    },
  });
  return (
    <Dialog title={title} onClose={onClose}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          submit.mutate();
        }}
      >
        {children}
        {submit.error && <p role="alert">{submit.error.message}</p>}
        <div className="actions">
          <button type="submit" className="primary" disabled={disabled || submit.isPending}>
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

export const Confirm = FormDialog;
