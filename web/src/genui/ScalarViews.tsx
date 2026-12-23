import { drawRecord } from './drawing';
import { Info } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercentLiteral } from '../lib/format';
import { Tooltip } from '../ui/Tooltip';
import { figureTarget, useFigureRows } from './figureTarget';
import { statReading } from './format';
import { useLinkedRows } from './linked';
import { useFigureSelection } from './useFigureSelection';

type Tone = 'good' | 'warn' | 'bad' | 'neutral';
const toneDot: Record<Tone, string> = { good: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', neutral: 'bg-line-strong' };

const display = (value: unknown): string => {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value).trim();
};

// The figure itself stays in the text color; its tone is a dot by the label, so a row of figures reads calmly.
export function StatView(props: {
  componentId: string; label: string; value: unknown; unit?: string; hint?: string; tone?: Tone; source?: ReactNode;
}) {
  const choice = useFigureSelection(props.componentId, props.label);
  const hint = props.hint?.trim();
  const { reading, suffix } = statReading(display(props.value), props.unit);
  const tile = (
    <div data-tile tabIndex={hint ? 0 : undefined} {...figureTarget(choice)}
      className="flex min-w-[min(7.5rem,100%)] flex-none flex-col gap-1 picus-a2ui-card px-3 py-2.5 focus-visible:-outline-offset-2">
      <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted">
        {props.tone && props.tone !== 'neutral' && <span className={`size-1.5 shrink-0 rounded-full ${toneDot[props.tone]}`} aria-hidden />}
        <span className="min-w-0 [overflow-wrap:anywhere]">{props.label}</span>
        {hint && <Info size={13} aria-hidden className="ml-auto shrink-0 text-dim" />}
      </span>
      <span data-draw-value className="text-[22px] font-semibold leading-7 tracking-tight tabular-nums text-fg [overflow-wrap:anywhere]">
        {reading}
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
    <dl {...target.frame} className="m-0 grid grid-cols-[fit-content(65%)_minmax(0,1fr)] gap-x-4 divide-y divide-line picus-a2ui-card px-3 text-[13px] leading-5 [overflow-wrap:anywhere]">
      {props.items.map((item, index) => (
        <div key={index} {...drawRecord(index)} {...target.row(index)} data-linked={linked.has(index) || undefined}
          className="data-linked:bg-accent-soft/60 data-linked:outline-1 data-linked:-outline-offset-1 data-linked:outline-dashed data-linked:outline-accent-fg/60 col-span-full grid grid-cols-subgrid items-baseline py-2">
          <dt className="text-muted">{item.label}</dt>
          <dd className="m-0 text-fg tabular-nums">{formatPercentLiteral(display(item.value)) || '—'}</dd>
        </div>
      ))}
    </dl>
  );
}
