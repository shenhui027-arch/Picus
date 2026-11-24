import { Maximize2, RotateCcw, Search } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, EmptyState, IconButton, Input, Panel, Switch } from '../../ui';
import type { ApmProfilesResult } from './apmApi';

interface FlameNode {
  id: string;
  name: string;
  total: number;
  self: number;
  children: FlameNode[];
}

function hashIndex(text: string): number {
  let hash = 0;
  for (let i = 0; i < text.length; i += 1) {
    hash = (hash * 31 + text.charCodeAt(i)) | 0;
  }
  return Math.abs(hash) % 6;
}

const barColors = [
  'var(--color-series-1)',
  'var(--color-series-2)',
  'var(--color-series-3)',
  'var(--color-series-4)',
  'var(--color-series-5)',
  'var(--color-series-6)',
];

const runtimePattern = /^(runtime\.|std::|core::|alloc::|java\.lang\.|jdk\.|sun\.|tokio::|__)/;

/** Converts Pyroscope or generic tree JSON payloads into a uniform FlameNode tree. */
function normalizeFlameTree(raw: unknown): FlameNode | null {
  if (!raw || typeof raw !== 'object') return null;
  const obj = raw as Record<string, unknown>;

  // Case 1: recursive { name, total|value, self, children }
  if (typeof obj.name === 'string' && Array.isArray(obj.children)) {
    let seq = 0;
    const walk = (node: Record<string, unknown>): FlameNode => {
      const id = `n-${seq++}`;
      const children = Array.isArray(node.children)
        ? node.children.filter((c): c is Record<string, unknown> => Boolean(c && typeof c === 'object')).map(walk)
        : [];
      const self = typeof node.self === 'number' ? node.self : 0;
      const childSum = children.reduce((acc, c) => acc + c.total, 0);
      const explicitTotal = typeof node.total === 'number' ? node.total : typeof node.value === 'number' ? node.value : 0;
      const total = Math.max(explicitTotal, self + childSum);
      return { id, name: String(node.name || 'root'), total, self, children };
    };
    return walk(obj);
  }

  // Case 2: Pyroscope flamebearer format { names: string[], levels: number[][] }
  const fb = (obj.flamebearer && typeof obj.flamebearer === 'object' ? obj.flamebearer : obj) as Record<string, unknown>;
  if (Array.isArray(fb.names) && Array.isArray(fb.levels)) {
    const names = fb.names as string[];
    const levels = fb.levels as number[][];
    if (levels.length === 0) return null;
    interface FlatSpan {
      start: number;
      end: number;
      total: number;
      self: number;
      name: string;
      children: FlameNode[];
      id: string;
    }
    const buildLevel = (depth: number, minX: number, maxX: number, seqRef: { n: number }): FlameNode[] => {
      const level = levels[depth];
      if (!level) return [];
      const out: FlatSpan[] = [];
      let x = 0;
      for (let i = 0; i + 3 < level.length; i += 4) {
        const offset = level[i];
        const total = level[i + 1];
        const self = level[i + 2];
        const nameIdx = level[i + 3];
        x += offset;
        const end = x + total;
        if (x >= minX && end <= maxX && total > 0) {
          out.push({
            id: `fb-${seqRef.n++}`,
            start: x,
            end,
            total,
            self,
            name: names[nameIdx] ?? 'unknown',
            children: buildLevel(depth + 1, x, end, seqRef),
          });
        }
        x = end;
      }
      return out.map(({ id, name, total, self, children }) => ({ id, name, total, self, children }));
    };
    const roots = buildLevel(0, 0, Number.MAX_SAFE_INTEGER, { n: 0 });
    if (roots.length === 1) return roots[0];
    const total = roots.reduce((sum, item) => sum + item.total, 0);
    return { id: 'fb-root', name: 'all', total, self: 0, children: roots };
  }

  return null;
}

function formatProfileValue(value: number, unit?: string): string {
  if (unit === 'nanoseconds' || unit === 'ns') {
    const ms = value / 1e6;
    return ms >= 1000 ? `${(ms / 1000).toFixed(2)} s` : `${ms.toFixed(1)} ms`;
  }
  if (unit === 'bytes') {
    if (value >= 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MB`;
    if (value >= 1024) return `${(value / 1024).toFixed(1)} KB`;
    return `${Math.round(value)} B`;
  }
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(2)}M`;
  if (value >= 1_000) return `${(value / 1_000).toFixed(1)}K`;
  return String(Math.round(value));
}

function FlameRow({
  node,
  rootTotal,
  search,
  foldRuntime,
  depth,
  maxDepth,
  onSelect,
}: {
  node: FlameNode;
  rootTotal: number;
  search: string;
  foldRuntime: boolean;
  depth: number;
  maxDepth: number;
  onSelect: (n: FlameNode) => void;
}) {
  if (depth > maxDepth || rootTotal <= 0 || node.total <= 0) return null;
  const pct = (node.total / rootTotal) * 100;
  if (pct < 0.35 && depth > 0) return null;
  const query = search.trim().toLowerCase();
  const matches = query !== '' && node.name.toLowerCase().includes(query);
  const folded = foldRuntime && depth > 0 && runtimePattern.test(node.name);
  const visibleChildren = folded
    ? node.children.flatMap(child => (runtimePattern.test(child.name) ? child.children : [child]))
    : node.children;
  const color = barColors[hashIndex(node.name)];

  return (
    <div className="flex flex-col" style={{ width: `${Math.max(0.5, pct)}%` }}>
      <button
        type="button"
        onClick={() => onSelect(node)}
        title={`${node.name} (${pct.toFixed(1)}%)`}
        className={`group flex h-[22px] w-full items-center truncate border border-bg/70 px-1.5 text-left font-mono text-[11px] leading-5 transition-opacity hover:brightness-110 ${
          query && !matches ? 'opacity-35' : ''
        }`}
        style={{
          background: matches
            ? 'var(--color-warn)'
            : `color-mix(in srgb, ${color} ${folded ? 22 : 42}%, var(--color-panel-2))`,
          color: matches ? 'var(--color-bg)' : 'var(--color-fg)',
        }}
      >
        <span className="truncate">{folded ? `⋯ ${node.name}` : node.name}</span>
      </button>
      {visibleChildren.length > 0 && (
        <div className="flex w-full items-start">
          {visibleChildren.map(child => (
            <FlameRow
              key={child.id}
              node={child}
              rootTotal={node.total}
              search={search}
              foldRuntime={foldRuntime}
              depth={depth + 1}
              maxDepth={maxDepth}
              onSelect={onSelect}
            />
          ))}
        </div>
      )}
    </div>
  );
}

export function FlamegraphPanel({
  data,
  profileType,
  onProfileTypeChange,
}: {
  data: ApmProfilesResult;
  profileType: string;
  onProfileTypeChange: (next: string) => void;
}) {
  const { t } = useTranslation('telemetry');
  const [search, setSearch] = useState('');
  const [foldRuntime, setFoldRuntime] = useState(false);
  const [zoomNode, setZoomNode] = useState<FlameNode | null>(null);
  const [fullscreen, setFullscreen] = useState(false);

  const root = useMemo(() => normalizeFlameTree(data.flamegraph), [data.flamegraph]);
  const activeRoot = zoomNode ?? root;
  const hotspots = data.hotspots ?? [];
  const total = data.total ?? activeRoot?.total ?? hotspots.reduce((s, h) => s + h.self, 0);

  if (!data.has_data || (!root && hotspots.length === 0)) {
    return <EmptyState title={t('apm.profiling.noData')} />;
  }

  const profileTypes = [
    { id: 'cpu', label: t('apm.profiling.types.cpu') },
    { id: 'alloc_space', label: t('apm.profiling.types.alloc') },
    { id: 'inuse_space', label: t('apm.profiling.types.inuse') },
    { id: 'goroutines', label: t('apm.profiling.types.goroutines') },
  ];

  const renderBody = (maxDepth: number) => (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <div className="inline-flex rounded-lg border border-line bg-panel-2 p-0.5">
          {profileTypes.map(pt => (
            <button
              key={pt.id}
              type="button"
              onClick={() => {
                setZoomNode(null);
                onProfileTypeChange(pt.id);
              }}
              className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                profileType === pt.id ? 'bg-panel text-fg shadow-xs' : 'text-muted hover:text-fg'
              }`}
            >
              {pt.label}
            </button>
          ))}
        </div>
        <div className="relative min-w-[200px] flex-1 max-w-xs">
          <Search size={13} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
          <Input
            value={search}
            onChange={e => setSearch(e.target.value)}
            placeholder={t('apm.profiling.searchPlaceholder')}
            className="h-8 pl-8 text-xs"
          />
        </div>
        <label className="flex cursor-pointer items-center gap-2 text-xs text-muted">
          <Switch checked={foldRuntime} onCheckedChange={setFoldRuntime} />
          <span>{t('apm.profiling.foldRuntime')}</span>
        </label>
        {zoomNode && (
          <Button size="sm" variant="secondary" onClick={() => setZoomNode(null)}>
            <RotateCcw size={13} aria-hidden />
            {t('apm.profiling.resetZoom')}
          </Button>
        )}
        {!fullscreen && (
          <IconButton label={t('apm.profiling.fullscreen')} onClick={() => setFullscreen(true)} className="ml-auto">
            <Maximize2 size={14} aria-hidden />
          </IconButton>
        )}
      </div>

      {activeRoot && (
        <div className="overflow-x-auto rounded-lg border border-line bg-bg p-2">
          <FlameRow
            node={activeRoot}
            rootTotal={activeRoot.total}
            search={search}
            foldRuntime={foldRuntime}
            depth={0}
            maxDepth={maxDepth}
            onSelect={node => setZoomNode(node)}
          />
        </div>
      )}

      {hotspots.length > 0 && (
        <Panel title={t('apm.profiling.hotspots')} className="overflow-hidden">
          <div className="divide-y divide-line">
            {hotspots.map(spot => {
              const share = total > 0 ? (spot.self / total) * 100 : 0;
              return (
                <div key={spot.name} className="relative flex items-center justify-between gap-4 px-4 py-2 text-xs">
                  <div
                    aria-hidden
                    className="pointer-events-none absolute inset-y-0 left-0 bg-accent-soft/60"
                    style={{ width: `${Math.min(100, share)}%` }}
                  />
                  <span className="relative min-w-0 truncate font-mono text-fg" title={spot.name}>
                    {spot.name}
                  </span>
                  <span className="relative flex shrink-0 items-center gap-3 font-mono tabular-nums text-muted">
                    <span>{formatProfileValue(spot.self, data.unit)}</span>
                    <span className="w-12 text-right text-dim">{share.toFixed(1)}%</span>
                  </span>
                </div>
              );
            })}
          </div>
        </Panel>
      )}
    </div>
  );

  return (
    <>
      {renderBody(18)}
      <Dialog open={fullscreen} onOpenChange={setFullscreen}>
        <DialogContent title={`${t('apm.profiling.title')}${data.provider ? ` · ${data.provider}` : ''}`} size="lg">
          <div className="max-h-[75vh] overflow-y-auto pt-1">{renderBody(32)}</div>
        </DialogContent>
      </Dialog>
    </>
  );
}
