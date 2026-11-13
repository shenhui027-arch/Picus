import * as PopoverPrimitive from '@radix-ui/react-popover';
import { Braces, Search } from 'lucide-react';
import { createContext, useContext, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Field, InfoTip, Input, Popover, PopoverContent, Textarea, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import type { Edge, Step, Trigger } from './api';
import { ancestorsOf, incidentFields, outputFields, refText } from './model';
import { TypeMark } from './parts';

export interface RefGroup {
  key: string;
  label: string;
  mark?: ReactNode;
  paths: string[];
}

/** The references the step being edited may use: what the trigger carried, and its upstream steps' outputs. */
export const RefsContext = createContext<RefGroup[]>([]);

export function useRefGroups(trigger: Trigger, steps: Step[], edges: Edge[], stepID: string | null): RefGroup[] {
  const { t } = useTranslation('workflows');
  return useMemo(() => {
    if (stepID === null) return [];
    const triggerPaths = ['trigger.type', 'trigger.by'];
    if (trigger.type === 'manual') triggerPaths.push(...(trigger.inputs ?? []).map(name => `trigger.inputs.${name}`));
    if (trigger.type === 'incident') triggerPaths.push('trigger.event', ...incidentFields.map(field => `trigger.incident.${field}`), 'trigger.incident.labels');
    // A manual run may carry an incident too.
    if (trigger.type === 'manual') triggerPaths.push(...incidentFields.map(field => `trigger.incident.${field}`));
    const byID = new Map(steps.map(step => [step.id, step]));
    const upstream = ancestorsOf(edges, stepID).flatMap(id => {
      const step = byID.get(id);
      if (!step) return [];
      return [{
        key: id,
        label: step.name || id,
        mark: <TypeMark type={step.type} size="sm" />,
        paths: [...outputFields[step.type].map(field => `steps.${id}.output.${field}`), `steps.${id}.status`],
      }];
    });
    return [
      { key: 'trigger', label: t('refs.trigger'), mark: <TypeMark type="trigger" trigger={trigger.type} size="sm" />, paths: triggerPaths },
      ...upstream,
      { key: 'run', label: t('refs.run'), paths: ['run.id', 'workflow.id', 'workflow.name'] },
    ];
  }, [t, trigger, steps, edges, stepID]);
}

/** The list of references, filterable; a click hands the path back. */
function RefList({ onPick }: { onPick: (path: string) => void }) {
  const { t } = useTranslation('workflows');
  const groups = useContext(RefsContext);
  const [query, setQuery] = useState('');
  const text = query.trim().toLowerCase();
  const shown = groups
    .map(group => ({ ...group, paths: group.paths.filter(path => !text || path.toLowerCase().includes(text) || group.label.toLowerCase().includes(text)) }))
    .filter(group => group.paths.length > 0);
  return (
    <div className="flex max-h-[min(380px,var(--radix-popover-content-available-height))] flex-col">
      <label className="flex h-9 shrink-0 items-center gap-2 border-b border-line px-3">
        <Search size={13} aria-hidden className="text-dim" />
        <span className="sr-only">{t('refs.search')}</span>
        <input
          autoFocus data-quiet-focus value={query} onChange={event => setQuery(event.target.value)} placeholder={t('refs.search')}
          className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim focus-visible:outline-none"
        />
      </label>
      <div className="min-h-0 overflow-y-auto overscroll-contain p-1">
        {shown.length === 0 && <p className="m-0 px-2.5 py-2 text-[13px] text-muted">{t('refs.none')}</p>}
        {shown.map(group => (
          <div key={group.key} className="pb-1">
            <p className="m-0 flex items-center gap-1.5 truncate px-2 pb-1 pt-2 text-xs text-dim">{group.mark}{group.label}</p>
            {group.paths.map(path => {
              const tail = group.key === 'trigger' || group.key === 'run' ? path : path.replace(`steps.${group.key}.`, '');
              return (
                <button
                  key={path} type="button" onClick={() => onPick(path)}
                  className="ui-item motion-fast flex h-7 w-full items-center rounded-md px-2.5 text-left font-mono text-xs text-code-fg transition-colors hover:bg-panel-2 focus-visible:bg-panel-2"
                >
                  <span className="truncate">{tail}</span>
                </button>
              );
            })}
          </div>
        ))}
      </div>
    </div>
  );
}

export type Control = { id: string; 'aria-describedby'?: string; 'aria-invalid'?: true };

/**
 * A text field that may hold references: a brace button opens the list of what the step can read,
 * and a pick goes in where the caret was.
 */
export function RefInput({ value, onChange, control, multiline, rows = 3, mono, placeholder, disabled, autoFocus }: {
  value: string;
  onChange: (value: string) => void;
  control?: Control;
  multiline?: boolean;
  rows?: number;
  mono?: boolean;
  placeholder?: string;
  disabled?: boolean;
  autoFocus?: boolean;
}) {
  const { t } = useTranslation('workflows');
  const field = useRef<HTMLInputElement & HTMLTextAreaElement>(null);
  const caret = useRef<[number, number] | null>(null);
  const [open, setOpen] = useState(false);
  const remember = () => {
    const element = field.current;
    if (element) caret.current = [element.selectionStart ?? value.length, element.selectionEnd ?? value.length];
  };
  const pending = useRef<number | null>(null);
  const pick = (path: string) => {
    const token = refText(path);
    const [start, end] = caret.current ?? [value.length, value.length];
    const from = Math.min(start, value.length);
    const to = Math.min(Math.max(end, from), value.length);
    onChange(value.slice(0, from) + token + value.slice(to));
    pending.current = from + token.length;
    caret.current = [pending.current, pending.current];
    setOpen(false);
  };
  const common = {
    ...control,
    ref: field,
    value,
    disabled,
    autoFocus,
    placeholder,
    spellCheck: false,
    onChange: (event: { target: { value: string } }) => onChange(event.target.value),
    onSelect: remember,
    onKeyUp: remember,
    onBlur: remember,
  };
  return (
    <div className="group/ref relative">
      {multiline
        ? <Textarea {...common} rows={rows} className={cx('pr-9', mono && 'font-mono text-xs leading-5')} />
        : <Input {...common} className={cx('pr-9', mono && 'font-mono text-xs')} />}
      {!disabled && (
        <Popover open={open} onOpenChange={setOpen}>
          <Tooltip content={t('refs.insert')}>
            <PopoverPrimitive.Trigger asChild>
              <button
                type="button" aria-label={t('refs.insert')}
                className="motion-fast absolute right-1 top-1 grid size-6 place-items-center rounded-md text-dim transition-[background-color,color,opacity] hover:bg-panel-2 hover:text-accent-fg data-[state=open]:bg-accent-soft data-[state=open]:text-accent-text"
              >
                <Braces size={14} aria-hidden />
              </button>
            </PopoverPrimitive.Trigger>
          </Tooltip>
          <PopoverContent
            align="end" className="w-[300px] p-0"
            onCloseAutoFocus={event => {
              if (pending.current === null) return;
              event.preventDefault();
              const at = pending.current;
              pending.current = null;
              const element = field.current;
              if (!element) return;
              element.focus();
              element.setSelectionRange(at, at);
            }}
          >
            <RefList onPick={pick} />
          </PopoverContent>
        </Popover>
      )}
    </div>
  );
}

/** A form row: label (with an optional tip and "optional" mark) over the control, the error under it. */
export function Row({ label, tip, optional, error, children }: { label: ReactNode; tip?: string; optional?: boolean; error?: string; children: (control: Control) => ReactNode }) {
  const { t } = useTranslation('workflows');
  return (
    <Field
      label={
        <span className="inline-flex items-center gap-0.5">
          {label}
          {optional && <span className="ml-1 font-normal text-dim">{t('form.optional')}</span>}
          {tip && <span className="-my-1"><InfoTip>{tip}</InfoTip></span>}
        </span>
      }
      error={error}
    >
      {children}
    </Field>
  );
}

/** A small heading inside the side panel. */
export function Section({ title, aside, children }: { title: ReactNode; aside?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-3">
      <div className="flex items-center gap-2">
        <h3 className="m-0 flex-1 text-xs font-semibold text-muted">{title}</h3>
        {aside}
      </div>
      {children}
    </section>
  );
}
