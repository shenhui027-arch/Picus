import { TriangleAlert } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../ui';
import { formatTokens, fullTokens } from '../../lib/tokens';
import type { Usage } from './types';

export const contextParts = [
  { key: 'system', color: 'var(--color-series-4)' },
  { key: 'tools', color: 'var(--color-series-1)' },
  { key: 'history', color: 'var(--color-series-2)' },
  { key: 'tool_results', color: 'var(--color-series-3)' },
] as const;

export const contextPercent = (ratio: number) => formatNumber(ratio, { style: 'percent', maximumFractionDigits: 1 });

const radius = 7;
const circumference = 2 * Math.PI * radius;

/** Calm while there is room, amber past 70 %, red past 90 %. */
function tone(ratio: number): string {
  if (ratio >= 0.9) return 'text-bad';
  if (ratio >= 0.7) return 'text-warn';
  return 'text-accent-fg';
}

/**
 * How full the model's context is: a small ring beside the send button, and on hover or click the
 * numbers behind it. An unknown window draws a dashed ring rather than a guess.
 */
export function ContextRing({ usage, capacity, replied }: { usage: Usage | undefined; capacity: number; replied: boolean }) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const [pinned, setPinned] = useState(false);
  const timer = useRef(0);
  const used = usage?.context_tokens ?? 0;
  const ratio = capacity > 0 ? Math.min(1, used / capacity) : 0;
  const reported = !!usage && usage.parts !== null;
  const percent = contextPercent(capacity > 0 ? used / capacity : 0);

  function hover(next: boolean) {
    cancelHover();
    if (pinned) return;
    timer.current = window.setTimeout(() => setOpen(next), next ? 180 : 140);
  }
  function cancelHover() {
    clearTimeout(timer.current);
  }
  useEffect(() => () => clearTimeout(timer.current), []);

  const total = contextParts.reduce((sum, part) => sum + (usage?.parts?.[part.key] ?? 0), 0);
  // Against the window when it is known, otherwise as shares of what was used.
  const scale = capacity > 0 ? Math.max(capacity, total) : total;

  return (
    <Popover
      open={open}
      onOpenChange={next => {
        setOpen(next);
        if (!next) setPinned(false);
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={capacity > 0 && used > 0 ? `${t('usage.label')} ${percent}` : t('usage.label')}
          onPointerEnter={() => hover(true)}
          onPointerLeave={() => hover(false)}
          onClick={event => {
            event.preventDefault();
            cancelHover();
            setPinned(!pinned || !open);
            setOpen(!pinned || !open);
          }}
          className={`grid size-8 place-items-center rounded-lg motion-fast transition-colors hover:bg-panel-2 ${capacity > 0 ? tone(ratio) : 'text-dim'}`}
        >
          <svg width="18" height="18" viewBox="0 0 18 18" aria-hidden className="-rotate-90">
            <circle cx="9" cy="9" r={radius} fill="none" strokeWidth="2" className="stroke-line-strong" strokeDasharray={capacity > 0 ? undefined : '2.2 2.2'} />
            {capacity > 0 && used > 0 && (
              <circle
                cx="9"
                cy="9"
                r={radius}
                fill="none"
                strokeWidth="2"
                strokeLinecap="round"
                stroke="currentColor"
                strokeDasharray={circumference}
                strokeDashoffset={circumference * (1 - (used > 0 ? Math.max(ratio, 0.03) : 0))}
                className="motion-slow transition-[stroke-dashoffset,color]"
              />
            )}
          </svg>
        </button>
      </PopoverTrigger>
      <PopoverContent
        side="top"
        align="end"
        sideOffset={8}
        className="flex w-[280px] flex-col gap-3"
        onOpenAutoFocus={event => event.preventDefault()}
        onCloseAutoFocus={event => event.preventDefault()}
        onPointerEnter={() => hover(true)}
        onPointerLeave={() => hover(false)}
      >
        <span className="font-medium text-fg">{t('usage.title')}</span>
        <div className="-mb-1 flex items-baseline gap-2 text-[13px]">
          <span className="text-muted">
            {capacity > 0 && used > 0 ? (
              <>{t('usage.used')} <span className={`tabular-nums font-medium ${tone(ratio)}`}>{percent}</span></>
            ) : t('usage.used')}
          </span>
          <span className="ml-auto tabular-nums text-muted">
            {used > 0 ? <Tooltip content={fullTokens(used)}><span tabIndex={0}>{formatTokens(used)}</span></Tooltip> : '—'}
            <span className="text-dim"> / </span>
            {capacity > 0 ? <Tooltip content={fullTokens(capacity)}><span tabIndex={0}>{formatTokens(capacity)}</span></Tooltip> : <span className="text-dim">{t('usage.unknown')}</span>}
          </span>
        </div>
        {reported && (
          <>
            <div className="flex h-1 overflow-hidden rounded-full bg-panel-2" aria-hidden>
              {contextParts.map(part => {
                const value = usage!.parts![part.key];
                return value > 0 ? <span key={part.key} className="[&+&]:ml-px" style={{ background: part.color, width: `${(value / scale) * 100}%` }} /> : null;
              })}
            </div>
            <ul className="m-0 grid list-none grid-cols-1 gap-1 p-0">
              {contextParts.map(part => (
                <li key={part.key} className="flex items-center gap-2 text-xs leading-[18px]">
                  <span className="size-2 shrink-0 rounded-sm" style={{ background: part.color }} aria-hidden />
                  <span className="text-muted">{t(`usage.parts.${part.key}`)}</span>
                  <Tooltip content={fullTokens(usage!.parts![part.key])}>
                    <span tabIndex={0} className="ml-auto tabular-nums text-fg">{t('usage.approx', { value: formatTokens(usage!.parts![part.key]) })}</span>
                  </Tooltip>
                </li>
              ))}
            </ul>
          </>
        )}
        {(!reported || capacity === 0) && (
          <div className="flex flex-col gap-1 text-xs leading-[18px] text-dim">
            {!reported && <span>{replied ? t('usage.noUsage') : t('usage.notYet')}</span>}
            {capacity === 0 && <span>{t('usage.unknownWindow')}</span>}
          </div>
        )}
        {usage?.truncated_history && (
          <p className="m-0 flex gap-1.5 rounded-md bg-warn-soft px-2 py-1.5 text-xs leading-[18px] text-warn">
            <TriangleAlert size={13} aria-hidden className="mt-0.5 shrink-0" />
            {t('usage.truncated')}
          </p>
        )}
        {usage && (usage.input_tokens > 0 || usage.output_tokens > 0) && (
          <div className="flex items-center gap-3 border-t border-line pt-2.5 text-xs leading-[18px]">
            <span className="text-dim">{t('usage.total')}</span>
            <span className="ml-auto tabular-nums text-muted">
              {t('usage.input')} <Tooltip content={fullTokens(usage.input_tokens)}><span tabIndex={0} className="text-fg">{formatTokens(usage.input_tokens)}</span></Tooltip>
            </span>
            <span className="tabular-nums text-muted">
              {t('usage.output')} <Tooltip content={fullTokens(usage.output_tokens)}><span tabIndex={0} className="text-fg">{formatTokens(usage.output_tokens)}</span></Tooltip>
            </span>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
