import * as PopoverPrimitive from '@radix-ui/react-popover';
import { Braces, Sparkles } from 'lucide-react';
import { createContext, useContext, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Field, IconButton, InfoTip, Input, Popover, PopoverContent, SearchBox, Textarea, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import type { Edge, SchemaPath, Step, Trigger } from './api';
import { ancestorsOf, incidentFields, outputFields, refText } from './model';
import { TypeMark } from './parts';

export interface RefItem {
  path: string;
  type?: string;
  sample?: string;
  live?: boolean;
}

export interface RefGroup {
  key: string;
  label: string;
  mark?: ReactNode;
  live?: boolean;
  items: RefItem[];
}

export interface CachedStepTest {
  status: string;
  output: unknown;
  error?: string;
  schema_paths: SchemaPath[];
  duration_ms: number;
}

/** The references the step being edited may use: what the trigger carried, and its upstream steps' outputs. */
export const RefsContext = createContext<RefGroup[]>([]);

export function useRefGroups(
  trigger: Trigger,
  steps: Step[],
  edges: Edge[],
  stepID: string | null,
  testCache?: Record<string, CachedStepTest>,
): RefGroup[] {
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
      const cached = testCache?.[id];
      const liveItems: RefItem[] = (cached?.schema_paths ?? []).map(sp => ({
        path: sp.path,
        type: sp.type,
        sample: sp.sample,
        live: true,
      }));
      const seen = new Set(liveItems.map(item => item.path));
      const fallbackPaths = [
        ...outputFields[step.type].map(field => `steps.${id}.output.${field}`),
        `steps.${id}.status`,
        `steps.${id}.error`,
      ];
      const fallbackItems: RefItem[] = fallbackPaths
        .filter(path => !seen.has(path))
        .map(path => ({ path }));
      return [{
        key: id,
        label: step.name || id,
        mark: <TypeMark type={step.type} size="sm" />,
        live: liveItems.length > 0,
        items: [...liveItems, ...fallbackItems],
      }];
    });
    return [
      {
        key: 'trigger',
        label: t('refs.trigger'),
        mark: <TypeMark type="trigger" trigger={trigger.type} size="sm" />,
        items: triggerPaths.map(path => ({ path })),
      },
      ...upstream,
      {
        key: 'run',
        label: t('refs.run'),
        items: ['run.id', 'workflow.id', 'workflow.name'].map(path => ({ path })),
      },
    ];
  }, [t, trigger, steps, edges, stepID, testCache]);
}

/** The list of references, filterable; shows cached live schema paths (type + sample preview) when available. */
function RefList({ onPick }: { onPick: (path: string) => void }) {
  const { t } = useTranslation('workflows');
  const groups = useContext(RefsContext);
  const [query, setQuery] = useState('');
  const text = query.trim().toLowerCase();
  const shown = groups
    .map(group => ({
      ...group,
      items: group.items.filter(item =>
        !text ||
        item.path.toLowerCase().includes(text) ||
        group.label.toLowerCase().includes(text) ||
        (item.sample && item.sample.toLowerCase().includes(text)),
      ),
    }))
    .filter(group => group.items.length > 0);
  return (
    <div className="flex max-h-[min(420px,var(--radix-popover-content-available-height))] flex-col">
      <div className="shrink-0 border-b border-line p-2">
        <SearchBox value={query} onChange={setQuery} label={t('refs.search')} placeholder={t('refs.search')} className="w-full" />
      </div>
      <div className="min-h-0 overflow-y-auto overscroll-contain p-1">
        {shown.length === 0 && <p className="m-0 px-2.5 py-2 text-[13px] text-muted">{t('refs.none')}</p>}
        {shown.map(group => (
          <div key={group.key} className="pb-1">
            <p className="m-0 flex items-center gap-1.5 truncate px-2 pb-1 pt-2 text-xs text-dim">
              {group.mark}
              <span className="min-w-0 truncate">{group.label}</span>
              {group.live && (
                <span className="ml-auto inline-flex shrink-0 items-center gap-0.5 rounded bg-accent-soft px-1.5 py-px text-[10px] font-medium text-accent-text">
                  <Sparkles size={10} aria-hidden />
                  {t('refs.liveSchema')}
                </span>
              )}
            </p>
            {group.items.map(item => {
              const tail = group.key === 'trigger' || group.key === 'run' ? item.path : item.path.replace(`steps.${group.key}.`, '');
              return (
                <button
                  key={item.path}
                  type="button"
                  onClick={() => onPick(item.path)}
                  className="ui-item motion-fast flex min-h-7 w-full flex-col justify-center gap-0.5 rounded-md px-2.5 py-1 text-left transition-colors hover:bg-panel-2 focus-visible:bg-panel-2"
                >
                  <span className="flex w-full items-center justify-between gap-2">
                    <span className="min-w-0 truncate font-mono text-xs text-code-fg">{tail}</span>
                    {item.type && (
                      <span className="shrink-0 rounded bg-panel-2 px-1 py-px font-mono text-[10px] text-dim">
                        {item.type}
                      </span>
                    )}
                  </span>
                  {item.sample && (
                    <span className="block w-full truncate font-mono text-[11px] text-muted">
                      {item.sample}
                    </span>
                  )}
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
export function RefInput({ value, onChange, control, multiline, rows = 3, mono, placeholder, disabled }: {
  value: string;
  onChange: (value: string) => void;
  control?: Control;
  multiline?: boolean;
  rows?: number;
  mono?: boolean;
  placeholder?: string;
  disabled?: boolean;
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
              <IconButton
                tooltip={false} label={t('refs.insert')}
                className="absolute right-1 top-1 !size-6 text-dim hover:text-accent-fg data-[state=open]:bg-accent-soft data-[state=open]:text-accent-text"
              >
                <Braces size={14} aria-hidden />
              </IconButton>
            </PopoverPrimitive.Trigger>
          </Tooltip>
          <PopoverContent
            align="end" className="w-[340px] p-0"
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
export function Section({ title, children }: { title: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-3">
      <h3 className="m-0 text-xs font-semibold text-muted">{title}</h3>
      {children}
    </section>
  );
}
