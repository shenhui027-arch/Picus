import {
  ArrowDownRight,
  ArrowLeft,
  ArrowLeftRight,
  ArrowRight,
  ArrowUpRight,
  CheckCircle2,
  ChevronRight,
  GitCompare,
  Minus,
  MoveVertical,
  Plus,
} from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useTimezone } from '../../lib/session';
import {
  Badge,
  Button,
  buttonClass,
  EmptyState,
  Expand,
  IconButton,
  Page,
  PageHeader,
  Segmented,
  ToggleChips,
  Tooltip,
  type Tone,
} from '../../ui';
import { cx } from '../../ui/cx';
import { describeError, usePageDetail, usePageDiff } from './api';
import { localizeSnapshotBlocks, PageBlockCard } from './blocks/PageView';
import { PageRenderContext } from './blocks/RichText';
import {
  collectUnchangedBlocks,
  extractBlockMetricDeltas,
  extractHeaderMetricDeltas,
  isEmptyDiff,
  isMovedOnlyChange,
  type MetricDelta,
  type MetricDeltaTone,
} from './diffMetrics';
import {
  diffParagraphs,
  diffPointList,
  diffSentences,
  hasSentenceChanges,
  type PointDiffItem,
  type SentenceDiffSegment,
} from './diffText';
import { formatMetricValue, positiveId } from './format';
import { ReportVersionSelect } from './ReportVersionSelect';
import { investigationVerdictKey, usePageLabels } from './labels';
import type {
  BlockChange,
  BlockChangeKind,
  CalloutBlockData,
  DiffHeader,
  HeaderDiff,
  ResolvedBlock,
  TextBlockData,
  VersionDiff,
} from './types';

type DiffViewMode = 'side-by-side' | 'unified';
type ChangeFilter = 'all' | BlockChangeKind;

const changeBadgeTone: Record<BlockChangeKind, Tone> = {
  added: 'ok',
  removed: 'bad',
  changed: 'warn',
  moved: 'info',
};

const changeBadgeMarker: Record<BlockChangeKind, string> = {
  added: '+',
  removed: '\u2212',
  changed: '~',
  moved: '↕',
};

const changeStripeClass: Record<BlockChangeKind, string> = {
  added: 'border-l-[3px] border-l-ok',
  removed: 'border-l-[3px] border-l-bad',
  changed: 'border-l-[3px] border-l-warn',
  moved: 'border-l-[3px] border-l-info',
};

const deltaToneClass: Record<MetricDeltaTone, string> = {
  ok: 'text-ok',
  bad: 'text-bad',
  warn: 'text-warn',
  info: 'text-info',
  neutral: 'text-muted',
};

function primaryChangeKind(changes: BlockChangeKind[]): BlockChangeKind {
  if (changes.includes('added')) return 'added';
  if (changes.includes('removed')) return 'removed';
  if (changes.includes('changed')) return 'changed';
  return 'moved';
}

function formatDeltaDisplay(raw: string, ppUnit: string): string {
  if (ppUnit && ppUnit !== 'pp' && raw.endsWith(' pp')) {
    return `${raw.slice(0, -3)} ${ppUnit}`;
  }
  return raw;
}

function DeltaPillStrip({ deltas }: { deltas: MetricDelta[] }) {
  const { t } = useTranslation('reports');
  if (deltas.length === 0) return null;
  const ppUnit = t('kpiCompare.ppUnit');

  return (
    <div className="border-b border-line bg-panel-2/35 px-4 py-3">
      <p className="m-0 mb-2 text-[12px] font-medium leading-4 text-dim">{t('diff.numericChanges')}</p>
      <div className="grid grid-cols-1 gap-x-6 gap-y-2.5 sm:grid-cols-2 lg:grid-cols-3">
        {deltas.map(d => {
          const Icon =
            d.kind === 'added'
              ? Plus
              : d.kind === 'removed'
                ? Minus
                : d.direction === 'up'
                  ? ArrowUpRight
                  : d.direction === 'down'
                    ? ArrowDownRight
                    : Minus;
          const toneClass = deltaToneClass[d.tone];
          return (
            <div
              key={d.key}
              className="flex min-w-0 flex-col gap-0.5 border-l-2 border-l-line-strong pl-2.5"
            >
              <div className="flex items-center justify-between gap-2">
                <Tooltip content={d.label}>
                  <span className="truncate text-[13px] font-medium leading-5 text-muted">
                    {d.label}
                  </span>
                </Tooltip>
                {d.deltaText && (
                  <span
                    className={cx(
                      'inline-flex shrink-0 items-center gap-0.5 text-[12px] font-semibold leading-4 tabular-nums lining-nums',
                      toneClass,
                    )}
                  >
                    <Icon size={12} aria-hidden />
                    <span>{formatDeltaDisplay(d.deltaText, ppUnit)}</span>
                    {d.percentText && <span className="text-[11px] font-medium opacity-85">({d.percentText})</span>}
                  </span>
                )}
              </div>
              <div className="flex flex-wrap items-center gap-1.5 text-[13px] leading-5 tabular-nums lining-nums">
                <span className="text-muted">{d.beforeText}</span>
                <ArrowRight size={12} aria-hidden className="shrink-0 text-dim" />
                <span className="font-semibold text-fg">{d.afterText}</span>
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function SentenceDiffInline({ segments }: { segments: SentenceDiffSegment[] }) {
  return (
    <>
      {segments.map((seg, idx) => {
        if (seg.kind === 'removed') {
          return (
            <del
              key={idx}
              className="rounded bg-bad-soft px-1 py-px text-bad-text line-through decoration-bad/60"
            >
              {seg.text}
            </del>
          );
        }
        if (seg.kind === 'added') {
          return (
            <ins
              key={idx}
              className="rounded bg-ok-soft px-1 py-px font-medium text-ok no-underline"
            >
              {seg.text}
            </ins>
          );
        }
        return (
          <span key={idx} className="text-fg/85">
            {seg.text}
          </span>
        );
      })}
    </>
  );
}

function SentenceDiffSide({
  segments,
  side,
}: {
  segments: SentenceDiffSegment[];
  side: 'before' | 'after';
}) {
  const visible = segments.filter(seg =>
    side === 'before' ? seg.kind !== 'added' : seg.kind !== 'removed',
  );
  if (visible.length === 0) {
    return <span className="text-dim">—</span>;
  }
  return (
    <>
      {visible.map((seg, idx) => {
        if (seg.kind === 'removed') {
          return (
            <span key={idx} className="rounded bg-bad-soft px-1 py-px text-bad-text">
              {seg.text}
            </span>
          );
        }
        if (seg.kind === 'added') {
          return (
            <span key={idx} className="rounded bg-ok-soft px-1 py-px font-medium text-ok">
              {seg.text}
            </span>
          );
        }
        return (
          <span key={idx} className="text-muted">
            {seg.text}
          </span>
        );
      })}
    </>
  );
}

function PointListDiffView({
  items,
  viewMode,
  beforeLabel,
  afterLabel,
}: {
  items: PointDiffItem[];
  viewMode: DiffViewMode;
  beforeLabel: string;
  afterLabel: string;
}) {
  if (items.length === 0) return null;

  if (viewMode === 'unified') {
    return (
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-5">
        {items.map((item, idx) => {
          if (item.kind === 'removed') {
            return (
              <li key={idx} className="flex items-start gap-2 rounded bg-bad-soft/35 px-2.5 py-1 text-bad-text">
                <span aria-hidden className="shrink-0 font-semibold select-none">−</span>
                <span className="min-w-0 break-words line-through decoration-bad/60">{item.beforeText}</span>
              </li>
            );
          }
          if (item.kind === 'added') {
            return (
              <li key={idx} className="flex items-start gap-2 rounded bg-ok-soft/35 px-2.5 py-1 text-ok">
                <span aria-hidden className="shrink-0 font-semibold select-none">+</span>
                <span className="min-w-0 break-words font-medium">{item.afterText}</span>
              </li>
            );
          }
          if (item.kind === 'changed' && item.segments) {
            return (
              <li key={idx} className="flex items-start gap-2 rounded bg-panel-2/40 px-2.5 py-1">
                <span aria-hidden className="shrink-0 font-semibold text-warn select-none">~</span>
                <span className="min-w-0 break-words">
                  <SentenceDiffInline segments={item.segments} />
                </span>
              </li>
            );
          }
          return (
            <li key={idx} className="flex items-start gap-2 px-2.5 py-0.5 text-muted">
              <span aria-hidden className="shrink-0 text-dim select-none">·</span>
              <span className="min-w-0 break-words">{item.afterText ?? item.beforeText}</span>
            </li>
          );
        })}
      </ul>
    );
  }

  const leftItems = items.filter(i => i.kind !== 'added');
  const rightItems = items.filter(i => i.kind !== 'removed');

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <div className="min-w-0 border-l-2 border-l-bad pl-3">
        <p className="m-0 mb-1.5 text-[12px] font-semibold leading-4 text-bad-text">{`− ${beforeLabel}`}</p>
        {leftItems.length === 0 ? (
          <p className="m-0 text-[13px] text-dim">—</p>
        ) : (
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-5">
            {leftItems.map((item, idx) => (
              <li key={idx} className="flex items-start gap-1.5 break-words">
                <span
                  aria-hidden
                  className={cx(
                    'shrink-0 select-none',
                    item.kind === 'removed' ? 'font-semibold text-bad-text' : 'text-dim',
                  )}
                >
                  {item.kind === 'removed' ? '−' : '·'}
                </span>
                <span className="min-w-0 break-words">
                  {item.kind === 'changed' && item.segments ? (
                    <SentenceDiffSide segments={item.segments} side="before" />
                  ) : item.kind === 'removed' ? (
                    <span className="rounded bg-bad-soft px-1 py-px text-bad-text">{item.beforeText}</span>
                  ) : (
                    <span className="text-muted">{item.beforeText}</span>
                  )}
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className="min-w-0 border-l-2 border-l-ok pl-3">
        <p className="m-0 mb-1.5 text-[12px] font-semibold leading-4 text-ok">{`+ ${afterLabel}`}</p>
        {rightItems.length === 0 ? (
          <p className="m-0 text-[13px] text-dim">—</p>
        ) : (
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-5">
            {rightItems.map((item, idx) => (
              <li key={idx} className="flex items-start gap-1.5 break-words">
                <span
                  aria-hidden
                  className={cx(
                    'shrink-0 select-none',
                    item.kind === 'added' ? 'font-semibold text-ok' : 'text-dim',
                  )}
                >
                  {item.kind === 'added' ? '+' : '·'}
                </span>
                <span className="min-w-0 break-words">
                  {item.kind === 'changed' && item.segments ? (
                    <SentenceDiffSide segments={item.segments} side="after" />
                  ) : item.kind === 'added' ? (
                    <span className="rounded bg-ok-soft px-1 py-px font-medium text-ok">{item.afterText}</span>
                  ) : (
                    <span className="text-muted">{item.afterText}</span>
                  )}
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}

function TextBodyDiffView({
  beforeBody,
  afterBody,
  viewMode,
  beforeLabel,
  afterLabel,
}: {
  beforeBody: string;
  afterBody: string;
  viewMode: DiffViewMode;
  beforeLabel: string;
  afterLabel: string;
}) {
  const { t } = useTranslation('reports');
  const paragraphs = useMemo(() => diffParagraphs(beforeBody, afterBody), [beforeBody, afterBody]);
  if (paragraphs.length === 0) return null;

  // Align matching paragraphs even after a one-sided insertion.
  const row = (segments: SentenceDiffSegment[], index: number) => {
    if (viewMode === 'unified') return <p key={index} className="m-0"><SentenceDiffInline segments={segments} /></p>;
    return (
      <div key={index} className="grid gap-x-5 gap-y-1.5 @min-[640px]/diff:grid-cols-2">
        {(['before', 'after'] as const).map(side => {
          const before = side === 'before';
          if (!segments.some(s => s.kind !== (before ? 'added' : 'removed'))) {
            return <div key={side} aria-hidden className="hidden @min-[640px]/diff:block" />;
          }
          return (
            <p key={side} className="m-0 min-w-0">
              <span className={cx('me-2 text-xs font-semibold @min-[640px]/diff:hidden', before ? 'text-bad-text' : 'text-ok')}>
                {before ? beforeLabel : afterLabel}
              </span>
              <SentenceDiffSide segments={segments} side={side} />
            </p>
          );
        })}
      </div>
    );
  };

  const rows = [];
  for (let i = 0; i < paragraphs.length;) {
    const start = i;
    while (i < paragraphs.length && !hasSentenceChanges(paragraphs[i])) i++;
    const count = i - start;
    if (count >= 3 && count < paragraphs.length) {
      rows.push(
        <details key={start} className="space-y-2">
          <summary className="cursor-pointer rounded bg-panel-2/50 px-3 py-1.5 text-xs font-medium text-muted hover:text-fg">
            {t('diff.unchangedParagraphs', { count })}
          </summary>
          {paragraphs.slice(start, i).map((segments, index) => row(segments, start + index))}
        </details>,
      );
    } else {
      for (let j = start; j < i; j++) rows.push(row(paragraphs[j], j));
    }
    if (i < paragraphs.length) {
      rows.push(row(paragraphs[i], i));
      i++;
    }
  }

  return (
    <div className="@container/diff space-y-2.5 text-[14px] leading-[22px] [overflow-wrap:anywhere]">
      {viewMode === 'side-by-side' && (
        <div className="hidden grid-cols-2 gap-5 text-xs font-semibold @min-[640px]/diff:grid">
          <span className="text-bad-text">{`− ${beforeLabel}`}</span>
          <span className="text-ok">{`+ ${afterLabel}`}</span>
        </div>
      )}
      {rows}
    </div>
  );
}

function HeaderMetaRow({
  header,
  label,
  tint,
}: {
  header: DiffHeader;
  label: string;
  tint: 'before' | 'after';
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const verdict = investigationVerdictKey(header.verdict, header.status);
  return (
    <div
      className={cx(
        'flex flex-wrap items-center justify-between gap-2 border-l-2 pl-3 text-[12px] leading-4',
        tint === 'before' ? 'border-l-bad' : 'border-l-ok',
      )}
    >
      <span className={cx('font-semibold', tint === 'before' ? 'text-bad-text' : 'text-ok')}>
        {tint === 'before' ? `− ${label}` : `+ ${label}`}
      </span>
      <div className="flex flex-wrap items-center gap-2">
        {header.object && (
          <span className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] text-muted">
            {header.object}
          </span>
        )}
        {verdict ? <Badge tone="neutral">{t(verdict)}</Badge> : header.status && (
          <Badge tone="neutral">
            {t(`table.values.${header.status}`, { defaultValue: header.status })}
          </Badge>
        )}
        {header.review && <span>{t(`doc.cover.review.${header.review}`, { defaultValue: header.review })}</span>}
        {header.gap_count !== undefined && <span>{t('detail.evidenceGaps')} {header.gap_count}</span>}
        {header.impact && <span className="basis-full">{t('diff.impact')} · {header.impact}</span>}
        {(header.badges ?? []).map((badge, idx) => (
          <span
            key={`${badge.ref}-${badge.pick}-${idx}`}
            className="inline-flex items-center gap-1.5 text-[12px] text-muted tabular-nums lining-nums"
          >
            <span className="text-dim">{resolveLabel(badge.label_key, badge.label) || badge.pick}</span>
            <span className="font-semibold text-fg">
              {badge.state === 'missing' ? '—' : formatMetricValue(badge.value, badge.unit)}
            </span>
          </span>
        ))}
      </div>
    </div>
  );
}

function HeaderDiffSection({
  header,
  from,
  to,
  previousIssue,
  viewMode,
}: {
  header: HeaderDiff;
  from: number;
  to: number;
  previousIssue: boolean;
  viewMode: DiffViewMode;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const beforeLabel = previousIssue ? t('diff.previousIssue') : t('diff.beforeLabel', { version: from });
  const afterLabel = previousIssue ? t('diff.currentIssue') : t('diff.afterLabel', { version: to });

  const deltas = useMemo(
    () => extractHeaderMetricDeltas(header, resolveLabel),
    [header, resolveLabel],
  );

  const beforeTitle = resolveLabel(header.before.title_key, header.before.title);
  const afterTitle = resolveLabel(header.after.title_key, header.after.title);
  const beforeSummary = resolveLabel(header.before.summary_key, header.before.summary);
  const afterSummary = resolveLabel(header.after.summary_key, header.after.summary);

  const titleSegments = useMemo(
    () => diffSentences(beforeTitle, afterTitle),
    [beforeTitle, afterTitle],
  );
  const summarySegments = useMemo(
    () => diffSentences(beforeSummary, afterSummary),
    [beforeSummary, afterSummary],
  );
  const pointItems = useMemo(
    () => diffPointList(header.before.points, header.after.points),
    [header.before.points, header.after.points],
  );

  const titleChanged = hasSentenceChanges(titleSegments);
  const summaryChanged = hasSentenceChanges(summarySegments);
  const pointsChanged = pointItems.some(p => p.kind !== 'equal');
  const metaChanged =
    (header.before.object ?? '') !== (header.after.object ?? '') ||
    header.before.status !== header.after.status ||
    header.before.review !== header.after.review ||
    header.before.verdict !== header.after.verdict ||
    header.before.impact !== header.after.impact ||
    header.before.gap_count !== header.after.gap_count ||
    (header.before.badges?.length ?? 0) > 0 ||
    (header.after.badges?.length ?? 0) > 0;

  return (
    <section id="change-" tabIndex={-1} className="scroll-mt-4 overflow-hidden rounded-lg border border-line border-l-[3px] border-l-warn bg-panel">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2.5">
        <div className="flex items-center gap-2">
          <h2 className="m-0 text-[14px] font-semibold leading-5 text-fg">{t('diff.headerTitle')}</h2>
          <Badge tone="warn">{`${changeBadgeMarker.changed} ${t('diff.badges.changed')}`}</Badge>
        </div>
      </div>

      <DeltaPillStrip deltas={deltas} />

      <div className="space-y-4 p-4">
        {metaChanged && (
          <div className={cx('grid gap-3', viewMode === 'side-by-side' ? 'grid-cols-1 lg:grid-cols-2' : 'grid-cols-1')}>
            <HeaderMetaRow header={header.before} label={beforeLabel} tint="before" />
            <HeaderMetaRow header={header.after} label={afterLabel} tint="after" />
          </div>
        )}

        {(titleChanged || (!summaryChanged && !pointsChanged && (beforeTitle || afterTitle))) && (
          <div className="space-y-1.5">
            <p className="m-0 text-[12px] font-medium leading-4 text-dim">{t('diff.fieldTitle')}</p>
            {viewMode === 'unified' ? (
              <p className="m-0 break-words text-[14px] font-semibold leading-6 text-fg">
                <SentenceDiffInline segments={titleSegments} />
              </p>
            ) : (
              <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                <p className="m-0 break-words border-l-2 border-l-bad pl-3 text-[14px] font-semibold leading-6">
                  <SentenceDiffSide segments={titleSegments} side="before" />
                </p>
                <p className="m-0 break-words border-l-2 border-l-ok pl-3 text-[14px] font-semibold leading-6">
                  <SentenceDiffSide segments={titleSegments} side="after" />
                </p>
              </div>
            )}
          </div>
        )}

        {(summaryChanged || (beforeSummary || afterSummary)) && (
          <div className="space-y-1.5">
            <p className="m-0 text-[12px] font-medium leading-4 text-dim">{t('diff.fieldSummary')}</p>
            {viewMode === 'unified' ? (
              <p className="m-0 break-words text-[14px] leading-[22px]">
                <SentenceDiffInline segments={summarySegments} />
              </p>
            ) : (
              <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                <p className="m-0 break-words border-l-2 border-l-bad pl-3 text-[14px] leading-[22px]">
                  <SentenceDiffSide segments={summarySegments} side="before" />
                </p>
                <p className="m-0 break-words border-l-2 border-l-ok pl-3 text-[14px] leading-[22px]">
                  <SentenceDiffSide segments={summarySegments} side="after" />
                </p>
              </div>
            )}
          </div>
        )}

        {(pointsChanged || pointItems.length > 0) && (
          <div className="space-y-1.5">
            <p className="m-0 text-[12px] font-medium leading-4 text-dim">{t('diff.fieldPoints')}</p>
            <PointListDiffView
              items={pointItems}
              viewMode={viewMode}
              beforeLabel={beforeLabel}
              afterLabel={afterLabel}
            />
          </div>
        )}
      </div>
    </section>
  );
}

function MovedOnlyBlockRow({
  change,
  heading,
  typeLabel,
  movedPos,
  localizedBlock,
}: {
  change: BlockChange;
  heading: string;
  typeLabel: string;
  movedPos: string | null;
  localizedBlock: ResolvedBlock | undefined;
}) {
  const { t } = useTranslation('reports');
  const [open, setOpen] = useState(false);

  return (
    <section className="overflow-hidden rounded-lg border border-line border-l-[3px] border-l-info bg-panel">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(v => !v)}
        className="motion-fast flex w-full flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-left transition-colors hover:bg-panel-2/40"
      >
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <ChevronRight
            size={14}
            aria-hidden
            className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')}
          />
          <span className="truncate text-[14px] font-semibold leading-5 text-fg">{heading}</span>
          {typeLabel !== heading && (
            <span className="text-[12px] leading-4 text-dim">{typeLabel}</span>
          )}
          <span className="text-[12px] leading-4 text-muted">{t('diff.movedOnlyNote')}</span>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <Badge tone="info">{`${changeBadgeMarker.moved} ${t('diff.badges.moved')}`}</Badge>
          {movedPos && (
            <span className="inline-flex items-center gap-1 text-[12px] font-medium text-info tabular-nums lining-nums">
              <MoveVertical size={12} aria-hidden />
              {movedPos}
            </span>
          )}
        </div>
      </button>

      {localizedBlock && (
        <Expand open={open} id={`moved-block-${change.key}`}>
          <div className="border-t border-line p-4">
            <PageBlockCard block={localizedBlock} staticMode compact spanCols={12} />
          </div>
        </Expand>
      )}
    </section>
  );
}

function UnchangedBlockRow({ block }: { block: ResolvedBlock }) {
  const { t } = useTranslation('reports');
  const [open, setOpen] = useState(false);
  const heading = block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type });
  const typeLabel = t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type });

  return (
    <div className="border-t border-line">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(v => !v)}
        className="motion-fast flex w-full items-center justify-between gap-2 px-4 py-2 text-left transition-colors hover:bg-panel-2/35"
      >
        <span className="flex min-w-0 items-center gap-2">
          <ChevronRight
            size={13}
            aria-hidden
            className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')}
          />
          <span className="truncate text-[13px] font-medium leading-5 text-fg">{heading}</span>
          {typeLabel !== heading && (
            <span className="shrink-0 text-[12px] leading-4 text-dim">{typeLabel}</span>
          )}
        </span>
        <span className="shrink-0 text-[12px] leading-4 text-dim">
          {open ? t('blocks.collapse') : t('diff.expandBlock')}
        </span>
      </button>
      <Expand open={open} id={`unchanged-block-${block.key}`}>
        <div className="border-t border-line bg-bg/35 p-4">
          <PageBlockCard block={block} staticMode compact spanCols={12} />
        </div>
      </Expand>
    </div>
  );
}

function UnchangedBlocksSection({
  blocks,
  timezone,
}: {
  blocks: ResolvedBlock[];
  timezone: string | undefined;
}) {
  const { t } = useTranslation('reports');
  const [expanded, setExpanded] = useState(false);
  const renderContextValue = useMemo(
    () => ({ sources: new Map(), timezone, staticMode: true }),
    [timezone],
  );

  if (blocks.length === 0) return null;

  const previewTitles = blocks
    .slice(0, 4)
    .map(b => b.title || t(`blocks.defaultTitle.${b.type}`, { defaultValue: b.type }))
    .join(' · ');

  return (
    <section className="overflow-hidden rounded-lg border border-line bg-panel">
      <button
        type="button"
        aria-expanded={expanded}
        onClick={() => setExpanded(v => !v)}
        className="motion-fast flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors hover:bg-panel-2/40"
      >
        <div className="flex min-w-0 items-center gap-2">
          <ChevronRight
            size={14}
            aria-hidden
            className={cx('motion-base shrink-0 text-dim transition-transform', expanded && 'rotate-90')}
          />
          <span className="shrink-0 text-[13px] font-medium leading-5 text-muted">
            {t('diff.unchangedSummary', { count: blocks.length })}
          </span>
          {!expanded && (
            <span className="min-w-0 truncate text-[12px] leading-4 text-dim">
              {previewTitles}
              {blocks.length > 4 ? ` +${blocks.length - 4}` : ''}
            </span>
          )}
        </div>
        <span className="shrink-0 text-[12px] font-medium leading-4 text-muted">
          {expanded ? t('blocks.collapse') : t('diff.showUnchanged')}
        </span>
      </button>

      <Expand open={expanded} id="diff-unchanged-blocks">
        <PageRenderContext.Provider value={renderContextValue}>
          <div>
            {blocks.map(block => (
              <UnchangedBlockRow key={block.key} block={block} />
            ))}
          </div>
        </PageRenderContext.Provider>
      </Expand>
    </section>
  );
}

function BlockDiffCard({
  change,
  from,
  to,
  previousIssue,
  viewMode,
  timezone,
}: {
  change: BlockChange;
  from: number;
  to: number;
  previousIssue: boolean;
  viewMode: DiffViewMode;
  timezone: string | undefined;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const beforeLabel = previousIssue ? t('diff.previousIssue') : t('diff.beforeLabel', { version: from });
  const afterLabel = previousIssue ? t('diff.currentIssue') : t('diff.afterLabel', { version: to });

  const localizedBefore = useMemo(() => {
    if (!change.before) return undefined;
    return localizeSnapshotBlocks([change.before], undefined, resolveLabel, t)[0];
  }, [change.before, resolveLabel, t]);

  const localizedAfter = useMemo(() => {
    if (!change.after) return undefined;
    return localizeSnapshotBlocks([change.after], undefined, resolveLabel, t)[0];
  }, [change.after, resolveLabel, t]);

  const deltas = useMemo(() => {
    if (!localizedBefore || !localizedAfter || !change.changes.includes('changed')) return [];
    return extractBlockMetricDeltas(localizedBefore, localizedAfter, resolveLabel, t);
  }, [change.changes, localizedAfter, localizedBefore, resolveLabel, t]);

  const sample: ResolvedBlock | undefined = localizedAfter ?? localizedBefore;
  const heading =
    sample?.title ||
    (sample ? t(`blocks.defaultTitle.${sample.type}`, { defaultValue: sample.type }) : change.key);
  const typeLabel = sample
    ? t(`blocks.defaultTitle.${sample.type}`, { defaultValue: sample.type })
    : '';
  const primary = primaryChangeKind(change.changes);
  const movedPos =
    change.before_index !== undefined && change.after_index !== undefined
      ? t('diff.movedFromTo', { from: change.before_index + 1, to: change.after_index + 1 })
      : null;

  const renderContextValue = useMemo(
    () => ({ sources: new Map(), timezone, staticMode: true }),
    [timezone],
  );

  if (isMovedOnlyChange(change)) {
    return (
      <PageRenderContext.Provider value={renderContextValue}>
        <MovedOnlyBlockRow
          change={change}
          heading={heading}
          typeLabel={typeLabel}
          movedPos={movedPos}
          localizedBlock={localizedAfter ?? localizedBefore}
        />
      </PageRenderContext.Provider>
    );
  }

  const isChangedText =
    change.changes.includes('changed') &&
    localizedBefore?.type === 'text' &&
    localizedAfter?.type === 'text';
  const isChangedCallout =
    change.changes.includes('changed') &&
    localizedBefore?.type === 'callout' &&
    localizedAfter?.type === 'callout';

  const beforeTextBody = isChangedText ? ((localizedBefore.data as TextBlockData | undefined)?.body ?? '') : '';
  const afterTextBody = isChangedText ? ((localizedAfter.data as TextBlockData | undefined)?.body ?? '') : '';
  const calloutPointItems = isChangedCallout
    ? diffPointList(
        (localizedBefore.data as CalloutBlockData | undefined)?.points,
        (localizedAfter.data as CalloutBlockData | undefined)?.points,
      )
    : [];

  return (
    <section
      className={cx(
        'overflow-hidden rounded-lg border border-line bg-panel',
        changeStripeClass[primary],
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2.5">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <h2 className="m-0 min-w-0 text-[14px] font-semibold leading-5 text-fg [overflow-wrap:anywhere]">
            {localizedBefore && localizedAfter && localizedBefore.title !== localizedAfter.title ? (
              <>
                <del className="text-bad-text">{localizedBefore.title || typeLabel}</del>
                <ArrowRight className="mx-1.5 inline text-dim" size={14} aria-hidden />
                <ins className="text-ok no-underline">{heading}</ins>
              </>
            ) : heading}
          </h2>
          {typeLabel && typeLabel !== heading && (
            <span className="text-[12px] leading-4 text-dim">{typeLabel}</span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          {change.changes.map(kind => (
            <Badge key={kind} tone={changeBadgeTone[kind]}>
              {`${changeBadgeMarker[kind]} ${t(`diff.badges.${kind}`)}`}
            </Badge>
          ))}
          {movedPos && (
            <span className="inline-flex items-center gap-1 text-[12px] font-medium text-info tabular-nums lining-nums">
              <MoveVertical size={12} aria-hidden />
              {movedPos}
            </span>
          )}
        </div>
      </div>

      <DeltaPillStrip deltas={deltas} />

      <PageRenderContext.Provider value={renderContextValue}>
        {isChangedText && (beforeTextBody || afterTextBody) ? (
          <div className="p-4">
            <TextBodyDiffView
              beforeBody={beforeTextBody}
              afterBody={afterTextBody}
              viewMode={viewMode}
              beforeLabel={beforeLabel}
              afterLabel={afterLabel}
            />
          </div>
        ) : isChangedCallout && calloutPointItems.length > 0 ? (
          <div className="p-4">
            <PointListDiffView
              items={calloutPointItems}
              viewMode={viewMode}
              beforeLabel={beforeLabel}
              afterLabel={afterLabel}
            />
          </div>
        ) : viewMode === 'side-by-side' ? (
          localizedBefore && localizedAfter ? (
            <div className="grid grid-cols-1 gap-4 p-4 xl:grid-cols-2">
              <div className="flex min-w-0 flex-col gap-2 border-l-2 border-l-bad pl-3">
                <div className="flex items-center justify-between text-[12px] leading-4">
                  <span className="font-semibold text-bad-text">{`− ${beforeLabel}`}</span>
                  {change.before_index !== undefined && (
                    <span className="text-dim tabular-nums lining-nums">#{change.before_index + 1}</span>
                  )}
                </div>
                <div className="min-w-0">
                  <PageBlockCard block={localizedBefore} staticMode compact spanCols={12} />
                </div>
              </div>

              <div className="flex min-w-0 flex-col gap-2 border-l-2 border-l-ok pl-3">
                <div className="flex items-center justify-between text-[12px] leading-4">
                  <span className="font-semibold text-ok">{`+ ${afterLabel}`}</span>
                  {change.after_index !== undefined && (
                    <span className="text-dim tabular-nums lining-nums">#{change.after_index + 1}</span>
                  )}
                </div>
                <div className="min-w-0">
                  <PageBlockCard block={localizedAfter} staticMode compact spanCols={12} />
                </div>
              </div>
            </div>
          ) : (
            <div className="p-4">
              {localizedBefore && (
                <div className="flex min-w-0 flex-col gap-2 border-l-2 border-l-bad pl-3">
                  <div className="flex items-center justify-between text-[12px] leading-4">
                    <span className="font-semibold text-bad-text">{`− ${beforeLabel}`}</span>
                    {change.before_index !== undefined && (
                      <span className="text-dim tabular-nums lining-nums">#{change.before_index + 1}</span>
                    )}
                  </div>
                  <div className="min-w-0">
                    <PageBlockCard block={localizedBefore} staticMode compact spanCols={12} />
                  </div>
                </div>
              )}
              {localizedAfter && (
                <div className="flex min-w-0 flex-col gap-2 border-l-2 border-l-ok pl-3">
                  <div className="flex items-center justify-between text-[12px] leading-4">
                    <span className="font-semibold text-ok">{`+ ${afterLabel}`}</span>
                    {change.after_index !== undefined && (
                      <span className="text-dim tabular-nums lining-nums">#{change.after_index + 1}</span>
                    )}
                  </div>
                  <div className="min-w-0">
                    <PageBlockCard block={localizedAfter} staticMode compact spanCols={12} />
                  </div>
                </div>
              )}
            </div>
          )
        ) : (
          <div className="flex flex-col gap-4 p-4">
            {localizedBefore && (
              <div className="flex flex-col gap-2 border-l-2 border-l-bad pl-3">
                <span className="text-[12px] font-semibold leading-4 text-bad-text">
                  {`− ${beforeLabel}`}
                </span>
                <PageBlockCard block={localizedBefore} staticMode compact spanCols={12} />
              </div>
            )}
            {localizedAfter && (
              <div className="flex flex-col gap-2 border-l-2 border-l-ok pl-3">
                <span className="text-[12px] font-semibold leading-4 text-ok">
                  {`+ ${afterLabel}`}
                </span>
                <PageBlockCard block={localizedAfter} staticMode compact spanCols={12} />
              </div>
            )}
          </div>
        )}
      </PageRenderContext.Provider>
    </section>
  );
}

/** The diff endpoint has already removed anything hidden on either side. */
function ChangeOverview({ diff, changes, pageId, previousIssue, showHeader }: {
  diff: VersionDiff;
  changes: BlockChange[];
  pageId: number;
  previousIssue: boolean;
  showHeader: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { state } = useLocation();
  const { from, to } = diff;
  const back = { ...state, returnDiff: { id: pageId, from, to, previous: previousIssue } };
  const before = previousIssue ? diff.before_path : `/reports/${pageId}/v/${from}`;
  const after = previousIssue ? diff.after_path : `/reports/${pageId}/v/${to}`;
  const rows = changes.map(change => {
    const block = change.after ?? change.before;
    const title = block && (resolveLabel(block.title_key, block.title, block.title_params) ||
      t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type }));
    return {
      key: change.key, title: title || change.key,
      kinds: change.changes.map(kind => t(`diff.badges.${kind}`)).join(' · '),
      before: !!change.before, after: !!change.after,
    };
  });
  if (showHeader && diff.header) {
    const { before: left, after: right } = diff.header;
    const fields = [
      (left.title !== right.title || left.title_key !== right.title_key) && t('diff.fieldTitle'),
      (left.summary !== right.summary || left.summary_key !== right.summary_key) && t('diff.fieldSummary'),
      (left.status !== right.status || left.verdict !== right.verdict || left.review !== right.review) && t('diff.review'),
      left.impact !== right.impact && t('diff.impact'),
      left.gap_count !== right.gap_count && t('detail.evidenceGaps'),
    ].filter(Boolean);
    rows.unshift({ key: '', title: fields.join(' · ') || t('diff.headerTitle'), kinds: t('diff.badges.changed'), before: true, after: true });
  }
  if (!rows.length) return null;
  return (
    <nav aria-label={t('diff.overview')} className="border-y border-line py-2 text-[13px]">
      <h2 className="my-1 text-sm font-semibold">{t('diff.overview')}</h2>
      <ul className="m-0 max-h-60 list-none divide-y divide-line overflow-y-auto p-0">
        {rows.map(row => {
          const suffix = row.key ? `?block=${encodeURIComponent(row.key)}` : '';
          const jump = () => {
            const target = document.getElementById(`change-${row.key}`);
            target?.focus({ preventScroll: true });
            target?.scrollIntoView({ block: 'start' });
          };
          return (
            <li key={row.key} className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 py-1">
              <button type="button" onClick={jump}
                className="flex min-h-8 min-w-0 flex-1 basis-48 items-center gap-x-2 text-start hover:text-accent-fg focus-visible:outline-accent-fg">
                <span className="shrink-0 text-xs text-muted">{row.kinds}</span>
                <span className="min-w-0 text-balance font-medium">{row.title}</span>
                <ChevronRight size={13} aria-hidden className="shrink-0 text-dim" />
              </button>
              <span className="ms-auto flex flex-wrap gap-x-4 text-xs font-medium text-accent-fg">
                {row.before && before && <Link className="py-2 hover:underline" to={before + suffix} state={back}
                  aria-label={`${previousIssue ? t('diff.previousIssue') : t('diff.original', { version: from })} · ${row.title}`}>
                  {previousIssue ? t('diff.previousIssue') : t('diff.original', { version: from })}
                </Link>}
                {row.after && after && <Link className="py-2 hover:underline" to={after + suffix} state={back}
                  aria-label={`${previousIssue ? t('diff.currentIssue') : t('diff.original', { version: to })} · ${row.title}`}>
                  {previousIssue ? t('diff.currentIssue') : t('diff.original', { version: to })}
                </Link>}
              </span>
            </li>
          );
        })}
      </ul>
    </nav>
  );
}

function DiffSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="space-y-4">
      <div aria-hidden className="ui-skeleton h-32 rounded-lg border border-line bg-panel" />
      <div aria-hidden className="ui-skeleton h-56 rounded-lg border border-line bg-panel" />
    </div>
  );
}

export function ReportDiffPage() {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const timezone = useTimezone();
  const { state } = useLocation();
  const { id: rawId } = useParams<{ id: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const previousIssue = searchParams.get('previous') === '1';
  const [viewMode, setViewMode] = useState<DiffViewMode>('side-by-side');
  const [changeFilter, setChangeFilter] = useState<ChangeFilter>('all');

  const rawFrom = searchParams.get('from');
  const rawTo = searchParams.get('to');
  const parsedFrom = positiveId(rawFrom);
  const parsedTo = positiveId(rawTo);
  const invalidPair = !previousIssue && ((rawFrom !== null && !parsedFrom) || (rawTo !== null && !parsedTo));
  const pageId = invalidPair ? null : positiveId(rawId);
  const detail = usePageDetail(pageId, null);
  const page = detail.isSuccess ? detail.data : undefined;

  useEffect(() => {
    if (previousIssue || !page || page.current_version < 2) return;
    if (parsedFrom !== null && parsedTo !== null) return;
    const defaultFrom = parsedFrom ?? Math.max(1, page.current_version - 1);
    const defaultTo = parsedTo ?? page.current_version;
    setSearchParams(
      prev => {
        const next = new URLSearchParams(prev);
        next.set('from', String(defaultFrom));
        next.set('to', String(defaultTo));
        return next;
      },
      { replace: true, state },
    );
  }, [page, parsedFrom, parsedTo, previousIssue, setSearchParams, state]);

  const fromVersion = parsedFrom ?? (page && page.current_version >= 2 ? page.current_version - 1 : null);
  const toVersion = parsedTo ?? (page && page.current_version >= 2 ? page.current_version : null);

  const diffQuery = usePageDiff(page ? pageId : null, fromVersion, toVersion, previousIssue);
  const diff = page && diffQuery.isSuccess ? diffQuery.data : undefined;
  const needTargetFetch =
    !!diff && !diff.partial && !isEmptyDiff(diff) && !previousIssue && !page?.partial &&
    toVersion !== null &&
    page !== undefined &&
    toVersion !== page.current_version;
  const targetDetail = usePageDetail(pageId, toVersion, needTargetFetch);
  // A missing diff entry can also mean a source was filtered in one revision.
  const target = needTargetFetch ? (targetDetail.isSuccess ? targetDetail.data : undefined) : page;
  const targetSnapshot = !target?.partial && target?.version === diff?.to ? target?.snapshot : undefined;

  const setPair = (nextFrom: number | null, nextTo: number | null) => {
    setSearchParams(
      prev => {
        const next = new URLSearchParams(prev);
        if (nextFrom !== null) next.set('from', String(nextFrom));
        if (nextTo !== null) next.set('to', String(nextTo));
        return next;
      },
      { replace: true, state },
    );
  };

  useEffect(() => setChangeFilter('all'), [pageId, fromVersion, toVersion, previousIssue]);
  const counts = useMemo(() => {
    const c: Record<BlockChangeKind, number> = { added: 0, removed: 0, changed: diff?.header ? 1 : 0, moved: 0 };
    for (const b of diff?.blocks ?? []) {
      for (const kind of b.changes) c[kind] += 1;
    }
    return c;
  }, [diff]);

  const activeCategories = (Object.keys(counts) as BlockChangeKind[]).filter(k => counts[k] > 0).length;
  const filteredBlocks = useMemo(() => {
    if (!diff) return [];
    if (changeFilter === 'all') return diff.blocks;
    return diff.blocks.filter(b => b.changes.includes(changeFilter));
  }, [changeFilter, diff]);

  const unchangedBlocks = useMemo(() => {
    if (!diff || diff.partial || !targetSnapshot?.blocks || isEmptyDiff(diff)) return [];
    const rawUnchanged = collectUnchangedBlocks(diff.blocks, targetSnapshot.blocks);
    return localizeSnapshotBlocks(rawUnchanged, targetSnapshot.warnings, resolveLabel, t);
  }, [diff, targetSnapshot, resolveLabel, t]);

  if (pageId === null) {
    return (
      <Page>
        <PageHeader
          title={t('detail.invalidTitle')}
          actions={
            <Link to={{ pathname: '/reports', search: state?.gallerySearch }} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              <ArrowLeft size={13} aria-hidden />
              {t('detail.backToGallery')}
            </Link>
          }
        />
        <EmptyState title={t('detail.invalidTitle')}>{t('detail.invalidHint')}</EmptyState>
      </Page>
    );
  }

  const titleSource = diff?.header?.after ?? target ?? page;
  const pageTitle = (titleSource && 'display_title' in titleSource && titleSource.display_title) ||
    resolveLabel(titleSource?.title_key, titleSource?.title) || t('detail.loadingTitle', { id: pageId });

  // The comparison target can be the latest version even when the reader came from an older one.
  const backVersion = Number.isSafeInteger(state?.reportVersion) && state.reportVersion > 0
    ? state.reportVersion
    : !previousIssue ? toVersion : null;
  const backTarget = backVersion ? `/reports/${pageId}/v/${backVersion}` : `/reports/${pageId}`;

  const isVersionUnavailable =
    diffQuery.error instanceof ApiError && diffQuery.error.code === 'pages.version_unavailable';
  const isPreviousIssueUnavailable =
    diffQuery.error instanceof ApiError && diffQuery.error.code === 'pages.previous_issue_unavailable';
  const isPage404 =
    (detail.error instanceof ApiError && detail.error.status === 404) ||
    (diffQuery.error instanceof ApiError &&
      diffQuery.error.status === 404 &&
      !isVersionUnavailable &&
      !isPreviousIssueUnavailable);

  return (
    <Page className="[overflow-wrap:anywhere]">
      <header className="flex flex-col gap-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Link
            to={backTarget} state={state}
            className="motion-fast inline-flex items-center gap-1.5 text-[12px] font-medium leading-4 text-muted transition-colors hover:text-fg"
          >
            <ArrowLeft size={13} aria-hidden />
            <span>{t('diff.backToReport')}</span>
          </Link>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="m-0 min-w-0 [overflow-wrap:anywhere] text-[22px] font-semibold leading-[30px] tracking-tight text-fg">
            {pageTitle}
          </h1>
          <Badge tone="accent">
            <span className="inline-flex items-center gap-1">
              <GitCompare size={12} aria-hidden />
              {t(previousIssue ? 'diff.comparePreviousIssue' : 'diff.title')}
            </span>
          </Badge>
        </div>
      </header>

      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-panel px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          {previousIssue && diff?.before_path && diff.after_path && (
            <>
              <Link to={diff.before_path} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                {t('diff.previousIssue')}{' '}
                <span className="text-dim tabular-nums lining-nums">v{diff.from}</span>
              </Link>
              <Link to={diff.after_path} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                {t('diff.currentIssue')}{' '}
                <span className="text-dim tabular-nums lining-nums">v{diff.to}</span>
              </Link>
            </>
          )}
          {!previousIssue && fromVersion !== null && toVersion !== null && page && page.current_version > 0 && (
            <>
              <div className="flex items-center gap-1.5">
                <span className="text-[12px] leading-4 text-dim">{t('diff.fromLabel')}</span>
                <div className="min-w-[8.5rem] shrink-0">
                  <ReportVersionSelect
                    latest={page.current_version}
                    value={fromVersion}
                    label={t('diff.fromLabel')}
                    className="h-8 w-auto min-w-[8.5rem] whitespace-nowrap text-xs tabular-nums"
                    onChange={v => setPair(v, toVersion)}
                  />
                </div>
              </div>

              <IconButton
                label={t('diff.swap')}
                size="md"
                onClick={() => setPair(toVersion, fromVersion)}
              >
                <ArrowLeftRight size={14} aria-hidden />
              </IconButton>

              <div className="flex items-center gap-1.5">
                <span className="text-[12px] leading-4 text-dim">{t('diff.toLabel')}</span>
                <div className="min-w-[8.5rem] shrink-0">
                  <ReportVersionSelect
                    latest={page.current_version}
                    value={toVersion}
                    label={t('diff.toLabel')}
                    className="h-8 w-auto min-w-[8.5rem] whitespace-nowrap text-xs tabular-nums"
                    onChange={v => setPair(fromVersion, v)}
                  />
                </div>
              </div>
            </>
          )}
        </div>

        <Segmented
          label={t('diff.viewMode')}
          value={viewMode}
          onChange={setViewMode}
          options={[
            { value: 'side-by-side', label: t('diff.sideBySide') },
            { value: 'unified', label: t('diff.unified') },
          ]}
        />
      </div>

      {isPage404 ? (
        <div className="rounded-lg border border-line bg-panel">
          <EmptyState
            tone="neutral"
            title={t('detail.notFoundTitle')}
            action={
              <Link to={{ pathname: '/reports', search: state?.gallerySearch }} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                <ArrowLeft size={13} aria-hidden />
                {t('detail.backToGallery')}
              </Link>
            }
          >
            {describeError(detail.error ?? diffQuery.error, t('detail.notFoundHint'))}
          </EmptyState>
        </div>
      ) : isPreviousIssueUnavailable ? (
        <div className="rounded-lg border border-line bg-panel">
          <EmptyState title={t('diff.previousIssueUnavailable')} />
        </div>
      ) : isVersionUnavailable ? (
        <div className="rounded-lg border border-warn/35 bg-warn-soft/20">
          <EmptyState
            tone="neutral"
            title={t('diff.versionUnavailableTitle')}
            action={
              <div className="flex flex-wrap items-center gap-2">
                {page && page.current_version >= 2 && (
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => setPair(page.current_version - 1, page.current_version)}
                  >
                    {t('diff.compareLatestTwo', {
                      from: page.current_version - 1,
                      to: page.current_version,
                    })}
                  </Button>
                )}
                <Link to={`/reports/${pageId}`} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                  {t('detail.backToLatest')}
                </Link>
              </div>
            }
          >
            {t('diff.versionUnavailableHint')}
          </EmptyState>
        </div>
      ) : !previousIssue && page && page.current_version < 2 && (fromVersion === null || toVersion === null || fromVersion === toVersion) ? (
        <div className="rounded-lg border border-line bg-panel">
          <EmptyState
            title={t('diff.singleVersionNotice')}
            action={
              <Link to={`/reports/${pageId}`} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                {t('diff.backToReport')}
              </Link>
            }
          />
        </div>
      ) : !previousIssue && fromVersion !== null && toVersion !== null && fromVersion === toVersion ? (
        <div className="rounded-lg border border-line bg-panel">
          <EmptyState
            title={t('diff.sameVersionNotice', { version: fromVersion })}
            action={
              page && page.current_version >= 2 ? (
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => setPair(page.current_version - 1, page.current_version)}
                >
                  {t('diff.compareLatestTwo', {
                    from: page.current_version - 1,
                    to: page.current_version,
                  })}
                </Button>
              ) : undefined
            }
          >
            {t('diff.identicalVersionsHint')}
          </EmptyState>
        </div>
      ) : detail.isPending || (!detail.isError && diffQuery.isPending) ? (
        <DiffSkeleton label={t('common:loading')} />
      ) : detail.isError || diffQuery.isError ? (
        <div className="rounded-lg border border-line bg-panel">
          <EmptyState
            tone="bad"
            title={t('diff.loadFailed')}
            action={
              <Button size="sm" variant="primary" onClick={() => void (detail.isError ? detail : diffQuery).refetch()}>
                {t('gallery.retry')}
              </Button>
            }
          >
            {describeError(detail.error ?? diffQuery.error, t('detail.notFoundHint'))}
          </EmptyState>
        </div>
      ) : !diff ? null : diff.partial && isEmptyDiff(diff) ? (
        <EmptyState title={t('diff.noVisibleChanges')}>{t('diff.partial')}</EmptyState>
      ) : isEmptyDiff(diff) ? (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line border-l-[3px] border-l-ok bg-panel px-4 py-4">
          <div className="flex items-start gap-2.5">
            <CheckCircle2 size={18} aria-hidden className="mt-0.5 shrink-0 text-ok" />
            <div>
              <p className="m-0 text-[14px] font-semibold leading-5 text-fg">
                {previousIssue ? t('diff.noIssueChanges') : t('diff.noChangesTitle', { from: diff.from, to: diff.to })}
              </p>
              <p className="m-0 mt-1 text-[13px] leading-5 text-muted">{t('diff.noChangesHint')}</p>
            </div>
          </div>
          <Link to={backTarget} state={state} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
            <ArrowLeft size={13} aria-hidden />
            {t('diff.backToReport')}
          </Link>
        </div>
      ) : (
        <div className="space-y-4">
          {diff.partial && <p role="status" className="m-0 text-[13px] text-muted">{t('diff.partial')}</p>}
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-1.5">
              {counts.added > 0 && <Badge tone="ok">{t('diff.summary.added', { count: counts.added })}</Badge>}
              {counts.removed > 0 && <Badge tone="bad">{t('diff.summary.removed', { count: counts.removed })}</Badge>}
              {counts.changed > 0 && <Badge tone="warn">{t('diff.summary.changed', { count: counts.changed })}</Badge>}
              {counts.moved > 0 && <Badge tone="info">{t('diff.summary.moved', { count: counts.moved })}</Badge>}
              {unchangedBlocks.length > 0 && (
                <Badge tone="neutral">{t('diff.unchangedBadge', { count: unchangedBlocks.length })}</Badge>
              )}
            </div>

            {activeCategories > 1 && (
              <ToggleChips
                single
                aria-label={t('diff.filterAll')}
                value={[changeFilter]}
                onChange={vals => {
                  const next = (vals[0] as ChangeFilter | undefined) ?? 'all';
                  setChangeFilter(next);
                }}
                options={[
                  { value: 'all', label: t('diff.filterAll') },
                  ...(counts.added > 0 ? [{ value: 'added', label: t('diff.badges.added') }] : []),
                  ...(counts.removed > 0 ? [{ value: 'removed', label: t('diff.badges.removed') }] : []),
                  ...(counts.changed > 0 ? [{ value: 'changed', label: t('diff.badges.changed') }] : []),
                  ...(counts.moved > 0 ? [{ value: 'moved', label: t('diff.badges.moved') }] : []),
                ]}
              />
            )}
          </div>

          <ChangeOverview diff={diff} changes={filteredBlocks} pageId={pageId} previousIssue={previousIssue}
            showHeader={changeFilter === 'all' || changeFilter === 'changed'} />
          {diff.header && (changeFilter === 'all' || changeFilter === 'changed') && (
            <HeaderDiffSection
              header={diff.header}
              from={diff.from}
              to={diff.to}
              previousIssue={previousIssue}
              viewMode={viewMode}
            />
          )}

          {filteredBlocks.length === 0 ? (
            diff.header && (changeFilter === 'all' || changeFilter === 'changed') ? null : (
              <div className="rounded-lg border border-line bg-panel">
                <EmptyState title={t('diff.emptyFiltered')} />
              </div>
            )
          ) : (
            <div className="space-y-4">
              {filteredBlocks.map(change => (
                <div key={change.key} id={`change-${change.key}`} tabIndex={-1} className="scroll-mt-4 rounded-lg">
                  <BlockDiffCard
                    change={change}
                    from={diff.from}
                    to={diff.to}
                    previousIssue={previousIssue}
                    viewMode={viewMode}
                    timezone={timezone}
                  />
                </div>
              ))}
            </div>
          )}

          {changeFilter === 'all' && unchangedBlocks.length > 0 && (
            <UnchangedBlocksSection blocks={unchangedBlocks} timezone={timezone} />
          )}
        </div>
      )}
    </Page>
  );
}
