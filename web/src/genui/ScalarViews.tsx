import { drawRecord } from './drawing';
import { Info } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercentLiteral } from '../lib/format';
import { Tooltip } from '../ui/Tooltip';
import { figureTarget, useFigureRows } from './figureTarget';
import { useA2uiReply } from './context';
import { statReading } from './format';
import { useLinkedRows } from './linked';
import { formatCountedReading, parseCountableReading, useCountUp } from './useCountUp';
import { useFigureSelection } from './useFigureSelection';

type Tone = 'good' | 'warn' | 'bad' | 'neutral';
const toneDot: Record<Tone, string> = {
  good: 'bg-ok ring-2 ring-ok/25',
  warn: 'bg-warn ring-2 ring-warn/30',
  bad: 'bg-bad ring-2 ring-bad/30',
  neutral: 'bg-line-strong',
};
const toneAccent: Record<Tone, string> = {
  good: 'bg-ok/75',
  warn: 'bg-warn/80',
  bad: 'bg-bad/80',
  neutral: '',
};

const display = (value: unknown): string => {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value).trim();
};

// The figure itself stays in the text color; its tone is a subtle indicator, so a row of figures reads calmly.
export function StatView(props: {
  componentId: string; label: string; value: unknown; unit?: string; hint?: string; tone?: Tone; source?: ReactNode;
}) {
  const { streamed } = useA2uiReply();
  const choice = useFigureSelection(props.componentId, props.label);
  const hint = props.hint?.trim();
  const { reading, suffix } = statReading(display(props.value), props.unit);
  const parsed = parseCountableReading(reading);
  const animated = useCountUp(parsed?.value, Boolean(streamed && parsed), 280);
  const shownReading = parsed && animated !== undefined && animated !== parsed.value
    ? formatCountedReading(animated, parsed)
    : reading;
  const accented = props.tone && props.tone !== 'neutral';
  const tile = (
    <div data-tile tabIndex={hint ? 0 : undefined} {...figureTarget(choice)}
      className="relative flex min-w-[min(7.5rem,100%)] flex-none flex-col gap-1.5 picus-a2ui-card px-3.5 py-3 focus-visible:-outline-offset-2">
      {accented && (
        <span aria-hidden className={`pointer-events-none absolute inset-x-3.5 top-0 h-[2px] rounded-b-full ${toneAccent[props.tone!]}`} />
      )}
      <span className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-muted">
        {accented && <span className={`size-1.5 shrink-0 rounded-full ${toneDot[props.tone!]}`} aria-hidden />}
        <span className="min-w-0 [overflow-wrap:anywhere]">{props.label}</span>
        {hint && <Info size={13} aria-hidden className="ml-auto shrink-0 text-dim" />}
      </span>
      <span data-draw-value className="picus-a2ui-figure text-[24px] font-semibold leading-7 tracking-tight tabular-nums text-fg [overflow-wrap:anywhere]">
        {shownReading}
        {suffix && <span className="ml-1 text-[13px] font-normal tracking-normal text-muted">{suffix}</span>}
      </span>
      {props.source}
    </div>
  );
  return hint ? (
    <Tooltip content={<span className="whitespace-pre-wrap [overflow-wrap:anywhere]">{hint}</span>}>{tile}</Tooltip>
  ) : tile;
}

export function KeyValueView(props: {
  componentId: string; items: { label: string; value: unknown }[]; linkedRows?: ReadonlySet<number>;
}) {
  const { t } = useTranslation('assistant');
  const target = useFigureRows(props.componentId, t('a2ui.figure.keyValue'), 'items', props.items.map((_, i) => i));
  const local = useLinkedRows(props.componentId);
  const linked = props.linkedRows ?? local;
  return (
    <dl {...target.frame} className="m-0 grid grid-cols-[fit-content(65%)_minmax(0,1fr)] gap-x-4 divide-y divide-line picus-a2ui-card px-4 py-0.5 text-[13px] leading-5 [overflow-wrap:anywhere]">
      {props.items.map((item, index) => (
        <div key={index} {...drawRecord(index)} {...target.row(index)} data-linked={linked.has(index) || undefined}
          className="data-linked:bg-accent-soft/60 data-linked:outline-1 data-linked:-outline-offset-1 data-linked:outline-dashed data-linked:outline-accent-fg/60 col-span-full grid grid-cols-subgrid items-baseline rounded-md py-2.5 transition-colors duration-[var(--motion-state,150ms)] hover:bg-panel-2/40">
          <dt className="text-muted">{item.label}</dt>
          <dd className="m-0 font-medium text-fg tabular-nums">{formatPercentLiteral(display(item.value)) || '—'}</dd>
        </div>
      ))}
    </dl>
  );
}
