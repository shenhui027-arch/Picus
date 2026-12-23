import { BookOpen, Box, ChevronRight, CircleCheck, Clock, FileInput } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import {
  HierarchyTreemapChart, HorizontalBarChart, Panel, SankeyFlowChart, toneInk, TrendComboChart,
  type HierarchyNode, type SankeyLink, type SankeyNode, type Tone, type TrendSeries,
} from '../../ui';
import {
  isFullRepo,
  type DocType,
  type FacetValue,
  type KnowledgeDailyPoint,
  type KnowledgeDocument,
  type KnowledgeSources,
  type KnowledgeStatsCounts,
  type Repo,
  type RepoSummary,
} from './api';

function localDayKey(date: Date): string {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, '0');
  const d = String(date.getDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

function shortDateLabel(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

/**
 * Fallback derivation when talking to an older backend that omits `daily`.
 * Returns null if not every document is loaded, so partial trends are never fabricated.
 */
export function deriveDailyFromLoaded(
  docs: KnowledgeDocument[],
  totalDocs: number,
  repos: (Repo | RepoSummary)[],
  days: number,
  now = new Date(),
): { baseline: KnowledgeStatsCounts; daily: KnowledgeDailyPoint[]; bySource: KnowledgeSources } | null {
  if (totalDocs > docs.length) return null;
  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const windowStart = new Date(todayStart);
  windowStart.setDate(windowStart.getDate() - (days - 1));
  const windowStartMs = windowStart.getTime();

  const daily: KnowledgeDailyPoint[] = [];
  const byDate = new Map<string, KnowledgeDailyPoint>();
  for (let i = 0; i < days; i++) {
    const day = new Date(windowStart);
    day.setDate(windowStart.getDate() + i);
    const date = localDayKey(day);
    const point: KnowledgeDailyPoint = { date, documents: 0, chunks: 0, embedded_chunks: 0, repos: 0 };
    daily.push(point);
    byDate.set(date, point);
  }

  const baseline: KnowledgeStatsCounts = { documents: 0, chunks: 0, embedded_chunks: 0, repos: 0 };
  const bySource: KnowledgeSources = { manual: 0, case: 0, repo: 0 };

  for (const doc of docs) {
    if (doc.incident_id != null) bySource.case += 1;
    else if (doc.repo_id != null) bySource.repo += 1;
    else bySource.manual += 1;

    const ts = Date.parse(doc.imported_at);
    if (!Number.isFinite(ts)) continue;
    if (ts < windowStartMs) {
      baseline.documents += 1;
      baseline.chunks += doc.chunks;
    } else {
      const point = byDate.get(localDayKey(new Date(ts)));
      if (point) {
        point.documents += 1;
        point.chunks += doc.chunks;
      }
    }
  }

  for (const repo of repos) {
    if (!isFullRepo(repo)) continue;
    const ts = Date.parse(repo.created_at);
    if (!Number.isFinite(ts)) continue;
    if (ts < windowStartMs) {
      baseline.repos += 1;
    } else {
      const point = byDate.get(localDayKey(new Date(ts)));
      if (point) point.repos += 1;
    }
  }

  return { baseline, daily, bySource };
}

export function KnowledgeGrowthChart({
  days,
  mode,
  baseline,
  daily,
  showEmbedded,
  showRepos,
  height = 240,
}: {
  days: 14 | 30 | 90;
  mode: 'cumulative' | 'daily';
  baseline: KnowledgeStatsCounts;
  daily: KnowledgeDailyPoint[];
  showEmbedded: boolean;
  showRepos: boolean;
  height?: number;
}) {
  const { t } = useTranslation('knowledge');
  const dates = useMemo(() => daily.map(point => shortDateLabel(point.date)), [daily]);

  const series = useMemo<TrendSeries[]>(() => {
    const docLabel = t('overview.series.documents');
    const chunkLabel = t('overview.series.chunks');
    const embedLabel = t('overview.series.embedded');
    const repoLabel = t('overview.series.repos');
    const showDots = days <= 14;

    let docValues: number[];
    let chunkValues: number[];
    let embedValues: number[];
    let repoValues: number[];

    if (mode === 'cumulative') {
      let accDocs = baseline.documents;
      let accChunks = baseline.chunks;
      let accEmbedded = baseline.embedded_chunks;
      let accRepos = baseline.repos;
      docValues = [];
      chunkValues = [];
      embedValues = [];
      repoValues = [];
      for (const point of daily) {
        accDocs += point.documents;
        accChunks += point.chunks;
        accEmbedded += point.embedded_chunks;
        accRepos += point.repos;
        docValues.push(accDocs);
        chunkValues.push(accChunks);
        embedValues.push(accEmbedded);
        repoValues.push(accRepos);
      }
    } else {
      docValues = daily.map(point => point.documents);
      chunkValues = daily.map(point => point.chunks);
      embedValues = daily.map(point => point.embedded_chunks);
      repoValues = daily.map(point => point.repos);
    }

    const result: TrendSeries[] = [
      { name: docLabel, type: 'bar', yAxisIndex: 0, tone: 'accent', data: docValues, barMaxWidth: 18 },
      { name: chunkLabel, type: 'line', yAxisIndex: 1, tone: 'info', data: chunkValues, lineWidth: 2, showSymbol: showDots },
    ];

    if (showEmbedded) {
      result.push({ name: embedLabel, type: 'line', yAxisIndex: 1, tone: 'ok', data: embedValues, dashed: true, lineWidth: 1.75, showSymbol: false });
    }
    if (showRepos) {
      result.push({ name: repoLabel, type: 'line', yAxisIndex: 0, tone: 'warn', data: repoValues, lineWidth: 1.75, showSymbol: mode === 'daily' || showDots });
    }
    for (const s of result) s.aggregate = mode === 'cumulative' ? 'last' : 'sum';
    return result;
  }, [baseline, daily, days, mode, showEmbedded, showRepos, t]);

  return (
    <TrendComboChart
      sourceKey={`knowledge-growth-${mode}-${days}`}
      dates={dates}
      series={series}
      yAxis={[
        { name: t('overview.series.documents'), minInterval: 1 },
        { name: t('overview.series.chunks'), minInterval: 1 },
      ]}
      boundaryGap
      height={height}
      ariaLabel={t('overview.trendTitle')}
    />
  );
}

export function ServiceCoverageChart({
  items,
  onSelectService,
}: {
  items: FacetValue[];
  onSelectService: (service: string) => void;
}) {
  const { t } = useTranslation('knowledge');
  const barItems = useMemo(
    () => items.slice(0, 8).map(item => ({ key: item.value, label: item.value, value: item.count })),
    [items],
  );

  if (barItems.length === 0) {
    return (
      <div className="flex min-h-[196px] flex-col items-center justify-center gap-2 px-4 py-6 text-center text-[13px] text-muted">
        <span>{t('overview.noServiceCoverage')}</span>
        <Link to="/knowledge?tab=documents" className="text-xs font-medium text-accent-fg hover:underline">
          {t('overview.allDocs')}
        </Link>
      </div>
    );
  }

  return (
    <HorizontalBarChart
      sourceKey="knowledge-services"
      items={barItems}
      height={208}
      unit={t('overview.docUnit')}
      ariaLabel={t('overview.distTabs.services')}
      onItemClick={service => onSelectService(service)}
    />
  );
}

const sourceToneMap: Record<'manual' | 'case' | 'repo', Tone> = {
  manual: 'accent',
  case: 'info',
  repo: 'ok',
};

const docTypeToneMap: Record<DocType, Tone> = {
  sop: 'accent',
  runbook: 'info',
  case: 'warn',
  manual: 'neutral',
};

/** Show one continuous path for a single route and a Sankey only when the loaded documents branch. */
export function KnowledgeFlowPanel({
  docs,
  totalDocs,
}: {
  docs: KnowledgeDocument[];
  totalDocs: number;
}) {
  const { t } = useTranslation('knowledge');
  const { nodes, links } = useMemo(() => {
    const srcToType = new Map<string, number>();
    const typeToOutcome = new Map<string, number>();
    const nodeMap = new Map<string, SankeyNode>();

    const ensureNode = (key: string, name: string, tone: Tone) => {
      if (!nodeMap.has(key)) nodeMap.set(key, { key, name, tone });
    };

    for (const doc of docs) {
      const src: 'manual' | 'case' | 'repo' = doc.incident_id != null ? 'case' : doc.repo_id != null ? 'repo' : 'manual';
      const srcKey = `src:${src}`;
      const typeKey = `type:${doc.type}`;
      const outcomeKey = doc.needs_review
        ? 'out:review'
        : doc.service
          ? `svc:${doc.service}`
          : 'out:indexed';

      ensureNode(srcKey, t(`overview.sources.${src}`), sourceToneMap[src]);
      ensureNode(typeKey, t(`type.${doc.type}`), docTypeToneMap[doc.type]);
      if (outcomeKey === 'out:review') ensureNode(outcomeKey, t('list.status.needsReview'), 'warn');
      else if (outcomeKey === 'out:indexed') ensureNode(outcomeKey, t('list.status.indexed'), 'ok');
      else ensureNode(outcomeKey, doc.service, 'info');

      const stKey = `${srcKey}\0${typeKey}`;
      srcToType.set(stKey, (srcToType.get(stKey) ?? 0) + 1);
      const toKey = `${typeKey}\0${outcomeKey}`;
      typeToOutcome.set(toKey, (typeToOutcome.get(toKey) ?? 0) + 1);
    }

    const outLinks: SankeyLink[] = [];
    for (const [edge, value] of srcToType) {
      const [source, target] = edge.split('\0');
      outLinks.push({ source, target, value });
    }
    for (const [edge, value] of typeToOutcome) {
      const [source, target] = edge.split('\0');
      outLinks.push({ source, target, value });
    }
    return { nodes: [...nodeMap.values()], links: outLinks };
  }, [docs, t]);

  if (links.length === 0) return null;
  const title = t('overview.reuseFlowTitle');
  const scope = totalDocs > docs.length && t('overview.reuseFlowScope', { shown: docs.length, total: totalDocs });
  // Each path produces two edges. A single source → type → outcome has no branches.
  if (links.length === 2) {
    // Nodes are inserted in path order: source, document type, then state or service.
    const outcome = links[1].target;
    const icons = [FileInput, BookOpen, outcome === 'out:indexed' ? CircleCheck : outcome === 'out:review' ? Clock : Box];
    return (
      <Panel className="basis-full">
        <div className="grid grid-cols-[auto_1fr] items-center gap-x-5 gap-y-3 px-[var(--panel-gutter)] py-4 @min-[700px]/knowledge:grid-cols-[auto_1fr_auto]">
          <h2 className="text-[15px] font-semibold tracking-[-.01em]">{title}</h2>
          <ol className="col-span-2 row-start-2 flex min-w-0 flex-wrap items-center gap-2 text-[13px] font-medium
                         @min-[700px]/knowledge:col-span-1 @min-[700px]/knowledge:row-auto @min-[700px]/knowledge:border-l
                         @min-[700px]/knowledge:border-line @min-[700px]/knowledge:pl-5 @min-[800px]/knowledge:gap-4">
            {nodes.map((node, i) => {
              const Icon = icons[i];
              return (
                <li key={node.key} className="flex min-w-0 flex-auto items-center gap-2 first:flex-initial @min-[800px]/knowledge:gap-4">
                  {i > 0 && (
                    <span aria-hidden className="flex min-w-3 flex-1 items-center text-dim before:h-px before:flex-1 before:bg-line-strong">
                      <ChevronRight size={14} className="-ml-2 shrink-0" />
                    </span>
                  )}
                  <span className="flex min-w-0 items-center gap-1.5 [overflow-wrap:anywhere]">
                    <Icon aria-hidden size={16} className="hidden shrink-0 @min-[352px]/knowledge:block" style={{ color: toneInk[node.tone ?? 'neutral'] }} />
                    {node.name}
                  </span>
                </li>
              );
            })}
          </ol>
          <span className="text-right text-xs tabular-nums text-muted [overflow-wrap:anywhere]">
            {scope || (
              <><strong className="text-base font-semibold text-fg">{docs.length}</strong> {t('overview.docUnit', { count: docs.length })}</>
            )}
          </span>
        </div>
      </Panel>
    );
  }

  return (
    <Panel title={title} className="grow basis-[472px]">
      <div className="flex flex-col gap-1.5 p-3">
        <SankeyFlowChart sourceKey="knowledge-reuse-flow" ariaLabel={title} nodes={nodes} links={links} height={240} />
        {scope && <p className="text-right text-[11px] text-dim">{scope}</p>}
      </div>
    </Panel>
  );
}

/** Treemap/Sunburst breakdown of repository symbols by language, hidden cleanly when no stats exist. */
export function RepoLanguageTreemap({ repos }: { repos: (Repo | RepoSummary)[] }) {
  const { t } = useTranslation('knowledge');
  const nodes = useMemo<HierarchyNode[]>(() => {
    const out: HierarchyNode[] = [];
    for (const repo of repos) {
      if (!isFullRepo(repo) || !repo.graph?.stats.languages) continue;
      const children: HierarchyNode[] = Object.entries(repo.graph.stats.languages)
        .filter(([, item]) => item.symbols > 0)
        .sort((a, b) => b[1].symbols - a[1].symbols)
        .map(([lang, item]) => ({
          key: `${repo.id}:${lang}`,
          name: lang,
          value: item.symbols,
        }));
      if (children.length > 0) {
        out.push({ key: `repo:${repo.id}`, name: repo.name, children });
      }
    }
    return out;
  }, [repos]);

  if (nodes.length === 0) return null;

  return (
    <HierarchyTreemapChart
      sourceKey="knowledge-repo-languages"
      ariaLabel={t('overview.languageDist')}
      nodes={nodes}
      height={240}
    />
  );
}
