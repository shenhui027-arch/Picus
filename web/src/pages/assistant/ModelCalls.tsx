import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { fullTokens, formatTokens } from '../../lib/tokens';
import { Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../ui';
import type { Step, StepUsage } from './types';

/** The stop reasons this console words; any other is shown as the server named it. */
const knownStops = new Set(['end', 'tool_use', 'max_tokens', 'content_filter']);

const usageColumns = ['input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_write_tokens', 'thinking_tokens', 'tool_calls'] as const satisfies readonly (keyof StepUsage)[];

/** A header cell: it stays at the top while a long list of calls scrolls under it. */
const head = 'sticky top-0 bg-panel px-2 pt-2 pb-0.5 font-medium shadow-[inset_0_-1px_0_var(--color-line)]';

/** A count as the row shows it: abbreviated, the exact number on hover; one not reported is unknown, never 0. */
function Count({ value }: { value: number | null }) {
  const { t } = useTranslation('assistant');
  if (value === null) return <td className="px-2 py-1 text-right text-dim">{t('calls.unknown')}</td>;
  return (
    <td className="px-2 py-1 text-right">
      <Tooltip content={fullTokens(value)}>
        <span tabIndex={0}>{formatTokens(value)}</span>
      </Tooltip>
    </td>
  );
}

/**
 * The model calls of a reply or a run, opened from a small count: who called, why each call
 * stopped and what it cost. Nothing when no step is a model call; `separated` puts a dot before it,
 * for a line of facts it joins.
 */
export function ModelCalls({ steps, separated = false }: { steps: Step[]; separated?: boolean }) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const calls = steps.filter(step => step.kind === 'model' && step.status !== 'running' && step.usage);
  if (calls.length === 0) return null;
  const columns = usageColumns.filter(column => column !== 'tool_calls' || calls.some(call => call.usage?.tool_calls != null));
  const stop = (reason: string | null) => (reason === null ? null : knownStops.has(reason) ? t(`calls.stops.${reason}`) : reason);
  return (
    <>
      {separated && <span aria-hidden>·</span>}
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <button
            type="button"
            className={`rounded-md px-1.5 tabular-nums motion-fast transition-colors hover:bg-panel-2 hover:text-muted ${open ? 'bg-panel-2 text-muted' : ''}`}
          >
            {t('calls.count', { count: calls.length })}
          </button>
        </PopoverTrigger>
        <PopoverContent
          side="top"
          sideOffset={8}
          className="max-h-(--radix-popover-content-available-height) w-max! max-w-[calc(100vw-32px)] overflow-auto px-1 pt-0 pb-1.5"
          onCloseAutoFocus={event => event.preventDefault()}
        >
          <table aria-label={t('calls.title')} className="border-collapse text-xs leading-5 tabular-nums">
            <thead>
              <tr className="text-dim">
                <th className={`${head} text-left`}>
                  <span className="sr-only">{t('calls.who')}</span>
                </th>
                <th className={`${head} text-left`}>{t('calls.stop')}</th>
                {columns.map(column => (
                  <th key={column} className={`${head} text-right`}>
                    {t(`calls.columns.${column}`)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {calls.map(call => {
                const usage = call.usage!;
                const reason = stop(usage.stop_reason);
                const plain = usage.stop_reason === 'end' || usage.stop_reason === 'tool_use';
                return (
                  <tr key={call.id} className="border-t border-line text-fg first:border-t-0">
                    <td className="whitespace-nowrap px-2 py-1 text-muted">{call.parent_step_id === null ? t('calls.coordinator') : call.name}</td>
                    <td className={`whitespace-nowrap px-2 py-1 ${reason === null ? 'text-dim' : plain ? '' : 'text-warn'}`}>
                      <Tooltip content={usage.stop_reason_raw ?? undefined} disabled={!usage.stop_reason_raw}>
                        <span tabIndex={usage.stop_reason_raw ? 0 : undefined}>
                          {reason ?? t('calls.unknown')}
                          {usage.stop_reason_raw && <span className="ml-1.5 font-mono text-[10px] text-dim">{usage.stop_reason_raw}</span>}
                        </span>
                      </Tooltip>
                    </td>
                    {columns.map(column => (
                      <Count key={column} value={usage[column] ?? null} />
                    ))}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </PopoverContent>
      </Popover>
    </>
  );
}
