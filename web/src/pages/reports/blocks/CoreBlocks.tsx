import {
  AlertTriangle,
  ArrowDownRight,
  ArrowRight,
  ArrowUpRight,
  CheckCircle2,
  ExternalLink,
  HelpCircle,
  Info,
  Minus,
  ShieldAlert,
  Terminal,
  XCircle,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import {
  Badge,
  buttonClass,
  Table,
  TBody,
  Td,
  Th,
  THead,
  Tooltip,
  Tr,
  type Tone,
} from '../../../ui';
import { cx } from '../../../ui/cx';
import { CopyButton } from '../../mcp/parts';
import { computeColumnPercentDigits, evidenceRowCount, formatMetricValue, formatRelativePercent, formatSignedDelta, splitMetricValue } from '../format';
import { useEvidenceFinding, useEvidenceToolLabel, usePageLabels } from '../labels';
import { formatAbsDateTime } from '../reportDoc';
import { BlockFold, InterpolatedText, RefChips, SafeMarkdown, usePageRenderContext } from './RichText';
import type {
  ActionListBlockData,
  CalloutBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  EvidenceBlockData,
  EvidenceRowData,
  Interpolation,
  KvBlockData,
  ResolvedBlock,
  ResolvedField,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
} from '../types';

function fieldDisplay(field: ResolvedField | undefined, missingLabel: string) {
  if (!field || field.state === 'missing' || field.value === null || field.value === undefined) {
    return { text: missingLabel, missing: true };
  }
  return { text: formatMetricValue(field.value, field.unit, missingLabel), missing: false };
}

/** Returns true when a stats block represents a single-series rollup (latest, peak, average, delta). */
export function isSeriesRollupItems(items?: ResolvedField[]): boolean {
  if (!items || items.length < 2) return false;
  const hasLast = items.some(i => i.pick === 'series.last');
  const hasRollup = items.some(i => i.pick === 'series.max' || i.pick === 'series.avg' || i.pick === 'series.delta');
  return hasLast && hasRollup;
}

function deltaToneClass(value: number, polarity?: string): string {
  if (value === 0) return 'text-muted';
  if (polarity === 'lower_better') return value > 0 ? 'text-bad' : 'text-ok';
  if (polarity === 'higher_better') return value > 0 ? 'text-ok' : 'text-bad';
  return 'text-info';
}

function DeltaReadout({
  value,
  unit,
  polarity,
  compact = false,
}: {
  value: number;
  unit?: string;
  polarity?: string;
  compact?: boolean;
}) {
  const Arrow = value === 0 ? Minus : value > 0 ? ArrowUpRight : ArrowDownRight;
  const tone = deltaToneClass(value, polarity);
  return (
    <span
      className={cx(
        'inline-flex items-center gap-0.5 font-mono font-semibold tabular-nums',
        compact ? 'text-[11.5px]' : 'text-xs',
        tone,
      )}
    >
      <Arrow size={compact ? 12 : 13} aria-hidden />
      <span>{formatSignedDelta(value, unit)}</span>
    </span>
  );
}

/** Hero KPI card merging a single series' latest value, change delta, and peak/avg rollups. */
export function SeriesMetricCard({
  title,
  items,
  refs,
  accentColor,
  compact = false,
}: {
  title: string;
  items: ResolvedField[];
  refs?: string[];
  accentColor?: string;
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const last = items.find(i => i.pick === 'series.last') ?? items[0];
  const delta = items.find(i => i.pick === 'series.delta');
  const secondary = items.filter(i => i !== last && i !== delta);
  const lastMissing = !last || last.state === 'missing' || last.value === null || last.value === undefined;
  const split = splitMetricValue(last?.value, last?.unit, '—');
  const deltaVal = delta && delta.state !== 'missing' && typeof delta.value === 'number' ? delta.value : null;

  return (
    <article
      className={cx(
        'flex h-full min-w-0 flex-col justify-between gap-2.5 rounded-[10px] border border-line bg-panel',
        compact ? 'px-3.5 py-3' : 'px-4 py-3.5',
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="flex min-w-0 items-center gap-2">
          {accentColor && (
            <span aria-hidden className="size-2 shrink-0 rounded-full" style={{ backgroundColor: accentColor }} />
          )}
          <span className="truncate text-xs font-medium text-muted" title={title}>
            {title}
          </span>
        </span>
        <RefChips refs={refs} maxVisible={1} className="shrink-0" />
      </div>

      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <div className={cx('flex min-w-0 items-baseline', split.unit === '%' ? 'gap-0' : 'gap-1')}>
          <span
            className={cx(
              'truncate font-mono font-semibold tracking-tight tabular-nums leading-none',
              compact ? 'text-[21px]' : 'text-[24px]',
              lastMissing ? 'text-dim' : 'text-fg',
            )}
          >
            {split.num}
          </span>
          {!lastMissing && split.unit && (
            <span className="shrink-0 font-mono text-xs font-medium text-muted">{split.unit}</span>
          )}
        </div>

        {deltaVal !== null && (
          <span className="inline-flex items-center gap-1 rounded-md border border-panel-2 bg-bg/60 px-1.5 py-0.5">
            <DeltaReadout value={deltaVal} unit={delta?.unit} polarity={delta?.polarity ?? last?.polarity} compact />
          </span>
        )}
      </div>

      {secondary.length > 0 && (
        <div className="mt-auto flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-panel-2/70 pt-2 text-[11.5px]">
          {secondary.map((item, idx) => {
            const label = resolveLabel(item.label_key, item.label, item.label_params) || item.pick;
            const val = fieldDisplay(item, t('blocks.missingShort'));
            return (
              <span key={`${item.pick}-${idx}`} className="inline-flex items-baseline gap-1.5">
                <span className="text-dim">{label}</span>
                <span className={cx('font-mono font-medium tabular-nums', val.missing ? 'text-dim' : 'text-muted')}>
                  {val.text}
                </span>
              </span>
            );
          })}
        </div>
      )}
    </article>
  );
}

/** 1–4 KPI stat cells with prominent monospace numbers, separated units, and missing-data indicators. */
export function StatsBlock({
  data,
  compact = false,
  variant = 'panel',
  canClickItem,
  onItemClick,
}: {
  data: StatsBlockData;
  compact?: boolean;
  variant?: 'panel' | 'strip';
  canClickItem?: (item: ResolvedField) => boolean;
  onItemClick?: (item: ResolvedField) => void;
}) {
  const { t } = useTranslation('reports');
  const { staticMode, timezone, exportMeta } = usePageRenderContext();
  const { resolveLabel } = usePageLabels(exportMeta?.timezone ?? timezone);
  const items = data.items ?? [];
  if (items.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const colsClass =
    items.length === 1
      ? 'grid-cols-1'
      : items.length === 2
        ? 'grid-cols-2'
        : items.length === 3
          ? 'grid-cols-2 @[420px]:grid-cols-3'
          : 'grid-cols-2 @[520px]:grid-cols-4';

  const isStrip = variant === 'strip';

  return (
    <div className="@container">
      <div className={cx('grid gap-2.5', colsClass)}>
        {items.map((item, idx) => {
          const { text, missing } = fieldDisplay(item, '—');
          const split = splitMetricValue(item.value, item.unit, '—');
          const isDelta = item.pick === 'series.delta' && !missing && typeof item.value === 'number';
          const isWarnGap = (item.pick === 'gaps' || item.pick === 'gap_count') && !missing && typeof item.value === 'number' && item.value > 0;
          const label = resolveLabel(item.label_key, item.label, item.label_params) || item.pick;
          const tip = item.ref ? `${item.ref}${item.pick ? ` · ${item.pick}` : ''}` : '';
          const clickable = Boolean(!staticMode && onItemClick && canClickItem?.(item));
          const valueNode = (
            <div
              tabIndex={!staticMode && !clickable && tip ? 0 : undefined}
              title={!staticMode && !missing ? text : undefined}
              className={cx('flex min-w-0 items-baseline outline-offset-2', split.unit === '%' ? 'gap-0' : 'gap-1')}
            >
              {isDelta ? (
                <span
                  className={cx(
                    'inline-flex items-center gap-1 font-mono font-semibold tabular-nums tracking-tight leading-none',
                    isStrip ? 'text-[22px]' : compact ? 'text-base' : 'text-lg',
                    deltaToneClass(item.value as number, item.polarity),
                  )}
                >
                  {(item.value as number) === 0 ? (
                    <Minus size={16} aria-hidden />
                  ) : (item.value as number) > 0 ? (
                    <ArrowUpRight size={16} aria-hidden />
                  ) : (
                    <ArrowDownRight size={16} aria-hidden />
                  )}
                  <span>{formatSignedDelta(item.value as number, item.unit)}</span>
                </span>
              ) : (
                <>
                  <span
                    className={cx(
                      'truncate font-mono font-semibold tabular-nums tracking-tight leading-none',
                      isStrip ? 'text-[22px]' : compact ? 'text-base' : 'text-xl',
                      isWarnGap ? 'text-warn' : missing ? 'text-dim' : 'text-fg',
                    )}
                  >
                    {split.num}
                  </span>
                  {!missing && split.unit && (
                    <span className="shrink-0 font-mono text-xs font-medium text-muted">{split.unit}</span>
                  )}
                </>
              )}
            </div>
          );
          const cellClass = cx(
            'flex min-w-0 flex-col justify-between gap-1.5 text-left',
            isWarnGap
              ? 'rounded-[10px] border border-warn/40 bg-warn-soft/20 px-4 py-3'
              : isStrip
                ? 'rounded-[10px] border border-line bg-panel px-4 py-3'
                : cx('rounded-lg border border-panel-2 bg-bg/50', compact ? 'px-3 py-2' : 'px-3.5 py-2.5'),
            clickable && cx('motion-fast cursor-pointer transition-colors', isWarnGap ? 'hover:border-warn/70 hover:bg-warn-soft/35' : 'hover:border-line-strong hover:bg-panel-2/50'),
          );
          const inner = (
            <>
              <div className="flex w-full items-center justify-between gap-1.5">
                <span className="truncate text-[11.5px] font-medium text-muted" title={label}>{label}</span>
                {missing && (
                  staticMode ? (
                    <span className="shrink-0 text-[10px] text-dim">{t('blocks.missingShort')}</span>
                  ) : (
                    <Tooltip content={t('blocks.missingData')}>
                      <span tabIndex={0} className="shrink-0 text-[10px] text-dim">{t('blocks.missingShort')}</span>
                    </Tooltip>
                  )
                )}
              </div>
              {staticMode ? (
                valueNode
              ) : (
                <Tooltip content={tip || undefined} disabled={!tip}>
                  {valueNode}
                </Tooltip>
              )}
            </>
          );
          if (clickable && onItemClick) {
            return (
              <button
                key={`${item.label_key ?? item.label ?? item.pick}-${idx}`}
                type="button"
                onClick={() => onItemClick(item)}
                className={cellClass}
              >
                {inner}
              </button>
            );
          }
          return (
            <div
              key={`${item.label_key ?? item.label ?? item.pick}-${idx}`}
              className={cellClass}
            >
              {inner}
            </div>
          );
        })}
      </div>
    </div>
  );
}

const calloutToneStyle: Record<string, { border: string; bg: string; icon: string; Icon: typeof Info }> = {
  ok: { border: 'border-l-ok', bg: 'bg-ok-soft/35 border-ok-line/60', icon: 'text-ok', Icon: CheckCircle2 },
  warn: { border: 'border-l-warn', bg: 'bg-warn-soft/45 border-warn/30', icon: 'text-warn', Icon: AlertTriangle },
  bad: { border: 'border-l-bad', bg: 'bg-bad-soft/50 border-bad-line/70', icon: 'text-bad', Icon: ShieldAlert },
  info: { border: 'border-l-info', bg: 'bg-info-soft/35 border-line', icon: 'text-info', Icon: Info },
};

/** Highlighted conclusion or risk banner with semantic left stripe, headline, <=2 bullets, and ref chips. */
export function CalloutBlock({
  title,
  data,
  refs,
  interpolations,
}: {
  title?: string;
  data: CalloutBlockData;
  refs?: string[];
  interpolations?: Interpolation[];
}) {
  const tone = data.tone && calloutToneStyle[data.tone] ? data.tone : 'info';
  const style = calloutToneStyle[tone];
  const points = data.points ?? [];

  return (
    <div className={cx('flex flex-col gap-2 rounded-lg border border-l-[3px] px-3.5 py-3', style.border, style.bg)}>
      <div className="flex flex-wrap items-start gap-2">
        <style.Icon size={16} aria-hidden className={cx('mt-0.5 shrink-0', style.icon)} />
        <div className="min-w-0 flex-1">
          {title && (
            <p className="m-0 break-words text-[14px] font-semibold leading-5 text-fg">
              <InterpolatedText text={title} interpolations={interpolations} at="title" />
            </p>
          )}
          {points.length > 0 && (
            <ul className="m-0 mt-1.5 flex list-disc flex-col gap-1 pl-4 text-[13px] leading-5 text-muted">
              {points.map((point, idx) => (
                <li key={idx} className="break-words">
                  <InterpolatedText text={point} interpolations={interpolations} at={`points[${idx}]`} />
                </li>
              ))}
            </ul>
          )}
        </div>
        <RefChips refs={refs} className="shrink-0" />
      </div>
    </div>
  );
}

const agreementTone: Record<string, Tone> = {
  top: 'ok',
  lower: 'warn',
  outside: 'warn',
  no_candidates: 'neutral',
};

/** Compact key-value pairs with bold monospace registered fields. */
export function KvBlock({
  data,
  interpolations,
}: {
  data: KvBlockData;
  interpolations?: Interpolation[];
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const pairs = data.pairs ?? [];
  if (pairs.length === 0) return null;

  const twoCol = pairs.length >= 4;

  return (
    <div className="@container">
      <dl className={twoCol ? 'm-0 grid grid-cols-1 gap-x-5 gap-y-2 @[480px]:grid-cols-2' : 'm-0 flex flex-col gap-2'}>
        {pairs.map((pair, idx) => {
          const field = pair.field;
          const pick = field?.pick ?? '';
          const rawStr = typeof field?.value === 'string' ? field.value : '';
          const isAgreement = pick === 'agreement' && rawStr in agreementTone;
          const isMissing = field && (field.state === 'missing' || field.value === null || field.value === undefined || field.value === '');
          const pairLabel = resolveLabel(pair.label_key, pair.key);

          return (
            <div
              key={`${pair.label_key ?? pair.key ?? idx}-${idx}`}
              className={cx(
                'flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-panel-2/70 pb-1.5',
                !twoCol && 'last:border-b-0 last:pb-0',
              )}
            >
              <dt className="shrink-0 text-xs text-dim">{pairLabel}</dt>
              <dd className="m-0 min-w-0 max-w-full text-right text-[13px] text-fg">
                {field ? (
                  isMissing ? (
                    <span className="text-dim">—</span>
                  ) : isAgreement ? (
                    <Badge tone={agreementTone[rawStr]}>{t(`agreement.${rawStr}`, { defaultValue: rawStr })}</Badge>
                  ) : typeof field.value === 'number' ? (
                    <span className="font-mono font-semibold tabular-nums">
                      {formatMetricValue(field.value, field.unit)}
                    </span>
                  ) : (
                    <span className="block truncate font-mono text-xs text-code-fg" title={String(field.value)}>
                      {String(field.value)}
                    </span>
                  )
                ) : pair.text ? (
                  <span className="block truncate font-mono text-xs text-code-fg" title={pair.text}>
                    <InterpolatedText text={pair.text} interpolations={interpolations} at={`pairs[${idx}].text`} />
                  </span>
                ) : (
                  <span className="text-dim">—</span>
                )}
              </dd>
            </div>
          );
        })}
      </dl>
    </div>
  );
}

/** Verification / check list with pass / fail / unknown icons and citation chips. */
export function ChecklistBlock({
  data,
  interpolations,
}: {
  data: ChecklistBlockData;
  interpolations?: Interpolation[];
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { staticMode } = usePageRenderContext();
  const items = data.items ?? [];
  if (items.length === 0) return null;

  return (
    <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
      {items.map((item, idx) => {
        const result = item.result === 'pass' || item.result === 'fail' ? item.result : 'unknown';
        const Icon = result === 'pass' ? CheckCircle2 : result === 'fail' ? XCircle : HelpCircle;
        const iconColor = result === 'pass' ? 'text-ok' : result === 'fail' ? 'text-bad' : 'text-warn';
        const label = t(`checklist.${result}`);

        return (
          <li key={idx} className="flex items-start gap-2 rounded-md border border-panel-2/80 bg-bg/40 px-2.5 py-1.5 text-[13px] leading-5">
            {staticMode ? (
              <span className="mt-0.5 inline-flex shrink-0 rounded-full">
                <Icon size={15} aria-label={label} className={iconColor} />
              </span>
            ) : (
              <Tooltip content={label}>
                <span tabIndex={0} className="mt-0.5 inline-flex shrink-0 rounded-full outline-offset-2">
                  <Icon size={15} aria-label={label} className={iconColor} />
                </span>
              </Tooltip>
            )}
            <span className={cx('min-w-0 flex-1 break-words', result === 'unknown' ? 'text-muted' : 'text-fg')}>
              {item.label_key ? (
                resolveLabel(item.label_key, item.text, item.label_params)
              ) : (
                <InterpolatedText text={item.text ?? ''} interpolations={interpolations} at={`items[${idx}].text`} />
              )}
            </span>
            <RefChips refs={item.refs} className="mt-0.5 shrink-0" />
          </li>
        );
      })}
    </ul>
  );
}

/** Concise restricted-Markdown prose block; folds past 2 lines by default. */
export function TextBlock({
  data,
  refs,
  interpolations,
}: {
  data: TextBlockData;
  refs?: string[];
  interpolations?: Interpolation[];
}) {
  const body = data.body ?? '';
  if (!body.trim()) return null;
  return (
    <div className="flex flex-col gap-2">
      <SafeMarkdown body={body} interpolations={interpolations} at="body" collapsible />
      <RefChips refs={refs} />
    </div>
  );
}

/** Before / after or baseline comparison cards with delta, relative change, and direction coloring. */
export function ComparisonBlock({ data }: { data: ComparisonBlockData }) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const items = data.items ?? [];
  if (items.length === 0) return null;

  return (
    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
      {items.map((item, idx) => {
        const missing = item.state === 'missing' || item.delta === undefined;
        const toneColor =
          item.tone === 'ok'
            ? 'text-ok'
            : item.tone === 'bad'
              ? 'text-bad'
              : 'text-info';
        const Arrow =
          missing || item.delta === 0
            ? Minus
            : (item.delta ?? 0) > 0
              ? ArrowUpRight
              : ArrowDownRight;

        return (
          <div key={`${item.label}-${idx}`} className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-panel-2 bg-bg/50 px-3 py-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate text-xs font-medium text-muted">{resolveLabel(item.label_key ?? (item.label === '观测值' ? 'pages.metrics.observed' : undefined), item.label)}</span>
              {missing ? (
                <Badge tone="neutral">{t('blocks.unknown')}</Badge>
              ) : (
                <span className={cx('inline-flex items-center gap-0.5 font-mono text-xs font-semibold tabular-nums', toneColor)}>
                  <Arrow size={13} aria-hidden />
                  {item.change !== undefined
                    ? formatRelativePercent(item.change)
                    : formatSignedDelta(item.delta!, item.after.unit || item.before.unit)}
                </span>
              )}
            </div>
            <div className="flex flex-wrap items-baseline gap-1.5 font-mono text-[13px] tabular-nums">
              <span className="text-muted">
                {fieldDisplay(item.before, '—').text}
              </span>
              <ArrowRight size={12} aria-hidden className="shrink-0 text-dim" />
              <span className="font-semibold text-fg">
                {fieldDisplay(item.after, '—').text}
              </span>
            </div>
            {!missing && item.change !== undefined && (
              <span className="font-mono text-[11px] tabular-nums text-dim">
                {t('blocks.delta', { value: formatSignedDelta(item.delta!, item.after.unit || item.before.unit) })}
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}

/** Suggested action items respecting approval boundaries (copy read-only, link approvals, label manual). */
export function ActionListBlock({
  data,
  interpolations,
}: {
  data: ActionListBlockData;
  interpolations?: Interpolation[];
}) {
  const { t } = useTranslation('reports');
  const { staticMode } = usePageRenderContext();
  const items = data.items ?? [];
  if (items.length === 0) return null;

  return (
    <div className="flex flex-col gap-2">
      <ul className="m-0 flex list-none flex-col gap-2 p-0">
        {items.map((item, idx) => {
          const kind = item.kind === 'read_only' || item.kind === 'approval' ? item.kind : 'manual';
          const badgeTone: Tone = kind === 'read_only' ? 'ok' : kind === 'approval' ? 'warn' : 'neutral';
          return (
            <li key={idx} className="flex flex-col gap-1.5 rounded-lg border border-panel-2 bg-bg/40 px-3 py-2">
              <div className="flex flex-wrap items-center gap-2">
                <Badge tone={badgeTone}>{t(`actions.kind.${kind}`)}</Badge>
                <span className={cx('min-w-0 flex-1 break-words text-[13px] font-medium text-fg', !staticMode && 'line-clamp-2 print:line-clamp-none')}>
                  <InterpolatedText text={item.title} interpolations={interpolations} at={`items[${idx}].title`} />
                </span>
                <RefChips refs={item.refs} />
                {!staticMode && kind === 'approval' && (item.path || item.request_id) && (
                  <Link
                    to={item.path ?? `/approvals?scope=all&id=${item.request_id}`}
                    data-export-hide=""
                    className={cx(buttonClass({ variant: 'secondary', size: 'sm' }), 'print:hidden')}
                  >
                    <span>{t('actions.openApproval')}</span>
                    <ExternalLink size={12} aria-hidden />
                  </Link>
                )}
              </div>
              {item.command && (
                <div className="flex items-center gap-2 rounded-md border border-line bg-code-bg px-2.5 py-1.5">
                  <Terminal size={12} aria-hidden className="shrink-0 text-dim" />
                  <code className="min-w-0 flex-1 overflow-x-auto whitespace-pre font-mono text-xs text-code-fg">
                    {item.command}
                  </code>
                  {!staticMode && (
                    <span className="print:hidden" data-export-hide="">
                      <CopyButton text={item.command} label={t('actions.copyCommand')} showText={false} />
                    </span>
                  )}
                </div>
              )}
            </li>
          );
        })}
      </ul>
      <p className="m-0 text-[11px] text-dim">{t('actions.advisoryNotice')}</p>
    </div>
  );
}

/** Deterministic SVG health scorecard with sub-dimensions, real coverage counts, and missing-data state. */
export function ScorecardBlock({ data }: { data: ScorecardBlockData }) {
  const { t } = useTranslation('reports');
  const score = typeof data.score === 'number' && !Number.isNaN(data.score) ? Math.max(0, Math.min(100, data.score)) : null;
  const dims = data.dimensions ?? [];
  const cov = data.coverage;
  const deductions = (data.deductions ?? []).filter(d => d.count > 0);

  const radius = 34;
  const circumference = 2 * Math.PI * radius;
  const dashOffset = score === null ? circumference : circumference * (1 - score / 100);
  const strokeColor =
    score === null
      ? 'stroke-line-strong'
      : score >= 85
        ? 'stroke-ok'
        : score >= 60
          ? 'stroke-warn'
          : 'stroke-bad';
  const textColor =
    score === null
      ? 'text-dim'
      : score >= 85
        ? 'text-ok'
        : score >= 60
          ? 'text-warn'
          : 'text-bad';

  return (
    <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
      <div className="flex items-center gap-3.5">
        <div className="relative grid size-[88px] shrink-0 place-items-center">
          <svg viewBox="0 0 88 88" className="size-full -rotate-90" aria-hidden>
            <circle
              cx="44"
              cy="44"
              r={radius}
              fill="none"
              strokeWidth="7"
              className="stroke-panel-2"
              strokeDasharray={score === null ? '4 4' : undefined}
            />
            {score !== null && (
              <circle
                cx="44"
                cy="44"
                r={radius}
                fill="none"
                strokeWidth="7"
                strokeLinecap="round"
                strokeDasharray={circumference}
                strokeDashoffset={dashOffset}
                className={strokeColor}
              />
            )}
          </svg>
          <div className="absolute inset-0 flex flex-col items-center justify-center">
            <span className={cx('font-mono text-xl font-bold tabular-nums leading-none', textColor)}>
              {score === null ? '—' : Math.round(score)}
            </span>
            <span className="mt-0.5 text-[10px] text-dim">
              {score === null ? t('scorecard.insufficient') : t('scorecard.outOf100')}
            </span>
          </div>
        </div>

        <div className="flex flex-col gap-1 text-xs">
          {cov && (
            <>
              <span className="text-muted">
                {t('scorecard.passedJudged', {
                  passed: cov.passed ?? 0,
                  judged: cov.judged ?? 0,
                })}
              </span>
              {(cov.unknown ?? 0) > 0 && (
                <span className="text-warn">{t('scorecard.noDataCount', { count: cov.unknown ?? 0 })}</span>
              )}
              {cov.devices !== undefined && cov.covered_devices !== undefined && (
                <span className="text-dim">
                  {t('scorecard.deviceCoverage', { covered: cov.covered_devices, total: cov.devices })}
                </span>
              )}
            </>
          )}
          {deductions.length > 0 && (
            <div className="mt-0.5 flex flex-wrap gap-1">
              {deductions.map(item => (
                <Badge key={item.key} tone={item.key === 'fail' ? 'bad' : 'warn'}>
                  {t(`scorecard.dimensions.${item.key}`, { defaultValue: item.key })} · {item.count}
                </Badge>
              ))}
            </div>
          )}
        </div>
      </div>

      {dims.length > 0 && (
        <div className="grid min-w-0 flex-1 grid-cols-2 gap-2 border-t border-panel-2 pt-2.5 sm:border-l sm:border-t-0 sm:pl-4 sm:pt-0">
          {dims.map(dim => {
            const dimScore = typeof dim.score === 'number' ? Math.round(dim.score) : null;
            return (
              <div key={dim.key} className="flex flex-col gap-1 rounded-md bg-bg/40 px-2.5 py-1.5">
                <div className="flex items-center justify-between gap-1 text-xs">
                  <span className="truncate text-muted">{t(`scorecard.dimensions.${dim.key}`, { defaultValue: dim.key })}</span>
                  <span className="font-mono font-semibold tabular-nums text-fg">
                    {dimScore === null ? '—' : `${dimScore}%`}
                  </span>
                </div>
                <div className="h-1.5 overflow-hidden rounded-full bg-panel-2">
                  <div
                    className={cx(
                      'h-full rounded-full',
                      dimScore === null ? 'bg-line-strong' : dimScore >= 85 ? 'bg-ok' : dimScore >= 60 ? 'bg-warn' : 'bg-bad',
                    )}
                    style={{ width: `${dimScore ?? 0}%` }}
                  />
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

const evidenceStateDot: Record<string, string> = {
  abnormal: 'bg-bad',
  error: 'bg-bad',
  ok: 'bg-info',
  normal: 'bg-ok',
  empty: 'bg-line-strong',
  unknown: 'bg-warn',
};

function EvidenceRowItem({ row }: { row: EvidenceRowData }) {
  const { t } = useTranslation('reports');
  const formatFinding = useEvidenceFinding();
  const toolLabel = useEvidenceToolLabel();
  const { staticMode, highlightedRef } = usePageRenderContext();
  const [open, setOpen] = useState(false);
  const dot = evidenceStateDot[row.state] ?? 'bg-warn';
  const hasDetail = Boolean(row.summary);
  const refs = row.refs && row.refs.length > 0 ? row.refs : [row.ref];
  const mergedCount = row.count ?? (refs.length > 1 ? refs.length : 1);
  const showStaticSummary = staticMode && hasDetail && row.state === 'abnormal';
  const isHighlighted = Boolean(highlightedRef && refs.includes(highlightedRef));

  useEffect(() => {
    if (isHighlighted && hasDetail) setOpen(true);
  }, [isHighlighted, hasDetail]);

  return (
    <li
      data-evidence-refs={refs.join(' ')}
      className={cx(
        'px-3 py-2 text-[12.5px] transition-colors hover:bg-panel-2/25',
        isHighlighted && 'bg-selected/70 shadow-[inset_2px_0_0_var(--color-accent-fg)]',
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
        {staticMode ? (
          <span className="inline-flex shrink-0 rounded-full" aria-label={t(`evidence.state.${row.state}`, { defaultValue: row.state })}>
            <span aria-hidden className={cx('size-2 rounded-full', dot)} />
          </span>
        ) : (
          <Tooltip content={t(`evidence.state.${row.state}`, { defaultValue: row.state })}>
            <span tabIndex={0} className="inline-flex shrink-0 rounded-full">
              <span aria-hidden className={cx('size-2 rounded-full', dot)} />
            </span>
          </Tooltip>
        )}
        <span className="shrink-0 rounded bg-panel-2 px-1.5 py-px text-[11px] font-medium text-muted">
          {toolLabel(row.tool)}
        </span>
        {mergedCount > 1 && (
          <span className="shrink-0 rounded bg-panel-2/70 px-1.5 py-px font-mono text-[10.5px] tabular-nums text-dim">
            ×{mergedCount}
          </span>
        )}
        <span className={cx('min-w-0 flex-1 break-words leading-5 text-fg', !staticMode && 'line-clamp-2 print:line-clamp-none')}>
          {formatFinding(row)}
        </span>
        <RefChips refs={refs} className="shrink-0" />
        {!staticMode && hasDetail && (
          <button
            type="button"
            aria-expanded={open}
            data-export-hide=""
            onClick={() => setOpen(prev => !prev)}
            className="shrink-0 text-xs text-accent-fg hover:underline print:hidden"
          >
            {open ? t('blocks.collapse') : t('blocks.detail')}
          </button>
        )}
      </div>
      {(showStaticSummary || open) && row.summary && (
        <pre className="m-0 mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded border border-line bg-code-bg px-2.5 py-1.5 font-mono text-[11.5px] leading-4 text-code-fg print:max-h-none">
          {row.summary}
        </pre>
      )}
    </li>
  );
}

/** Evidence list: dense Ongrid-style structured rows with abnormal findings upfront and normal/empty folded. */
export function EvidenceBlock({ data }: { data: EvidenceBlockData }) {
  const { t } = useTranslation('reports');
  const { highlightedRef } = usePageRenderContext();
  const rows = data.rows ?? [];
  if (rows.length === 0) return null;

  const primary = rows.filter(r => r.state !== 'normal' && r.state !== 'empty');
  const normal = rows.filter(r => r.state === 'normal');
  const empty = rows.filter(r => r.state === 'empty');
  const countRows = (items: EvidenceRowData[]) =>
    items.reduce((acc, row) => acc + evidenceRowCount(row), 0);
  const normalCount = data.counts?.normal ?? countRows(normal);
  const emptyCount = data.counts?.empty ?? countRows(empty);
  const hasHighlighted = (items: EvidenceRowData[]) =>
    Boolean(highlightedRef && items.some(r => r.ref === highlightedRef || r.refs?.includes(highlightedRef)));

  return (
    <div className="flex flex-col gap-2">
      {primary.length > 0 && (
        <ul className="m-0 flex list-none flex-col divide-y divide-panel-2/70 rounded-lg border border-panel-2/80 bg-bg/35 p-0">
          {primary.map((row, idx) => (
            <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
          ))}
        </ul>
      )}
      {normal.length > 0 && (
        <BlockFold title={t('evidence.foldedNormal', { count: normalCount })} count={normalCount} tone="ok" defaultOpen={hasHighlighted(normal)}>
          <ul className="m-0 flex list-none flex-col divide-y divide-panel-2/70 rounded-lg border border-panel-2/80 bg-bg/35 p-0">
            {normal.map((row, idx) => (
              <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
            ))}
          </ul>
        </BlockFold>
      )}
      {empty.length > 0 && (
        <BlockFold title={t('evidence.foldedEmpty', { count: emptyCount })} count={emptyCount} defaultOpen={hasHighlighted(empty)}>
          <ul className="m-0 flex list-none flex-col divide-y divide-panel-2/70 rounded-lg border border-panel-2/80 bg-bg/35 p-0">
            {empty.map((row, idx) => (
              <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
            ))}
          </ul>
        </BlockFold>
      )}
    </div>
  );
}

const statusBadgeTone: Record<string, Tone> = {
  pass: 'ok',
  ok: 'ok',
  healthy: 'ok',
  fixed: 'ok',
  recovered: 'ok',
  better: 'info',
  accepted: 'info',
  warn: 'warn',
  warning: 'warn',
  degraded: 'warn',
  affected: 'warn',
  fail: 'bad',
  bad: 'bad',
  open: 'bad',
  down: 'bad',
  unhealthy: 'bad',
  critical: 'bad',
  new: 'bad',
  worse: 'bad',
  high: 'bad',
  medium: 'warn',
  low: 'info',
  nodata: 'neutral',
  ignored: 'neutral',
  unknown: 'neutral',
};

/** Compact table with tabular right-aligned numbers and localized known columns/badges. */
export function TableBlock({
  data,
  truncated,
}: {
  data: TableBlockData;
  truncated?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { t: tInvestigate } = useTranslation('investigate', { useSuspense: false });
  const { staticMode, timezone } = usePageRenderContext();
  const columns = data.columns ?? [];
  const rows = data.rows ?? [];
  if (columns.length === 0 || rows.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.emptyTable')}</p>;
  }

  const numericCols = new Set(
    columns
      .filter(col => rows.some(row => typeof row[col.key] === 'number'))
      .map(col => col.key),
  );

  const errorRateValues = rows
    .map(row => row.error_rate)
    .filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
  const errorRateIsRatio = errorRateValues.every(v => Math.abs(v) <= 1);
  const errorRateDigits = computeColumnPercentDigits(errorRateValues, errorRateIsRatio);

  const renderCell = (colKey: string, value: unknown) => {
    if (value === null || value === undefined || value === '') {
      return <span className="text-dim">—</span>;
    }
    if (staticMode && colKey === 'at' && (typeof value === 'number' || typeof value === 'string')) {
      return formatAbsDateTime(value, timezone) || '—';
    }
    if (typeof value === 'number') {
      if (colKey === 'error_rate') {
        return formatMetricValue(value, value > 1 ? '%' : 'ratio', '—', {
          fixedFractionDigits: errorRateDigits,
        });
      }
      if (colKey === 'p99_seconds') {
        return formatMetricValue(value, 's');
      }
      return formatMetricValue(value);
    }
    if (typeof value === 'boolean') {
      return <Badge tone={value ? 'ok' : 'neutral'}>{value ? t('table.yes') : t('table.no')}</Badge>;
    }
    const text = String(value);
    if (staticMode && colKey === 'kind') {
      const kind = text.toLowerCase();
      return t(`kinds.${kind}`, {
        defaultValue: tInvestigate(`rca.kind.${kind}`, { defaultValue: t('table.values.unknown') }),
      });
    }
    if (staticMode && colKey === 'template') {
      return t(`templates.titles.${text}`, { defaultValue: text });
    }
    if (staticMode && colKey === 'level') {
      return t(`table.values.${text.toLowerCase()}`, { defaultValue: t('table.values.unknown') });
    }
    if (colKey === 'status' || colKey === 'previous_status' || colKey === 'change' || colKey === 'severity') {
      const lower = text.toLowerCase();
      const fallback = staticMode
        ? t(`doc.statuses.${lower}`, { defaultValue: t(`evidence.state.${lower}`, { defaultValue: t('table.values.unknown') }) })
        : text;
      return (
        <Badge tone={statusBadgeTone[lower] ?? 'neutral'}>
          {t(`table.values.${lower}`, { defaultValue: fallback })}
        </Badge>
      );
    }
    if (colKey === 'check_id') {
      return t(`table.checks.${text}`, { defaultValue: text });
    }
    return text;
  };

  return (
    <div className="flex flex-col gap-1.5">
      <div className="overflow-x-auto rounded-lg border border-panel-2 print:overflow-visible">
        <Table className="text-xs">
          <THead className="bg-panel-2/40">
            <Tr>
              {columns.map(col => (
                <Th key={col.key} className={numericCols.has(col.key) ? 'text-right' : 'text-left'}>
                  {col.label || t(`table.columns.${col.key}`, { defaultValue: col.key })}
                </Th>
              ))}
            </Tr>
          </THead>
          <TBody>
            {rows.map((row, rowIdx) => (
              <Tr key={rowIdx}>
                {columns.map(col => {
                  const val = row[col.key];
                  const isNumeric = numericCols.has(col.key);
                  const isMono =
                    isNumeric ||
                    col.key === 'device_name' ||
                    col.key === 'host' ||
                    col.key === 'service' ||
                    col.key === 'mount' ||
                    col.key === 'id';
                  const rowStatus = typeof row.status === 'string' ? row.status.toLowerCase() : '';
                  const emphasizeMetric =
                    (col.key === 'p99_seconds' || col.key === 'error_rate') &&
                    (rowStatus === 'degraded' || rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad');
                  const metricHighlightClass =
                    rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad'
                      ? 'font-semibold text-bad'
                      : 'font-semibold text-warn';
                  return (
                    <Td
                      key={col.key}
                      className={cx(
                        'py-2',
                        isNumeric
                          ? cx('text-right font-mono tabular-nums', emphasizeMetric ? metricHighlightClass : 'text-fg')
                          : isMono
                            ? 'font-mono text-code-fg'
                            : 'text-muted',
                      )}
                    >
                      {renderCell(col.key, val)}
                    </Td>
                  );
                })}
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
      {(truncated || (typeof data.total === 'number' && data.total > rows.length)) && (
        <p className="m-0 text-[11px] text-dim">
          {t('blocks.showingRows', { shown: rows.length, total: data.total ?? rows.length })}
        </p>
      )}
    </div>
  );
}

export function blockCountLabel(block: ResolvedBlock): string | null {
  const data = (block.data ?? {}) as Record<string, unknown>;
  if (block.type === 'evidence' && typeof data.total === 'number') {
    const counts = (data.counts ?? {}) as Record<string, number>;
    const abnormal = counts.abnormal ?? 0;
    return abnormal > 0 ? `${abnormal}/${data.total}` : String(data.total);
  }
  if (Array.isArray(data.items)) return String(data.items.length);
  if (Array.isArray(data.rows)) return String(data.rows.length);
  if (Array.isArray(data.events)) return String(data.events.length);
  if (Array.isArray(data.lines)) return String(data.lines.length);
  if (Array.isArray(data.pairs)) return String(data.pairs.length);
  return null;
}
