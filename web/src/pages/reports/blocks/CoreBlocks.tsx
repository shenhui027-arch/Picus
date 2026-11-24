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
import { useState } from 'react';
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
import { formatMetricValue, formatRelativePercent, formatSignedDelta } from '../format';
import { usePageLabels } from '../labels';
import { BlockFold, InterpolatedText, RefChips, SafeMarkdown } from './RichText';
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

/** 2–4 compact numeric KPI cells with bold monospace values and missing-data indicators. */
export function StatsBlock({
  data,
  compact = false,
}: {
  data: StatsBlockData;
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const items = data.items ?? [];
  if (items.length === 0) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const colsClass =
    items.length === 2
      ? 'grid-cols-2'
      : items.length === 3
        ? 'grid-cols-2 @[420px]:grid-cols-3'
        : 'grid-cols-2 @[520px]:grid-cols-4';

  return (
    <div className="@container">
      <div className={cx('grid gap-2.5', colsClass)}>
        {items.map((item, idx) => {
          const { text, missing } = fieldDisplay(item, '—');
          const label = resolveLabel(item.label_key, item.label) || item.pick;
          const tip = item.ref ? `${item.ref}${item.pick ? ` · ${item.pick}` : ''}` : '';
          return (
            <div
              key={`${item.label_key ?? item.label ?? item.pick}-${idx}`}
              className={cx(
                'flex min-w-0 flex-col justify-between gap-1 rounded-lg border border-panel-2 bg-bg/50',
                compact ? 'px-3 py-2' : 'px-3.5 py-2.5',
              )}
            >
              <div className="flex items-center justify-between gap-1.5">
                <span className="truncate text-[11.5px] font-medium text-dim" title={label}>{label}</span>
                {missing && (
                  <Tooltip content={t('blocks.missingData')}>
                    <span tabIndex={0} className="shrink-0 text-[10px] text-dim">{t('blocks.missingShort')}</span>
                  </Tooltip>
                )}
              </div>
              <Tooltip content={tip || undefined} disabled={!tip}>
                <span
                  tabIndex={tip ? 0 : undefined}
                  title={!missing ? text : undefined}
                  className={cx(
                    'truncate font-mono font-semibold tabular-nums leading-tight outline-offset-2',
                    compact ? 'text-base' : 'text-lg',
                    missing ? 'text-dim' : 'text-fg',
                  )}
                >
                  {text}
                </span>
              </Tooltip>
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
            <Tooltip content={label}>
              <span tabIndex={0} className="mt-0.5 inline-flex shrink-0 rounded-full outline-offset-2">
                <Icon size={15} aria-label={label} className={iconColor} />
              </span>
            </Tooltip>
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
              <span className="truncate text-xs font-medium text-muted">{item.label}</span>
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
                <span className="min-w-0 flex-1 break-words text-[13px] font-medium text-fg">
                  <InterpolatedText text={item.title} interpolations={interpolations} at={`items[${idx}].title`} />
                </span>
                <RefChips refs={item.refs} />
                {kind === 'approval' && (item.path || item.request_id) && (
                  <Link
                    to={item.path ?? `/approvals?scope=all&id=${item.request_id}`}
                    className={buttonClass({ variant: 'secondary', size: 'sm' })}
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
                  <CopyButton text={item.command} label={t('actions.copyCommand')} showText={false} />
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
  normal: 'bg-ok',
  empty: 'bg-line-strong',
  unknown: 'bg-warn',
};

function EvidenceRowItem({ row }: { row: EvidenceRowData }) {
  const { t } = useTranslation('reports');
  const [open, setOpen] = useState(false);
  const dot = evidenceStateDot[row.state] ?? 'bg-warn';
  const hasDetail = Boolean(row.summary);

  return (
    <li className="rounded-md border border-panel-2/80 bg-bg/40 px-2.5 py-1.5 text-[13px]">
      <div className="flex flex-wrap items-start gap-x-2 gap-y-1">
        <Tooltip content={t(`evidence.state.${row.state}`, { defaultValue: row.state })}>
          <span tabIndex={0} className="mt-1.5 inline-flex shrink-0 rounded-full">
            <span aria-hidden className={cx('size-2 rounded-full', dot)} />
          </span>
        </Tooltip>
        <span className="shrink-0 rounded bg-panel-2 px-1.5 py-px font-mono text-[11.5px] font-medium text-code-fg">
          {row.tool}
        </span>
        <span className="min-w-0 flex-1 break-words leading-5 text-fg">
          {row.finding || row.summary || t('evidence.noFinding')}
        </span>
        <RefChips refs={[row.ref]} className="shrink-0" />
        {hasDetail && (
          <button
            type="button"
            aria-expanded={open}
            onClick={() => setOpen(prev => !prev)}
            className="text-xs text-accent-fg hover:underline"
          >
            {open ? t('blocks.collapse') : t('blocks.detail')}
          </button>
        )}
      </div>
      {open && row.summary && (
        <pre className="m-0 mt-1.5 max-h-40 overflow-auto whitespace-pre-wrap break-words rounded border border-line bg-code-bg px-2.5 py-1.5 font-mono text-[11.5px] leading-4 text-code-fg">
          {row.summary}
        </pre>
      )}
    </li>
  );
}

/** Evidence table: shows abnormal/unknown findings upfront and folds normal/empty rows by count. */
export function EvidenceBlock({ data }: { data: EvidenceBlockData }) {
  const { t } = useTranslation('reports');
  const rows = data.rows ?? [];
  if (rows.length === 0) return null;

  const primary = rows.filter(r => r.state !== 'normal' && r.state !== 'empty');
  const normal = rows.filter(r => r.state === 'normal');
  const empty = rows.filter(r => r.state === 'empty');

  return (
    <div className="flex flex-col gap-2">
      {primary.length > 0 && (
        <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
          {primary.map((row, idx) => (
            <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
          ))}
        </ul>
      )}
      {normal.length > 0 && (
        <BlockFold title={t('evidence.foldedNormal', { count: normal.length })} count={normal.length} tone="ok">
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
            {normal.map((row, idx) => (
              <EvidenceRowItem key={`${row.ref}-${idx}`} row={row} />
            ))}
          </ul>
        </BlockFold>
      )}
      {empty.length > 0 && (
        <BlockFold title={t('evidence.foldedEmpty', { count: empty.length })} count={empty.length}>
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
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
  recovered: 'ok',
  better: 'info',
  warn: 'warn',
  warning: 'warn',
  fail: 'bad',
  bad: 'bad',
  critical: 'bad',
  new: 'bad',
  worse: 'bad',
  high: 'bad',
  medium: 'warn',
  low: 'info',
  nodata: 'neutral',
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

  const renderCell = (colKey: string, value: unknown) => {
    if (value === null || value === undefined || value === '') {
      return <span className="text-dim">—</span>;
    }
    if (typeof value === 'number') {
      return formatMetricValue(value);
    }
    if (typeof value === 'boolean') {
      return <Badge tone={value ? 'ok' : 'neutral'}>{value ? t('table.yes') : t('table.no')}</Badge>;
    }
    const text = String(value);
    if (colKey === 'status' || colKey === 'previous_status' || colKey === 'change' || colKey === 'severity') {
      const lower = text.toLowerCase();
      return (
        <Badge tone={statusBadgeTone[lower] ?? 'neutral'}>
          {t(`table.values.${lower}`, { defaultValue: text })}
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
      <div className="overflow-x-auto rounded-lg border border-panel-2">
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
                  return (
                    <Td
                      key={col.key}
                      className={cx(
                        'py-2',
                        isNumeric ? 'text-right font-mono tabular-nums text-fg' : isMono ? 'font-mono text-code-fg' : 'text-muted',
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
