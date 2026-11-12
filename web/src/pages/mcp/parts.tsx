import { Check, Copy, Info } from 'lucide-react';
import { useEffect, useId, useRef, useState, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { Button } from '../../ui';
import { Drawer } from '../../ui/Drawer';
import { s } from './strings';

/** The motion every small transition on these pages uses; tokens from styles.css when present. */
export const ease = 'duration-[var(--motion-duration-fast,150ms)] ease-[var(--motion-ease-out,cubic-bezier(0.2,0,0,1))]';
export const easeBase = 'duration-[var(--motion-duration-base,200ms)] ease-[var(--motion-ease-out,cubic-bezier(0.2,0,0,1))]';

export const inputClass = `h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim transition-[border-color,box-shadow] ${ease} focus:border-accent-fg/60 focus:outline-none disabled:opacity-60`;

export function Field({ label, children }: { label: string; children: (props: { id: string }) => ReactNode }) {
  const id = useId();
  return (
    <div className="flex flex-col gap-1.5">
      <label htmlFor={id} className="text-[13px] font-medium text-muted">{label}</label>
      {children({ id })}
    </div>
  );
}

/** A square button that is only an icon; its name is both the accessible name and the hover hint. */
export function IconButton({ label, children, className = '', ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) {
  return (
    <button
      type="button" aria-label={label} title={label} {...props}
      className={`relative inline-flex size-8 shrink-0 items-center justify-center rounded-lg text-muted transition-[background-color,color,scale] ${ease} hover:bg-panel-2 hover:text-fg active:scale-95 disabled:pointer-events-none disabled:opacity-50 ${className}`}
    >
      {children}
    </button>
  );
}

/**
 * An on/off switch. When `blocked` it stays focusable so its hint (`title`) can still be read, but it
 * does not change.
 */
export function Switch({ checked, onChange, label, blocked, hint }: { checked: boolean; onChange: (next: boolean) => void; label: string; blocked?: boolean; hint?: string }) {
  return (
    <button
      type="button" role="switch" aria-checked={checked} aria-label={label} aria-disabled={blocked || undefined} title={hint}
      onClick={() => { if (!blocked) onChange(!checked); }}
      className={`group relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-[background-color,border-color] ${easeBase}
        ${checked ? 'border-accent bg-accent' : 'border-line-strong bg-panel-2'} ${blocked ? 'cursor-not-allowed opacity-45' : 'cursor-pointer'}`}
    >
      <span
        aria-hidden
        className={`size-3.5 rounded-full shadow-sm transition-[translate,background-color,scale] ${easeBase} group-active:scale-90
          ${checked ? 'translate-x-[17px] bg-white' : 'translate-x-[2px] bg-muted'}`}
      />
    </button>
  );
}

/** A small neutral label, such as the connection method. */
export function Tag({ children, tone = 'neutral', title }: { children: ReactNode; tone?: 'neutral' | 'quiet' | 'warn' | 'ok'; title?: string }) {
  const tones = { neutral: 'border-line-strong text-muted', quiet: 'border-line text-dim', warn: 'border-warn/35 bg-warn-soft text-warn', ok: 'border-ok-line text-ok' };
  return <span title={title} className={`inline-flex h-5 shrink-0 items-center whitespace-nowrap rounded border px-1.5 text-[11px] font-medium leading-none ${tones[tone]}`}>{children}</span>;
}

/** An information icon whose text shows on hover and on keyboard focus. */
export function InfoTip({ label, children }: { label: string; children: ReactNode }) {
  const id = useId();
  return (
    <span className="group relative inline-flex">
      <button type="button" aria-label={label} aria-describedby={id} className={`inline-flex size-6 items-center justify-center rounded-md text-dim transition-colors ${ease} hover:text-fg`}>
        <Info size={15} aria-hidden />
      </button>
      <span
        role="tooltip" id={id}
        className={`pointer-events-none absolute left-0 top-full z-20 mt-1.5 w-[300px] rounded-lg border border-line-strong bg-panel-2 px-3 py-2 text-xs leading-5 text-fg shadow-[0_12px_32px_-8px_rgb(0_0_0/0.6)]
          invisible translate-y-1 opacity-0 transition-[opacity,translate,visibility] ${ease} group-hover:visible group-hover:translate-y-0 group-hover:opacity-100 group-focus-within:visible group-focus-within:translate-y-0 group-focus-within:opacity-100`}
      >
        {children}
      </span>
    </span>
  );
}

/**
 * A region that opens and closes by animating its height (the grid-rows technique), fading its
 * content with it. The content mounts on first open and stays, so closing can animate.
 */
export function Expand({ open, id, children }: { open: boolean; id?: string; children: ReactNode }) {
  const [opened, setOpened] = useState(open);
  if (open && !opened) setOpened(true);
  return (
    <div
      id={id} inert={!open}
      className={`grid transition-[grid-template-rows,opacity] ${easeBase} motion-reduce:transition-none ${open ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0'}`}
    >
      <div className="min-h-0 overflow-hidden">{opened && children}</div>
    </div>
  );
}

/** Copies text to the clipboard; where that is blocked (plain http, no permission) it says so instead of pretending. */
export function CopyButton({ text, label, variant = 'secondary', showText = true }: { text: string; label: string; variant?: 'secondary' | 'primary'; showText?: boolean }) {
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle');
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setState('done');
    } catch {
      setState('failed');
    }
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState('idle'), 2000);
  }
  const icon = state === 'done' ? <Check size={14} aria-hidden className="text-ok" /> : <Copy size={14} aria-hidden />;
  if (!showText) return <IconButton label={state === 'failed' ? s.copyFailed : label} onClick={() => void copy()}>{icon}</IconButton>;
  return (
    <Button size="sm" variant={variant} aria-label={label} onClick={() => void copy()} className={`transition-[filter,background-color,scale] ${ease} active:scale-[0.97]`}>
      {icon}
      <span>{state === 'done' ? s.copied : state === 'failed' ? s.copyFailed : s.copy}</span>
    </Button>
  );
}

/** A centered dialog on the shared drawer, for forms and confirmations. */
export function Dialog({ open, title, onClose, width, footer, children }: { open: boolean; title: ReactNode; onClose: () => void; width?: string; footer?: ReactNode; children: ReactNode }) {
  return (
    <Drawer placement="center" open={open} onClose={onClose} title={title} closeLabel={s.close} width={width} footer={footer}>
      {children}
    </Drawer>
  );
}

/** Asks before something that cannot be undone, saying what will happen. */
export function Confirm({ open, title, text, confirmLabel, danger, pending, error, onConfirm, onClose }: {
  open: boolean; title: string; text: string; confirmLabel: string; danger?: boolean; pending?: boolean; error?: string;
  onConfirm: () => void; onClose: () => void;
}) {
  // Mounted on first open only (a list may hold one per row), then kept so it can animate out.
  const [used, setUsed] = useState(open);
  if (open && !used) setUsed(true);
  if (!used) return null;
  return (
    <Dialog
      open={open} title={title} onClose={onClose} width="w-[440px]"
      footer={(
        <div className="ml-auto flex gap-2">
          <Button onClick={onClose}>{s.cancel}</Button>
          <Button variant={danger ? 'danger' : 'primary'} disabled={pending} onClick={onConfirm} className="active:scale-[0.97]">{confirmLabel}</Button>
        </div>
      )}
    >
      <div className="flex flex-col gap-2 px-5 py-4">
        <p className="text-[13px] leading-[22px] text-muted">{text}</p>
        {error && <p role="alert" className="text-[13px] text-bad">{error}</p>}
      </div>
    </Dialog>
  );
}

/** Placeholder rows while a list loads. */
export function SkeletonRows({ rows = 3, className = '' }: { rows?: number; className?: string }) {
  return (
    <div aria-hidden className={`flex flex-col ${className}`}>
      {Array.from({ length: rows }, (_, index) => (
        <div key={index} className="flex items-center gap-4 border-t border-panel-2 px-4 py-4 first:border-t-0">
          <span className="h-3.5 w-40 animate-pulse rounded bg-panel-2 motion-reduce:animate-none" />
          <span className="h-3.5 w-14 animate-pulse rounded bg-panel-2 motion-reduce:animate-none" />
          <span className="h-3.5 flex-1 animate-pulse rounded bg-panel-2/70 motion-reduce:animate-none" />
          <span className="h-3.5 w-16 animate-pulse rounded bg-panel-2 motion-reduce:animate-none" />
        </div>
      ))}
    </div>
  );
}
