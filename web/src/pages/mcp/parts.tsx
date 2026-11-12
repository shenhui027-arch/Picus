import { Check, Copy, Search } from 'lucide-react';
import { useEffect, useRef, useState, type ButtonHTMLAttributes, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Input, Tooltip } from '../../ui';
import type { McpServer } from './api';
import { statusOf } from './server';

/** A square button that is only an icon; its name is both the accessible name and the hover hint. */
export function IconButton({ label, children, className = '', ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) {
  return (
    <Tooltip content={label}>
      <button
        type="button" aria-label={label} {...props}
        className={`motion-fast relative inline-flex size-8 shrink-0 items-center justify-center rounded-lg text-muted transition-[background-color,color,scale] hover:bg-panel-2 hover:text-fg active:scale-95 disabled:pointer-events-none disabled:opacity-50 ${className}`}
      >
        {children}
      </button>
    </Tooltip>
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
      className={`motion-base grid transition-[grid-template-rows,opacity] ${open ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0'}`}
    >
      <div className="min-h-0 overflow-hidden">{opened && children}</div>
    </div>
  );
}

/** Copies text to the clipboard; where that is blocked (plain http, no permission) it says so instead of pretending. */
export function CopyButton({ text, label, variant = 'secondary', showText = true }: { text: string; label: string; variant?: 'secondary' | 'primary'; showText?: boolean }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'copy' });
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
  if (!showText) return <IconButton label={state === 'failed' ? t('failed') : label} onClick={() => void copy()}>{icon}</IconButton>;
  return (
    <Button size="sm" variant={variant} aria-label={label} onClick={() => void copy()}>
      {icon}
      <span>{state === 'done' ? t('done') : state === 'failed' ? t('failed') : t('action')}</span>
    </Button>
  );
}

/** Asks before something that cannot be undone, saying what will happen. */
export function Confirm({ open, title, text, confirmLabel, cancelLabel, danger, pending, error, onConfirm, onClose }: {
  open: boolean; title: string; text: string; confirmLabel: string; cancelLabel: string; danger?: boolean; pending?: boolean; error?: string;
  onConfirm: () => void; onClose: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent title={title} description={text}>
        {error && <p role="alert" className="text-[13px] text-bad">{error}</p>}
        <DialogFooter>
          <Button onClick={onClose}>{cancelLabel}</Button>
          <Button variant={danger ? 'danger' : 'primary'} disabled={pending} onClick={onConfirm}>{confirmLabel}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Placeholder rows while a list loads. */
export function SkeletonRows({ rows = 3, className = '' }: { rows?: number; className?: string }) {
  return (
    <div aria-hidden className={`flex flex-col ${className}`}>
      {Array.from({ length: rows }, (_, index) => (
        <div key={index} className="flex items-center gap-4 border-t border-panel-2 px-4 py-4 first:border-t-0">
          <span className="ui-skeleton h-3.5 w-40 rounded" />
          <span className="ui-skeleton h-3.5 w-14 rounded" />
          <span className="ui-skeleton h-3.5 flex-1 rounded" />
          <span className="ui-skeleton h-3.5 w-16 rounded" />
        </div>
      ))}
    </div>
  );
}

/** A search field: a magnifier and a text box. */
export function SearchBox({ value, onChange, label, placeholder, className = '' }: { value: string; onChange: (value: string) => void; label: string; placeholder: string; className?: string }) {
  return (
    <div className={`relative ${className}`}>
      <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
      <Input type="search" aria-label={label} value={value} onChange={event => onChange(event.target.value)} placeholder={placeholder} className="pl-8" />
    </div>
  );
}

/** How many of a service's tools write; the exact meaning is on hover. */
export function WriteCount({ count }: { count: number }) {
  const { t } = useTranslation('mcp');
  return (
    <Tooltip content={t('writeCountLabel', { count })}>
      <span className="inline-flex"><Badge tone="warn">{t('writeCount', { count })}</Badge></span>
    </Tooltip>
  );
}

/** The connection status of a service; a failed one shows its last error on hover. */
export function ServerStatus({ server }: { server: McpServer }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'status' });
  const status = statusOf(server);
  const badge = <Badge tone={status.tone}>{t(status.key)}</Badge>;
  if (server.status !== 'failed' || !server.last_error) return badge;
  return <Tooltip content={server.last_error}><span className="inline-flex">{badge}</span></Tooltip>;
}
