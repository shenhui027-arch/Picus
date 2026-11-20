import { Lock, Plus, X } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { IconButton, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { portUses, type PortUse } from './api';
import { useWords } from './words';

/** A titled block of a rule editor. */
export function Section({ title, action, children, error, className }: { title: ReactNode; action?: ReactNode; children: ReactNode; error?: string; className?: string }) {
  return (
    <section className={cx('flex flex-col gap-3 border-t border-panel-2 pt-4', className)}>
      <div className="flex min-h-7 items-center gap-2">
        <h3 className="m-0 flex-1 text-[13px] font-semibold text-fg">{title}</h3>
        {action}
      </div>
      {children}
      {error && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{error}</p>}
    </section>
  );
}

/** A label on the left and its control on the right; stacked on a narrow screen. */
export function Row({ label, children, htmlFor }: { label: ReactNode; children: ReactNode; htmlFor?: string }) {
  return (
    <div className="grid gap-1.5 sm:grid-cols-[140px_minmax(0,1fr)] sm:items-start sm:gap-3">
      <label htmlFor={htmlFor} className="text-[13px] leading-8 text-muted">{label}</label>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

const none = 'none';

/** What a port serves: the uses the catalog knows, plus the one it already has. */
export function UseSelect({ value, onChange, disabled, label }: { value: string; onChange: (use: string) => void; disabled?: boolean; label: string }) {
  const w = useWords();
  const options = [...new Set([...portUses, ...(value ? [value] : [])])];
  return (
    <Select value={value || none} onValueChange={v => onChange(v === none ? '' : v)} disabled={disabled}>
      <span className="w-[150px] shrink-0"><SelectTrigger aria-label={label}><SelectValue /></SelectTrigger></span>
      <SelectContent>
        <SelectItem value={none}>{w.portUse('')}</SelectItem>
        {options.map(use => <SelectItem key={use} value={use}>{w.portUse(use)}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}

/**
 * Port numbers with what each serves. Ports from below are locked (their use too: the server keeps
 * the lower definition); the console's own can change use or go away.
 */
export function PortsEditor({ ports, locked, onChange, hit, disabled, lockNote }: {
  ports: PortUse[];
  locked: (port: number) => boolean;
  onChange: (ports: PortUse[]) => void;
  hit?: (port: number) => boolean;
  disabled?: boolean;
  lockNote?: string;
}) {
  const { t } = useTranslation('topoRules');
  const [port, setPort] = useState('');
  const [use, setUse] = useState('');
  const [refused, setRefused] = useState(false);
  const add = () => {
    const n = Number(port);
    if (!/^\d{1,5}$/.test(port) || n < 1 || n > 65535 || ports.some(p => p.port === n)) { setRefused(true); return; }
    onChange([...ports, { port: n, use }]);
    setPort(''); setUse(''); setRefused(false);
  };
  return (
    <div className="flex flex-col gap-1.5">
      {ports.length > 0 && (
        <ul className="m-0 flex list-none flex-col gap-1 p-0">
          {ports.map(p => {
            const isLocked = locked(p.port);
            return (
              <li key={p.port} className={cx('ui-reveal flex items-center gap-2 rounded-lg px-1.5 py-0.5 motion-fast transition-colors', hit?.(p.port) && 'bg-accent-soft shadow-[inset_0_0_0_1px_var(--color-accent)]')}>
                <span className="w-14 shrink-0 font-mono text-[13px] tabular-nums">{p.port}</span>
                <UseSelect value={p.use} label={t('ports.useOf', { port: p.port })} disabled={disabled || isLocked} onChange={next => onChange(ports.map(x => (x.port === p.port ? { ...x, use: next } : x)))} />
                {isLocked
                  ? <Tooltip content={lockNote ?? t('locked')}><span tabIndex={0} className="grid size-7 place-items-center rounded text-dim"><Lock size={12} aria-label={t('locked')} /></span></Tooltip>
                  : !disabled && <IconButton label={t('ports.remove', { port: p.port })} onClick={() => onChange(ports.filter(x => x.port !== p.port))}><X size={14} aria-hidden /></IconButton>}
              </li>
            );
          })}
        </ul>
      )}
      {!disabled && (
        <div className="flex items-center gap-2 px-1.5">
          <span className="w-14 shrink-0">
            <Input aria-label={t('ports.new')} aria-invalid={refused || undefined} inputMode="numeric" value={port} placeholder={t('ports.placeholder')}
              onChange={e => { setPort(e.target.value.replace(/\D/g, '')); setRefused(false); }} onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); add(); } }}
              className="font-mono tabular-nums" />
          </span>
          <UseSelect value={use} onChange={setUse} label={t('ports.newUse')} />
          <IconButton label={t('ports.add')} onClick={add} disabled={!port}><Plus size={14} aria-hidden /></IconButton>
        </div>
      )}
    </div>
  );
}
