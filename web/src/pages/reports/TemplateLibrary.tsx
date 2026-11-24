import { useMemo, useState } from 'react';
import { ArrowUpRight, Blocks, Layers, Sparkles } from 'lucide-react';
import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { Badge, Button, buttonClass, Drawer, EmptyState, ToggleChips } from '../../ui';
import { cx } from '../../ui/cx';
import { CopyButton, SearchBox } from '../mcp/parts';
import { usePageTemplates } from './api';
import { CoverPreview } from './blocks/Thumbnails';
import type {
  BlockWidth,
  PageSnapshot,
  PageTemplate,
  ResolvedBlock,
  TemplateBlock,
} from './types';

const SAMPLE_BASE_TS = 1763975700000;
const tsAt = (idx: number) => SAMPLE_BASE_TS + idx * 60_000;

function sampleDataForBlock(tplKey: string, blk: TemplateBlock): unknown {
  const k = `${tplKey}:${blk.key}`;
  switch (k) {
    case 'rca-investigation:metrics':
      return {
        items: [
          { label: 'P99', ref: 's1', pick: 'p99', value: 412, unit: 'ms', state: 'ok' },
          { label: 'Err', ref: 's2', pick: 'err', value: 4.8, unit: '%', state: 'ok' },
          { label: 'Evid', ref: 's3', pick: 'ev', value: 7, unit: 'count', state: 'ok' },
          { label: 'Check', ref: 's4', pick: 'ck', value: 5, unit: 'count', state: 'ok' },
        ],
      };
    case 'rca-investigation:candidates':
      return {
        verdict: 'adopted',
        items: [
          { id: 'c1', object: 'checkout-db', kind: 'datastore', bar: 92, status: 'adopted' },
          { id: 'c2', object: 'payment-api', kind: 'service', bar: 44, status: 'excluded' },
          { id: 'c3', object: 'redis-cart', kind: 'datastore', bar: 21, status: 'excluded' },
        ],
      };
    case 'service-error-spike:metrics':
      return {
        items: [
          { label: '5xx', ref: 'a', pick: 'a', value: 6.4, unit: '%', state: 'ok' },
          { label: 'RPS', ref: 'b', pick: 'b', value: 1840, unit: 'count', state: 'ok' },
          { label: 'Span', ref: 'c', pick: 'c', value: 318, unit: 'ms', state: 'ok' },
        ],
      };
    case 'latency-degradation:quantiles':
      return {
        items: [
          { label: 'P50', ref: 'p50', pick: 'p50', value: 34, unit: 'ms', state: 'ok' },
          { label: 'P95', ref: 'p95', pick: 'p95', value: 280, unit: 'ms', state: 'ok' },
          { label: 'P99', ref: 'p99', pick: 'p99', value: 890, unit: 'ms', state: 'ok' },
        ],
      };
    case 'pod-oom-restart:metrics':
      return {
        items: [
          { label: 'RSS', ref: 'rss', pick: 'rss', value: 94.2, unit: '%', state: 'ok' },
          { label: 'Restarts', ref: 're', pick: 're', value: 6, unit: 'count', state: 'ok' },
          { label: 'OOM', ref: 'oom', pick: 'oom', value: 3, unit: 'count', state: 'ok' },
        ],
      };
    case 'log-surge-analysis:metrics':
      return {
        items: [
          { label: 'Logs/s', ref: 'l', pick: 'l', value: 4200, unit: 'count', state: 'ok' },
          { label: 'Errors', ref: 'e', pick: 'e', value: 12.1, unit: '%', state: 'ok' },
          { label: 'Patterns', ref: 'p', pick: 'p', value: 4, unit: 'count', state: 'ok' },
        ],
      };
    case 'daily-health-brief:score':
      return { score: 88, coverage: { passed: 42, judged: 45 } };
    case 'scheduled-inspection:counts':
      if (blk.type === 'stats') {
        return {
          items: [
            { label_key: 'pages.inspection.pass', ref: 'r', pick: 'pass', value: 48, unit: 'count', state: 'ok' },
            { label_key: 'pages.inspection.warn', ref: 'r', pick: 'warn', value: 5, unit: 'count', state: 'ok' },
            { label_key: 'pages.inspection.fail', ref: 'r', pick: 'fail', value: 2, unit: 'count', state: 'ok' },
            { label_key: 'pages.inspection.nodata', ref: 'r', pick: 'nodata', value: 0, unit: 'count', state: 'ok' },
          ],
        };
      }
      break;
    case 'scheduled-inspection:distribution':
      if (blk.type === 'chart') {
        return {
          kind: blk.kind ?? 'donut',
          slices: [
            { key: 'pass', value: 48 },
            { key: 'warn', value: 5 },
            { key: 'fail', value: 2 },
          ],
        };
      }
      break;
    case 'post-release-verify:comparison':
      if (blk.type === 'comparison') {
        return {
          items: [
            {
              label: 'P99',
              before: { ref: 'b', pick: 'p99', value: 380, unit: 'ms', state: 'ok' },
              after: { ref: 'a', pick: 'p99', value: 312, unit: 'ms', state: 'ok' },
              delta: -68,
              change: -0.18,
              tone: 'ok',
              state: 'ok',
            },
            {
              label: '5xx',
              before: { ref: 'b', pick: 'err', value: 0.9, unit: '%', state: 'ok' },
              after: { ref: 'a', pick: 'err', value: 0.5, unit: '%', state: 'ok' },
              delta: -0.4,
              change: -0.44,
              tone: 'ok',
              state: 'ok',
            },
          ],
        };
      }
      break;
    case 'security-posture:severity':
      if (blk.type === 'chart') {
        return {
          kind: blk.kind ?? 'bar',
          categories: [
            { label: 'Critical', value: 2 },
            { label: 'High', value: 6 },
            { label: 'Med', value: 11 },
          ],
        };
      }
      break;
    default:
      break;
  }

  switch (blk.type) {
    case 'stats':
      return {
        items: [
          { label: 'Total', ref: 'a', pick: 'a', value: 48, unit: 'count', state: 'ok' },
          { label: 'Warn', ref: 'b', pick: 'b', value: 3, unit: 'count', state: 'ok' },
          { label: 'Health', ref: 'c', pick: 'c', value: 96, unit: '%', state: 'ok' },
        ],
      };
    case 'scorecard':
      return { score: 91, coverage: { passed: 38, judged: 40 } };
    case 'ranking':
      return {
        items: [
          { label: 'node-prod-01', value: 84, unit: '%' },
          { label: 'node-prod-02', value: 67, unit: '%' },
          { label: 'node-prod-03', value: 41, unit: '%' },
        ],
      };
    case 'timeline':
      return {
        events: [
          { at: 1, label: 'Alert', kind: 'alert' },
          { at: 2, label: 'Shift', kind: 'root_cause' },
          { at: 3, label: 'Recover', kind: 'recovery' },
        ],
      };
    case 'topology':
      return {
        center: 'api',
        nodes: [
          { id: 'gw', name: 'gw', kind: 'service', hops: 0, status: 'ok' },
          { id: 'api', name: 'api', kind: 'service', hops: 1, status: 'bad', highlight: true },
          { id: 'db', name: 'db', kind: 'datastore', hops: 2, status: 'warn' },
        ],
        edges: [
          { from: 'gw', to: 'api', state: 'ok' },
          { from: 'api', to: 'db', state: 'bad' },
        ],
      };
    case 'waterfall':
      return {
        duration_ms: 100,
        rows: [
          { service: 'gateway', offset_ms: 0, duration_ms: 95 },
          { service: 'orders', offset_ms: 12, duration_ms: 68, highlight: true },
          { service: 'postgres', offset_ms: 28, duration_ms: 48, status: 'error' },
        ],
      };
    case 'comparison':
      return {
        items: [
          {
            label: 'CPU',
            before: { ref: 'b', pick: 'cpu', value: 54, unit: '%', state: 'ok' },
            after: { ref: 'a', pick: 'cpu', value: 68, unit: '%', state: 'ok' },
            delta: 14,
            change: 0.26,
            tone: 'bad',
            state: 'ok',
          },
          {
            label: 'Err',
            before: { ref: 'b', pick: 'err', value: 0.8, unit: '%', state: 'ok' },
            after: { ref: 'a', pick: 'err', value: 0.5, unit: '%', state: 'ok' },
            delta: -0.3,
            change: -0.37,
            tone: 'ok',
            state: 'ok',
          },
        ],
      };
    case 'callout':
      return { tone: 'ok' };
    case 'table':
      return {
        columns: [{ key: 'target' }, { key: 'value' }, { key: 'status' }],
        rows: [
          { target: '/data', value: '86%', status: 'warn' },
          { target: '/var/log', value: '74%', status: 'ok' },
          { target: '/tmp', value: '31%', status: 'ok' },
        ],
        total: 3,
      };
    case 'evidence':
      return { rows: [{ ref: 'E1', tool: 'query', state: 'abnormal' }], counts: { abnormal: 1 }, total: 4 };
    case 'checklist':
      return {
        items: [
          { text: 'Primary DB healthy', result: 'pass' },
          { text: 'Replica lag < 50ms', result: 'pass' },
          { text: 'Error budget', result: 'fail' },
        ],
      };
    case 'kv':
      return {
        pairs: [
          { key: 'version', text: '8.0.36' },
          { key: 'role', text: 'primary' },
          { key: 'region', text: 'ap-east-1' },
        ],
      };
    case 'log_excerpt':
      return {
        lines: [
          { index: 1, level: 'ERROR', line: 'timeout connecting to pg-primary:5432' },
          { index: 2, level: 'WARN', line: 'retry backoff 200ms attempt=2' },
        ],
      };
    case 'action_list':
      return { items: [{ title: 'Inspect pool', kind: 'read_only' }] };
    case 'sparkline':
    case 'chart': {
      const kind = blk.kind ?? 'line';
      const palette = blk.palette;
      if (kind === 'pie' || kind === 'donut') {
        return {
          kind,
          slices: [
            { key: 'pass', value: 78 },
            { key: 'warn', value: 15 },
            { key: 'fail', value: 7 },
          ],
        };
      }
      if (kind === 'bar' || kind === 'stacked_bar') {
        return {
          kind,
          palette,
          orientation: blk.orientation,
          categories: [
            { label: 'C', value: 91 },
            { label: 'A', value: 72 },
            { label: 'B', value: 48 },
            { label: 'D', value: 36 },
          ],
        };
      }
      if (kind === 'heatmap') {
        return {
          kind,
          palette,
          points: [
            { x: '1', y: 'a', value: 2 },
            { x: '2', y: 'a', value: 8 },
            { x: '3', y: 'a', value: 5 },
            { x: '1', y: 'b', value: 6 },
            { x: '2', y: 'b', value: 9 },
            { x: '3', y: 'b', value: 3 },
          ],
        };
      }
      if (kind === 'gauge' || kind === 'progress') {
        return { kind, palette, field: { ref: 'f', pick: 'p', value: 76, unit: '%', state: 'ok' } };
      }
      if (kind === 'scatter') {
        return {
          kind,
          points: [
            { x: 1, y: 20 },
            { x: 2, y: 42 },
            { x: 3, y: 38 },
            { x: 4, y: 84 },
            { x: 5, y: 65 },
          ],
        };
      }
      if (kind === 'sankey') {
        return {
          kind,
          links: [
            { from: 'ingress', to: 'api', value: 80 },
            { from: 'api', to: 'db', value: 55 },
            { from: 'api', to: 'cache', value: 25 },
          ],
        };
      }
      if (palette === 'signals') {
        return {
          kind,
          palette,
          axis_units: ['%', 'ms'],
          series: [
            {
              label: 'order-api (%)',
              unit: '%',
              points: [
                [tsAt(0), 0.28],
                [tsAt(1), 0.31],
                [tsAt(2), 0.26],
                [tsAt(3), 0.38],
                [tsAt(4), 0.31],
              ],
            },
            {
              label: 'order-api (ms)',
              unit: 'ms',
              axis: 1,
              points: [
                [tsAt(0), 265],
                [tsAt(1), 240],
                [tsAt(2), 255],
                [tsAt(3), 260],
                [tsAt(4), 252],
              ],
            },
          ],
        };
      }
      return {
        kind,
        palette,
        series: [
          {
            label: blk.title || blk.key,
            points: [
              [tsAt(0), 18],
              [tsAt(1), 24],
              [tsAt(2), 21],
              [tsAt(3), 48],
              [tsAt(4), 76],
              [tsAt(5), 54],
              [tsAt(6), 42],
            ],
          },
          ...(tplKey === 'trend-comparison'
            ? [
                {
                  label: 'order-api',
                  points: [
                    [tsAt(0), 40],
                    [tsAt(1), 28],
                    [tsAt(2), 31],
                    [tsAt(3), 35],
                    [tsAt(4), 53],
                    [tsAt(5), 64],
                    [tsAt(6), 62],
                  ],
                },
              ]
            : []),
        ],
      };
    }
    default:
      return {};
  }
}

function buildTemplateSnapshot(
  tpl: PageTemplate,
  showExample: boolean,
  t: ReturnType<typeof useTranslation<'reports'>>['t'],
): PageSnapshot {
  const title = t(`templates.titles.${tpl.key}`, { defaultValue: tpl.title });
  const summary = t(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose || title });
  const blocks: ResolvedBlock[] = [];

  if (showExample && tpl.key === 'error-latency-dual-axis') {
    blocks.push(
      {
        key: 'signals-metrics-1',
        type: 'stats',
        title: 'order-api (%)',
        width: 'half',
        state: 'ok',
        data: {
          items: [
            { label: t('templates.sampleStats.latest'), ref: 'E8', pick: 'series.last', value: 0.31, unit: '%', state: 'ok' },
            { label: t('templates.sampleStats.peak'), ref: 'E8', pick: 'series.max', value: 0.38, unit: '%', state: 'ok' },
            { label: t('templates.sampleStats.average'), ref: 'E8', pick: 'series.avg', value: 0.31, unit: '%', state: 'ok' },
            { label: t('templates.sampleStats.change'), ref: 'E8', pick: 'series.delta', value: 0.03, unit: 'pp', state: 'ok' },
          ],
        },
      },
      {
        key: 'signals-metrics-2',
        type: 'stats',
        title: 'order-api (ms)',
        width: 'half',
        state: 'ok',
        data: {
          items: [
            { label: t('templates.sampleStats.latest'), ref: 'E9', pick: 'series.last', value: 252, unit: 'ms', state: 'ok' },
            { label: t('templates.sampleStats.peak'), ref: 'E9', pick: 'series.max', value: 265, unit: 'ms', state: 'ok' },
            { label: t('templates.sampleStats.average'), ref: 'E9', pick: 'series.avg', value: 254, unit: 'ms', state: 'ok' },
            { label: t('templates.sampleStats.change'), ref: 'E9', pick: 'series.delta', value: -13, unit: 'ms', state: 'ok' },
          ],
        },
      },
    );
  }

  for (const blk of tpl.blocks) {
    if (blk.fold) continue;
    const rawData = showExample ? sampleDataForBlock(tpl.key, blk) : undefined;
    const data =
      blk.kind && rawData && typeof rawData === 'object' && !('kind' in rawData)
        ? { ...(rawData as Record<string, unknown>), kind: blk.kind }
        : rawData;
    blocks.push({
      key: blk.key,
      type: blk.type,
      title: blk.title || (blk.type === 'callout' ? t('pages.conclusion.title') : t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.key })),
      title_key: blk.type === 'callout' ? 'pages.conclusion.title' : undefined,
      width: blk.width,
      state: showExample ? 'ok' : 'missing',
      data,
    });
  }

  return {
    header: { title, summary },
    blocks,
    sources: [],
  };
}

const widthColSpan: Record<BlockWidth, string> = {
  full: 'col-span-12',
  'two-thirds': 'col-span-8',
  half: 'col-span-6',
  'one-third': 'col-span-4',
};

function TemplateCard({
  tpl,
  showExample,
  onSelect,
}: {
  tpl: PageTemplate;
  showExample: boolean;
  onSelect: () => void;
}) {
  const { t } = useTranslation('reports');
  const snapshot = useMemo(() => buildTemplateSnapshot(tpl, showExample, t), [tpl, showExample, t]);
  const title = t(`templates.titles.${tpl.key}`, { defaultValue: tpl.title });

  return (
    <article
      className="group flex flex-col overflow-hidden rounded-[12px] border border-line bg-panel transition-[border-color,box-shadow] motion-fast hover:border-line-strong hover:shadow-[0_10px_28px_-14px_rgba(0,0,0,0.7)]"
    >
      <button
        type="button"
        onClick={onSelect}
        className="w-full text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/60"
      >
        <CoverPreview
          snapshot={snapshot}
          title={title}
          object={tpl.key}
          summary={t(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose || title })}
          path={`${tpl.blocks.length} ${t('templates.blocksUnit')}`}
          templateLabel={title}
          status={showExample ? 'done' : undefined}
          example={showExample && tpl.example}
        />
      </button>

      <div className="flex flex-1 flex-col justify-between gap-3 p-3.5">
        <div>
          <div className="flex items-start justify-between gap-2">
            <button
              type="button"
              onClick={onSelect}
              className="text-left text-[14px] font-semibold leading-5 text-fg transition-colors hover:text-accent-fg"
            >
              {title}
            </button>
            <span className="shrink-0 rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[10.5px] text-dim">
              {`v${tpl.version}`}
            </span>
          </div>
          <p className="mt-0.5 truncate font-mono text-[11px] text-dim">{tpl.key}</p>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-2.5">
          <div className="flex flex-wrap items-center gap-1">
            {(tpl.entrypoints ?? []).slice(0, 2).map(ep => (
              <Badge key={ep} tone="neutral">
                {t(`templates.entrypoints.${ep}`, { defaultValue: ep })}
              </Badge>
            ))}
            {tpl.skills && tpl.skills.length > 0 && (
              <Badge tone="accent">{t('templates.skillsCount', { count: tpl.skills.length })}</Badge>
            )}
          </div>
          <Button size="sm" variant="ghost" onClick={onSelect}>
            {t('templates.inspect')}
          </Button>
        </div>
      </div>
    </article>
  );
}

export function TemplateLibrary() {
  const { t } = useTranslation('reports');
  const { data, isPending, isError, refetch } = usePageTemplates();
  const [query, setQuery] = useState('');
  const [entrypoint, setEntrypoint] = useState<string>('all');
  const [showExample, setShowExample] = useState(true);
  const [selected, setSelected] = useState<PageTemplate | null>(null);

  const items = data?.items ?? [];

  const entrypointOptions = useMemo(() => {
    const counts = new Map<string, number>();
    for (const tpl of items) {
      for (const ep of tpl.entrypoints ?? []) {
        counts.set(ep, (counts.get(ep) ?? 0) + 1);
      }
    }
    return [
      { value: 'all', label: t('templates.allEntrypoints'), count: items.length },
      ...Array.from(counts.entries()).map(([ep, count]) => ({
        value: ep,
        label: t(`templates.entrypoints.${ep}`, { defaultValue: ep }),
        count,
      })),
    ];
  }, [items, t]);

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return items.filter(tpl => {
      if (entrypoint !== 'all' && !(tpl.entrypoints ?? []).includes(entrypoint)) return false;
      if (!needle) return true;
      const localizedTitle = t(`templates.titles.${tpl.key}`, { defaultValue: tpl.title });
      return (
        localizedTitle.toLowerCase().includes(needle) ||
        tpl.title.toLowerCase().includes(needle) ||
        tpl.key.toLowerCase().includes(needle) ||
        (tpl.skills ?? []).some(s => s.toLowerCase().includes(needle))
      );
    });
  }, [items, entrypoint, query, t]);

  const selectedSnapshot = useMemo(
    () => (selected ? buildTemplateSnapshot(selected, showExample, t) : undefined),
    [selected, showExample, t],
  );
  const selectedTitle = selected
    ? t(`templates.titles.${selected.key}`, { defaultValue: selected.title })
    : '';

  if (isPending) {
    return (
      <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
        {Array.from({ length: 6 }).map((_, idx) => (
          <div
            key={idx}
            className="animate-pulse overflow-hidden rounded-[12px] border border-line bg-panel"
          >
            <div className="aspect-[16/9] bg-panel-2/60" />
            <div className="space-y-2 p-3.5">
              <div className="h-4 w-2/3 rounded bg-panel-2" />
              <div className="h-3 w-1/3 rounded bg-panel-2/70" />
            </div>
          </div>
        ))}
      </div>
    );
  }

  if (isError) {
    return (
      <div className="rounded-[12px] border border-line bg-panel">
        <EmptyState
          title={t('templates.loadFailed')}
          action={
            <Button size="sm" variant="primary" onClick={() => void refetch()}>
              {t('gallery.retry')}
            </Button>
          }
        />
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <div className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <SearchBox
            value={query}
            onChange={setQuery}
            label={t('templates.searchLabel')}
            placeholder={t('templates.searchPlaceholder')}
            className="w-full sm:w-64"
          />

          <div
            role="group"
            aria-label={t('templates.previewMode')}
            className="inline-flex items-center rounded-md border border-line bg-bg/70 p-0.5 text-xs"
          >
            <button
              type="button"
              onClick={() => setShowExample(true)}
              aria-pressed={showExample}
              className={cx(
                'inline-flex items-center gap-1 rounded px-2.5 py-1 transition-colors',
                showExample ? 'bg-panel-2 font-medium text-fg' : 'text-dim hover:text-fg',
              )}
            >
              <Sparkles size={12} aria-hidden />
              {t('templates.modeExample')}
            </button>
            <button
              type="button"
              onClick={() => setShowExample(false)}
              aria-pressed={!showExample}
              className={cx(
                'rounded px-2.5 py-1 transition-colors',
                !showExample ? 'bg-panel-2 font-medium text-fg' : 'text-dim hover:text-fg',
              )}
            >
              {t('templates.modeEmpty')}
            </button>
          </div>
        </div>

        {entrypointOptions.length > 1 && (
          <ToggleChips
            single
            aria-label={t('templates.allEntrypoints')}
            options={entrypointOptions.map(opt => ({
              value: opt.value,
              label: (
                <>
                  <span>{opt.label}</span>
                  <span className="font-mono text-[10px] opacity-75">{opt.count}</span>
                </>
              ),
            }))}
            value={[entrypoint]}
            onChange={vals => setEntrypoint(vals[0] ?? 'all')}
          />
        )}
      </div>

      {filtered.length === 0 ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            title={t('templates.emptyTitle')}
            action={
              query || entrypoint !== 'all' ? (
                <Button
                  size="sm"
                  onClick={() => {
                    setQuery('');
                    setEntrypoint('all');
                  }}
                >
                  {t('gallery.resetFilters')}
                </Button>
              ) : undefined
            }
          >
            {t('templates.emptyHint')}
          </EmptyState>
        </div>
      ) : (
        <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
          {filtered.map(tpl => (
            <TemplateCard
              key={tpl.key}
              tpl={tpl}
              showExample={showExample}
              onSelect={() => setSelected(tpl)}
            />
          ))}
        </div>
      )}

      <Drawer
        open={selected !== null}
        onClose={() => setSelected(null)}
        title={selectedTitle}
        meta={selected ? `${selected.key} · v${selected.version}` : undefined}
        width="w-[min(720px,100vw)]"
      >
        {selected && (
          <div className="space-y-5">
            <div className="overflow-hidden rounded-[12px] border border-line bg-bg/50">
              <CoverPreview
                snapshot={selectedSnapshot}
                title={selectedTitle}
                object={selected.key}
                summary={t(`templates.summaries.${selected.key}`, { defaultValue: selected.purpose || selectedTitle })}
                path={`${selected.blocks.length} ${t('templates.blocksUnit')}`}
                templateLabel={selectedTitle}
                status={showExample ? 'done' : undefined}
                example={showExample && selected.example}
              />
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              {(selected.entrypoints ?? []).map(ep => (
                <Badge key={ep} tone="neutral">
                  {t(`templates.entrypoints.${ep}`, { defaultValue: ep })}
                </Badge>
              ))}
              {(selected.skills ?? []).map(sk => (
                <Badge key={sk} tone="accent">
                  {sk}
                </Badge>
              ))}
            </div>

            <section className="space-y-2">
              <h3 className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wide text-muted">
                <Layers size={13} aria-hidden />
                {t('templates.layoutTitle', { count: selected.blocks.length })}
              </h3>
              <div className="grid grid-cols-12 gap-2">
                {selected.blocks.map(blk => (
                  <div
                    key={blk.key}
                    className={cx(
                      'rounded-md border border-panel-2 bg-bg/70 p-2.5',
                      widthColSpan[blk.width] ?? 'col-span-12',
                    )}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-1">
                      <span className="text-xs font-medium text-fg">{blk.title || blk.key}</span>
                      <div className="flex items-center gap-1">
                        <Badge tone="neutral">
                          {blk.kind ? `${blk.type}:${blk.kind}` : blk.type}
                        </Badge>
                        {blk.fold && <Badge tone="warn">{t('templates.foldedBadge')}</Badge>}
                      </div>
                    </div>
                    {blk.slots.length > 0 && (
                      <p className="mt-1 font-mono text-[10.5px] text-dim">
                        {blk.slots.join(', ')}
                      </p>
                    )}
                  </div>
                ))}
              </div>
            </section>

            <section className="space-y-2">
              <h3 className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wide text-muted">
                <Blocks size={13} aria-hidden />
                {t('templates.slotsTitle', { count: selected.slots.length })}
              </h3>
              {selected.notes && <p className="text-xs leading-5 text-muted">{t(`templates.notes.${selected.key}`, { defaultValue: selected.notes })}</p>}
              <div className="overflow-hidden rounded-md border border-panel-2">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-panel-2 bg-bg/70 text-[11px] text-dim">
                    <tr>
                      <th className="px-2.5 py-1.5 font-medium">{t('templates.slotKey')}</th>
                      <th className="px-2.5 py-1.5 font-medium">{t('templates.slotLabel')}</th>
                      <th className="px-2.5 py-1.5 font-medium">{t('templates.slotSources')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-panel-2">
                    {selected.slots.map(slot => (
                      <tr key={slot.key}>
                        <td className="px-2.5 py-1.5 font-mono text-[11px] text-fg">
                          <span>{slot.key}</span>
                          {slot.required && (
                            <span className="ml-1 text-bad" title={t('templates.required')}>
                              *
                            </span>
                          )}
                        </td>
                        <td className="px-2.5 py-1.5 text-muted">{slot.label}</td>
                        <td className="px-2.5 py-1.5 font-mono text-[10.5px] text-dim">
                          {slot.sources.map(s => s.kind === '*' ? t('templates.anyReadSource') : s.pick ? `${s.kind}:${s.pick}` : s.kind).join(' · ')}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>

            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-3">
              <CopyButton text={selected.key} label={t('templates.copyKey')} showText />
              <div className="flex flex-wrap items-center gap-2">
                {(selected.entrypoints ?? []).includes('inspection') && (
                  <Link
                    to="/inspections"
                    className={buttonClass({ variant: 'secondary', size: 'sm' })}
                  >
                    {t('templates.openInspections')}
                    <ArrowUpRight size={13} aria-hidden />
                  </Link>
                )}
                <Link
                  to={`/assistant?template=${encodeURIComponent(selected.key)}`}
                  className={buttonClass({ variant: 'primary', size: 'sm' })}
                >
                  {t('templates.useInAssistant')}
                  <ArrowUpRight size={13} aria-hidden />
                </Link>
              </div>
            </div>
          </div>
        )}
      </Drawer>
    </div>
  );
}
