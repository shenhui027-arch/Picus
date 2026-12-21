import { ArrowDownRight, ArrowRight, ArrowUpRight, ChevronRight, Minus, MoveVertical, Plus } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Expand, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { localizeSnapshotBlocks, PageBlockCard } from './blocks/PageView';
import { PageRenderContext } from './blocks/RichText';
import { extractBlockMetricDeltas, isMovedOnlyChange, type MetricDelta, type MetricDeltaTone } from './diffMetrics';
import { diffPointList } from './diffText';
import { usePageLabels } from './labels';
import type { BlockChange, BlockChangeKind, CalloutBlockData, ResolvedBlock, TextBlockData } from './types';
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

  const captionChanged = localizedBefore && localizedAfter && localizedBefore.takeaway !== localizedAfter.takeaway;
  const withoutCaption = (block: ResolvedBlock) => JSON.stringify({
    ...block, takeaway: undefined, interpolations: (block.interpolations ?? []).filter(i => i.at !== 'takeaway'),
  });
  const captionOnly = captionChanged && withoutCaption(localizedBefore) === withoutCaption(localizedAfter);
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
        {captionChanged && (
          <div className="p-4 [overflow-wrap:anywhere]">
            <TextBodyDiffView beforeBody={localizedBefore.takeaway || '—'} afterBody={localizedAfter.takeaway || '—'}
              viewMode={viewMode} beforeLabel={beforeLabel} afterLabel={afterLabel} />
          </div>
        )}
        {captionOnly ? null : isChangedText && (beforeTextBody || afterTextBody) ? (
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
