import { AlertTriangle, ChevronRight, Lock } from 'lucide-react';
import { useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { Expand } from '../../mcp/parts';
import { formatMetricValue } from '../format';
import { usePageLabels } from '../labels';
import {
  ActionListBlock,
  blockCountLabel,
  CalloutBlock,
  ChecklistBlock,
  ComparisonBlock,
  EvidenceBlock,
  KvBlock,
  ScorecardBlock,
  StatsBlock,
  TableBlock,
  TextBlock,
} from './CoreBlocks';
import { BlockFold, InterpolatedText, PageRenderContext, RefChips, type RefSourceMeta } from './RichText';
import {
  ChartBlock,
  LogExcerptBlock,
  RankingBlock,
  SparklineBlock,
  TimelineBlock,
  TopologyBlock,
  WaterfallBlock,
} from './VisualBlocks';
import type {
  ActionListBlockData,
  BlockWidth,
  CalloutBlockData,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  EvidenceBlockData,
  KvBlockData,
  LogExcerptBlockData,
  PageSnapshot,
  RankingBlockData,
  ResolvedBlock,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  WaterfallBlockData,
} from '../types';

const widthClass: Record<BlockWidth, string> = {
  full: 'lg:col-span-12',
  'two-thirds': 'lg:col-span-8',
  half: 'lg:col-span-6',
  'one-third': 'lg:col-span-4',
};

function BlockBody({ block, compact }: { block: ResolvedBlock; compact?: boolean }) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  if (block.state === 'missing' && !block.data) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }
  const data = block.data ?? {};
  switch (block.type) {
    case 'stats':
      return <StatsBlock data={data as StatsBlockData} compact={compact} />;
    case 'callout':
      return (
        <CalloutBlock
          title={resolveLabel(block.title_key, block.title)}
          data={data as CalloutBlockData}
          refs={block.refs}
          interpolations={block.title_key ? undefined : block.interpolations}
        />
      );
    case 'kv':
      return <KvBlock data={data as KvBlockData} interpolations={block.interpolations} />;
    case 'checklist':
      return <ChecklistBlock data={data as ChecklistBlockData} interpolations={block.interpolations} />;
    case 'text':
      return <TextBlock data={data as TextBlockData} refs={block.refs} interpolations={block.interpolations} />;
    case 'comparison':
      return <ComparisonBlock data={data as ComparisonBlockData} />;
    case 'action_list':
      return <ActionListBlock data={data as ActionListBlockData} interpolations={block.interpolations} />;
    case 'scorecard':
      return <ScorecardBlock data={data as ScorecardBlockData} />;
    case 'evidence':
      return <EvidenceBlock data={data as EvidenceBlockData} />;
    case 'table':
      return <TableBlock data={data as TableBlockData} truncated={block.truncated} />;
    case 'ranking':
      return <RankingBlock data={data as RankingBlockData} />;
    case 'timeline':
      return <TimelineBlock data={data as TimelineBlockData} />;
    case 'topology':
      return <TopologyBlock data={data as TopologyBlockData} />;
    case 'waterfall':
      return <WaterfallBlock data={data as WaterfallBlockData} truncated={block.truncated} />;
    case 'log_excerpt':
      return <LogExcerptBlock data={data as LogExcerptBlockData} truncated={block.truncated} />;
    case 'sparkline':
      return <SparklineBlock data={data as ChartBlockData} compact={compact} />;
    case 'chart':
      return <ChartBlock data={data as ChartBlockData} compact={compact} />;
    default:
      return null;
  }
}

export function PageBlockCard({
  block,
  compact = false,
}: {
  block: ResolvedBlock;
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const [open, setOpen] = useState(!block.fold);
  const bodyId = useId();
  const countLabel = blockCountLabel(block);

  // Callout without fold renders directly as its own styled banner without double card chrome.
  if (block.type === 'callout' && !block.fold) {
    return (
      <div className={widthClass[block.width] ?? 'lg:col-span-12'}>
        <BlockBody block={block} compact={compact} />
      </div>
    );
  }

  const resolvedTitle = resolveLabel(block.title_key, block.title);
  const heading = resolvedTitle || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type });
  const titleInterpolations = block.title_key ? undefined : block.interpolations;

  return (
    <section
      aria-label={heading}
      className={cx(
        'min-w-0 rounded-[10px] border border-line bg-panel',
        widthClass[block.width] ?? 'lg:col-span-12',
      )}
    >
      {block.fold ? (
        <>
          <button
            type="button"
            aria-expanded={open}
            aria-controls={bodyId}
            onClick={() => setOpen(prev => !prev)}
            className="motion-fast flex w-full items-center gap-2 px-4 py-2.5 text-left transition-colors hover:bg-panel-2/40"
          >
            <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />
            <span className="min-w-0 flex-1 truncate text-[13px] font-semibold text-fg">
              <InterpolatedText text={heading} interpolations={titleInterpolations} at="title" />
            </span>
            {countLabel && <span className="font-mono text-xs tabular-nums text-dim">{countLabel}</span>}
            {block.truncated && <Badge tone="neutral">{t('blocks.truncated')}</Badge>}
          </button>
          <Expand open={open} id={bodyId}>
            <div className="border-t border-panel-2 px-4 py-3">
              <BlockBody block={block} compact={compact} />
            </div>
          </Expand>
        </>
      ) : (
        <>
          <div className="flex items-center gap-2 border-b border-panel-2 px-4 py-2.5">
            <h2 className="m-0 min-w-0 flex-1 truncate text-[13px] font-semibold text-fg">
              <InterpolatedText text={heading} interpolations={titleInterpolations} at="title" />
            </h2>
            {countLabel && <span className="font-mono text-xs tabular-nums text-dim">{countLabel}</span>}
            {block.truncated && (
              <Tooltip content={t('blocks.truncatedHint')}>
                <span tabIndex={0} className="inline-flex"><Badge tone="neutral">{t('blocks.truncated')}</Badge></span>
              </Tooltip>
            )}
            {block.type !== 'text' && block.type !== 'checklist' && block.type !== 'evidence' && (
              <RefChips refs={block.refs} />
            )}
          </div>
          <div className={compact ? 'p-3' : 'p-4'}>
            <BlockBody block={block} compact={compact} />
          </div>
        </>
      )}
    </section>
  );
}

/** Full-page snapshot renderer: 12-column responsive grid, header badges/interpolations, and ref hover context. */
export function PageView({
  snapshot,
  partial = false,
  showHeader = true,
  hideTitle = false,
  onInspectRef,
  className = '',
}: {
  snapshot: PageSnapshot;
  partial?: boolean;
  showHeader?: boolean;
  hideTitle?: boolean;
  onInspectRef?: (ref: string) => void;
  className?: string;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();

  const contextValue = useMemo(() => {
    const sources = new Map<string, RefSourceMeta>();
    for (const src of snapshot.sources ?? []) {
      sources.set(src.ref, { kind: src.kind });
    }
    for (const block of snapshot.blocks ?? []) {
      if (block.type === 'evidence') {
        const ev = (block.data ?? {}) as EvidenceBlockData;
        for (const row of ev.rows ?? []) {
          sources.set(row.ref, {
            kind: row.tool,
            finding: row.finding,
            summary: row.summary,
            state: row.state,
          });
        }
      }
    }
    return { sources, timezone: snapshot.timezone, onInspectRef };
  }, [snapshot, onInspectRef]);

  const { header, blocks, warnings } = snapshot;
  const headerTitle = hideTitle ? '' : resolveLabel(header.title_key, header.title);
  const headerSummary = resolveLabel(header.summary_key, header.summary);
  const hasHeaderContent = Boolean(
    headerTitle ||
      headerSummary ||
      (header.badges?.length ?? 0) > 0 ||
      (!hideTitle && (header.refs?.length ?? 0) > 0),
  );

  return (
    <PageRenderContext.Provider value={contextValue}>
      <div className={cx('flex flex-col gap-4', className)}>
        {partial && (
          <div role="status" className="flex items-center gap-2 rounded-lg border border-warn/35 bg-warn-soft/45 px-3.5 py-2 text-xs text-warn">
            <Lock size={14} aria-hidden className="shrink-0" />
            <span>{t('detail.partialNotice')}</span>
          </div>
        )}

        {showHeader && hasHeaderContent && (
          <header className="flex flex-col gap-2 rounded-[10px] border border-line bg-panel px-4 py-3.5">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="min-w-0 flex-1">
                {headerTitle && (
                  <h2 className="m-0 break-words text-base font-semibold leading-6 text-fg">
                    <InterpolatedText
                      text={headerTitle}
                      interpolations={header.title_key ? undefined : header.interpolations}
                      at="header.title"
                    />
                  </h2>
                )}
                {headerSummary && (
                  <p className={cx('m-0 break-words text-[13px] leading-5 text-muted', headerTitle && 'mt-1')}>
                    <InterpolatedText
                      text={headerSummary}
                      interpolations={header.summary_key ? undefined : header.interpolations}
                      at="header.summary"
                    />
                  </p>
                )}
              </div>
              {(!hideTitle || headerTitle) && <RefChips refs={header.refs} />}
            </div>

            {header.badges && header.badges.length > 0 && (
              <div className="flex flex-wrap items-center gap-2 pt-0.5">
                {header.badges.slice(0, 4).map((badge, idx) => (
                  <span
                    key={`${badge.ref}-${badge.pick}-${idx}`}
                    className="inline-flex items-center gap-1.5 rounded-md border border-panel-2 bg-bg/60 px-2 py-0.5 text-xs"
                  >
                    <span className="text-dim">{resolveLabel(badge.label_key, badge.label) || badge.pick}</span>
                    <span className="font-mono font-semibold tabular-nums text-fg">
                      {badge.state === 'missing' ? '—' : formatMetricValue(badge.value, badge.unit)}
                    </span>
                  </span>
                ))}
              </div>
            )}
          </header>
        )}

        <div className="grid grid-cols-1 items-start gap-3.5 lg:grid-cols-12">
          {blocks.map(block => (
            <PageBlockCard key={block.key} block={block} />
          ))}
        </div>

        {warnings && warnings.length > 0 && (
          <BlockFold
            title={t('detail.warningsTitle', { count: warnings.length })}
            count={warnings.length}
            badge={<AlertTriangle size={13} aria-hidden className="text-warn" />}
            tone="warn"
          >
            <ul className="m-0 flex list-disc flex-col gap-1 pl-4 text-xs text-muted">
              {warnings.map((w, idx) => (
                <li key={idx}>
                  <span className="font-mono text-fg">{w.at}</span> · {t(`warnings.${w.code}`, { defaultValue: w.hint || w.code })}
                </li>
              ))}
            </ul>
          </BlockFold>
        )}
      </div>
    </PageRenderContext.Provider>
  );
}
