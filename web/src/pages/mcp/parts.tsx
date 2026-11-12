import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { Button } from '../../ui';
import { s } from './strings';

export const inputClass = 'h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim disabled:opacity-60';

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: (props: { id: string; 'aria-describedby'?: string }) => ReactNode }) {
  const id = useId();
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="text-[13px] font-medium">{label}</label>
      {children({ id, 'aria-describedby': hint ? `${id}-hint` : undefined })}
      {hint && <p id={`${id}-hint`} className="text-xs text-dim">{hint}</p>}
    </div>
  );
}

/** A modal dialog on the native element, which brings the focus trap, Escape and the backdrop. */
export function Dialog({ title, onClose, wide, children }: { title: string; onClose: () => void; wide?: boolean; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (dialog && !dialog.open) dialog.showModal();
  }, []);
  return (
    <dialog
      ref={ref} aria-labelledby={titleId} onClose={onClose}
      className={`m-auto max-h-[calc(100vh-32px)] ${wide ? 'w-[min(680px,calc(100vw-32px))]' : 'w-[min(560px,calc(100vw-32px))]'} rounded-[10px] border border-line bg-panel p-0 text-fg backdrop:bg-black/60`}
    >
      <h2 id={titleId} className="border-b border-panel-2 px-4 py-3 text-sm font-semibold">{title}</h2>
      {children}
    </dialog>
  );
}

/** Copies text to the clipboard; where that is blocked (plain http, no permission) it says so instead of pretending. */
export function CopyButton({ text, label }: { text: string; label: string }) {
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle');
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setState('done');
    } catch {
      setState('failed');
    }
    setTimeout(() => setState('idle'), 2500);
  }
  return (
    <Button size="sm" aria-label={label} onClick={() => void copy()}>
      {state === 'done' ? s.copied : state === 'failed' ? s.copyFailed : s.copy}
    </Button>
  );
}
