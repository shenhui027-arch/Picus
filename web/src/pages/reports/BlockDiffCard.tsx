import { ArrowDownRight, ArrowRight, ArrowUpRight, ChevronRight, Minus, MoveVertical, Plus } from 'lucide-react';
import { hashKey } from '@tanstack/react-query';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { dayKey, formatClock } from '../../lib/format';
import { Badge, Expand, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { localizeSnapshotBlocks, PageBlockCard } from './blocks/PageView';
import { PageRenderContext, usePageRenderContext } from './blocks/RichText';
import { extractBlockMetricDeltas, isMovedOnlyChange, type MetricDelta, type MetricDeltaTone } from './diffMetrics';
import { diffPointList } from './diffText';
import { chartWindow } from './format';
import { usePageLabels } from './labels';
import type { BlockChange, BlockChangeKind, CalloutBlockData, ChartBlockData, DiffBlock, ResolvedBlock, TableBlockData, TextBlockData } from './types';
import { type DiffViewMode, PointListDiffView, TextBodyDiffView } from './DiffTextViews';

const changeBadgeTone: Record<BlockChangeKind, Tone> = {
  added: 'ok',
  removed: 'bad',
  changed: 'warn',
  moved: 'info',
};

export const changeBadgeMarker: Record<BlockChangeKind, string> = {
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

export function DeltaPillStrip({ deltas }: { deltas: MetricDelta[] }) {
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

// Both sides can use the same display ref with different evidence. Keep their
// sources separate, including legacy displays whose verification is unknown.
function DiffPanel({ block }: { block: DiffBlock }) {
  const context = usePageRenderContext();
  const card = <PageBlockCard block={block} staticMode compact spanCols={12} />;
  const ref = block.refs?.find(id => id.startsWith('display:'));
  if (!ref) return card;
  const sources = new Map([[ref, { kind: 'show_ui', meta: { provenance: block.provenance } }]]);
  return <PageRenderContext.Provider value={{ ...context, sources }}>{card}</PageRenderContext.Provider>;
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
            <DiffPanel block={localizedBlock} />
          </div>
        </Expand>
      )}
    </section>
  );
}

// The title, caption and width have their own diff. Rendering identical panels
// below it would imply that the underlying observations changed too.
function contentKey(block: ResolvedBlock) {
  return hashKey([{
    ...block, title: undefined, title_key: undefined, title_params: undefined, width: undefined, takeaway: undefined,
    interpolations: (block.interpolations ?? []).filter(i => i.at !== 'takeaway' && i.at !== 'title'),
  }]);
}

function rowOrderChanged(before: TableBlockData, after: TableBlockData) {
  if (!before.rows?.length || before.rows.length !== after.rows?.length) return false;
  const left = before.rows.map(row => hashKey([row]));
  const right = after.rows.map(row => hashKey([row]));
  if (left.every((row, i) => row === right[i])) return false;
  left.sort();
  right.sort();
  return left.every((row, i) => row === right[i]);
}

function DisplayChanges({ before, after, timezone }: { before: ResolvedBlock; after: ResolvedBlock; timezone?: string }) {
  const { t } = useTranslation('reports');
  const { t: assistant } = useTranslation('assistant');
  const changes: [string, string, string][] = [];
  if (before.width !== after.width) {
    const width = (b: ResolvedBlock) => assistant('revision.widths.' + b.width, { defaultValue: b.width || '—' });
    changes.push([t('diff.layoutChange'), width(before), width(after)]);
  }
  if (before.type === 'chart' && after.type === 'chart' && before.data && after.data) {
    const left = before.data as ChartBlockData;
    const right = after.data as ChartBlockData;
    const kind = (chart: ChartBlockData) => t('chart.kinds.' + (chart.kind ?? 'line'), { defaultValue: chart.kind ?? 'line' });
    const series = (chart: ChartBlockData) => chart.series?.map((s, i) => s.label || '#' + (i + 1)).join(' · ') || '—';
    const range = (chart: ChartBlockData) => {
      const window = chartWindow(chart.window);
      if (!window) return '—';
      const [from, to] = window;
      const crossDay = dayKey(from, timezone) !== dayKey(to, timezone);
      return formatClock(from, timezone, true) + ' – ' + formatClock(to, timezone, crossDay);
    };
    for (const [label, format] of [[t('diff.chartChange'), kind], [t('diff.seriesChange'), series], [t('diff.rangeChange'), range]] as const) {
      const from = format(left);
      const to = format(right);
      if (from !== to) changes.push([label, from, to]);
    }
  }
  const reordered = before.type === 'table' && after.type === 'table' && before.data && after.data &&
    rowOrderChanged(before.data as TableBlockData, after.data as TableBlockData);
  if (!changes.length && !reordered) return null;
  return <div className="grid gap-1.5 border-b border-line px-4 py-3 text-[13px] leading-5 [overflow-wrap:anywhere]">
    {changes.map(([label, from, to]) => (
      <div className="flex min-w-0 flex-wrap items-baseline gap-x-2" key={label}>
        <span className="text-muted">{label}</span>
        <span className="min-w-0 tabular-nums">
          <del className="text-bad-text no-underline">{from}</del>
          <ArrowRight className="mx-1.5 inline text-dim" size={14} aria-hidden />
          <ins className="text-ok no-underline">{to}</ins>
        </span>
      </div>
    ))}
    {reordered === true && <span className="text-muted">{t('diff.tableOrder')} · {t('diff.badges.changed')}</span>}
  </div>;
}

export function BlockDiffCard({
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
    const values = extractBlockMetricDeltas(localizedBefore, localizedAfter, resolveLabel, t);
    if (previousIssue || localizedBefore.type !== 'chart' || localizedAfter.type !== 'chart') return values;
    // A filtered-out series did not fall to zero. Narrowing the observation
    // window can also move the last point without changing a single sample.
    const left = chartWindow((localizedBefore.data as ChartBlockData | undefined)?.window);
    const right = chartWindow((localizedAfter.data as ChartBlockData | undefined)?.window);
    const sameRange = left?.[0] === right?.[0] && left?.[1] === right?.[1];
    return values.filter(d => !d.key.startsWith('series-') || (sameRange && d.kind === 'changed'));
  }, [change.changes, localizedAfter, localizedBefore, previousIssue, resolveLabel, t]);

  const sample: ResolvedBlock | undefined = localizedAfter ?? localizedBefore;
  const heading =
    sample?.title ||
    (sample ? t(`blocks.defaultTitle.${sample.type}`, { defaultValue: sample.type }) : change.key);
  const typeLabel = sample
    ? t(`blocks.defaultTitle.${sample.type}`, { defaultValue: sample.type })
    : '';
  const primary = primaryChangeKind(change.changes);
  const movedPos =
    change.changes.includes('moved') && change.before_index !== undefined && change.after_index !== undefined &&
    change.before_index !== change.after_index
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

  const captionChanged = localizedBefore && localizedAfter && localizedBefore.takeaway !== localizedAfter.takeaway;
  const presentationOnly = localizedBefore && localizedAfter &&
    (captionChanged || localizedBefore.title !== localizedAfter.title || localizedBefore.width !== localizedAfter.width) &&
    contentKey(localizedBefore) === contentKey(localizedAfter);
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

      {localizedBefore && localizedAfter && (
        <DisplayChanges before={localizedBefore} after={localizedAfter} timezone={timezone} />
      )}
      {!presentationOnly && <DeltaPillStrip deltas={deltas} />}

      <PageRenderContext.Provider value={renderContextValue}>
        {captionChanged && (
          <div className="p-4 [overflow-wrap:anywhere]">
            <TextBodyDiffView beforeBody={localizedBefore.takeaway || '—'} afterBody={localizedAfter.takeaway || '—'}
              viewMode={viewMode} beforeLabel={beforeLabel} afterLabel={afterLabel} />
          </div>
        )}
        {presentationOnly ? null : isChangedText && (beforeTextBody || afterTextBody) ? (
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
                  <DiffPanel block={localizedBefore} />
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
                  <DiffPanel block={localizedAfter} />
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
                    <DiffPanel block={localizedBefore} />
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
                    <DiffPanel block={localizedAfter} />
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
                <DiffPanel block={localizedBefore} />
              </div>
            )}
            {localizedAfter && (
              <div className="flex flex-col gap-2 border-l-2 border-l-ok pl-3">
                <span className="text-[12px] font-semibold leading-4 text-ok">
                  {`+ ${afterLabel}`}
                </span>
                <DiffPanel block={localizedAfter} />
              </div>
            )}
          </div>
        )}
      </PageRenderContext.Provider>
    </section>
  );
}
