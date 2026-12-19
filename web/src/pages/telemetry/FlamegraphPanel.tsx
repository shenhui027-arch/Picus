import { Maximize2, RotateCcw } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercent } from '../../lib/format';
import { Button, Dialog, DialogContent, EmptyState, IconButton, SearchBox, Segmented, Switch, Tooltip } from '../../ui';
import type { ApmProfilesResult, ApmServiceSelector } from './apmApi';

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

interface ParcaNode {
  cumulative?: string | number;
  meta?: { locationIndex?: number; lineIndex?: number; function?: { name?: string } };
  children?: ParcaNode[];
}

/** Converts provider payloads into the tree used by the flame graph. */
export function normalizeFlameTree(raw: unknown): FlameNode | null {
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

  if (obj.root && typeof obj.root === 'object') {
    const graph = obj as {
      root: ParcaNode;
      locations?: { address?: string; lines?: { functionIndex?: number }[] }[];
      function?: { name?: string; nameStringIndex?: number }[];
      stringTable?: string[];
    };
    let seq = 0;
    const walk = (node: ParcaNode, isRoot = false): FlameNode => {
      const id = `parca-${seq++}`;
      const meta = node.meta;
      const location = meta && graph.locations?.[(meta.locationIndex ?? 0) - 1];
      const line = location?.lines?.[meta?.lineIndex ?? 0];
      const fn = line && graph.function?.[(line.functionIndex ?? 0) - 1];
      const name = isRoot ? 'total' : meta?.function?.name || fn?.name || graph.stringTable?.[fn?.nameStringIndex ?? 0] || location?.address || 'unknown';
      const children = node.children?.map(child => walk(child)) ?? [];
      const total = Number(node.cumulative ?? 0);
      const self = Math.max(0, total - children.reduce((sum, child) => sum + child.total, 0));
      return { id, name, total, self, children };
    };
    return walk(graph.root, true);
  }

  // Pyroscope Connect JSON uses objects with values; legacy flamebearers carry bare arrays.
  const fb = (obj.flamebearer && typeof obj.flamebearer === 'object' ? obj.flamebearer : obj) as Record<string, unknown>;
  if (Array.isArray(fb.names) && Array.isArray(fb.levels)) {
    const names = fb.names as string[];
    const levels = (fb.levels as (unknown[] | { values?: unknown[] })[]).map(level =>
      (Array.isArray(level) ? level : level?.values ?? []).map(Number),
    );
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
      <Tooltip content={`${node.name} (${formatPercent(pct, 'percent')})`}>
        <button
          type="button"
          onClick={() => onSelect(node)}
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
      </Tooltip>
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

export function profileScopeHint(scope: ApmProfilesResult['aggregation_scope'], selector: ApmServiceSelector) {
  if (!scope || scope === 'identity') return undefined;
  const namespaceMissing = selector.namespace && scope !== 'namespace';
  const environmentMissing = selector.environment && scope !== 'environment';
  return namespaceMissing || environmentMissing ? scope : undefined;
}

export function FlamegraphPanel({
  data,
  selector,
  onProfileTypeChange,
}: {
  data: ApmProfilesResult;
  selector: ApmServiceSelector;
  onProfileTypeChange: (next: string) => void;
}) {
  const { t } = useTranslation('telemetry');
  const [search, setSearch] = useState('');
  const [foldRuntime, setFoldRuntime] = useState(false);
  const [zoom, setZoom] = useState<{ root: FlameNode; node: FlameNode } | null>(null);
  const [fullscreen, setFullscreen] = useState(false);

  const root = useMemo(() => normalizeFlameTree(data.flamegraph), [data.flamegraph]);
  const zoomNode = zoom && zoom.root === root ? zoom.node : null;
  const activeRoot = zoomNode ?? root;
  const hotspots = data.hotspots ?? [];
  const total = data.total ?? activeRoot?.total ?? hotspots.reduce((s, h) => s + h.self, 0);

  const profileTypes = data.profile_types ?? [];
  const scopeHint = profileScopeHint(data.aggregation_scope, selector);

  const renderBody = (maxDepth: number) => (
    <div className="space-y-4">
      {scopeHint && <p className="text-xs text-muted">
        {data.warnings?.includes('profile_labels_unavailable') ? t('apm.warnings.profile_labels_unavailable') : t(`apm.profiling.scope.${scopeHint}`)}
      </p>}
      {(profileTypes.length > 1 || activeRoot) && (
        <div className="flex flex-wrap items-center gap-2">
          {profileTypes.length > 1 && (
            <Segmented
              value={data.profile_type ?? ''}
              onChange={id => {
                setZoom(null);
                onProfileTypeChange(id);
              }}
              label={t('apm.profiling.title')}
              options={profileTypes.map(id => ({
                value: id,
                label: (
                  <Tooltip content={id}>
                    <span>{id.split(':').slice(0, 2).join(' · ')}</span>
                  </Tooltip>
                ),
              }))}
            />
          )}
          {activeRoot && (
            <>
              <SearchBox
                value={search}
                onChange={setSearch}
                label={t('apm.profiling.searchPlaceholder')}
                placeholder={t('apm.profiling.searchPlaceholder')}
                className="min-w-[200px] flex-1 max-w-xs"
              />
              <label className="flex cursor-pointer items-center gap-2 text-xs text-muted">
                <Switch checked={foldRuntime} onCheckedChange={setFoldRuntime} />
                <span>{t('apm.profiling.foldRuntime')}</span>
              </label>
              {zoomNode && (
                <Button size="sm" variant="secondary" onClick={() => setZoom(null)}>
                  <RotateCcw size={13} aria-hidden />
                  {t('apm.profiling.resetZoom')}
                </Button>
              )}
              {!fullscreen && (
                <IconButton label={t('apm.profiling.fullscreen')} onClick={() => setFullscreen(true)} className="ml-auto">
                  <Maximize2 size={14} aria-hidden />
                </IconButton>
              )}
            </>
          )}
        </div>
      )}

      {(!data.has_data || (!root && hotspots.length === 0)) && <EmptyState title={t('apm.profiling.noData')} />}

      {activeRoot && root && data.has_data && (
        <div className="ui-scroll max-h-[420px] overflow-auto rounded-lg border border-line bg-bg p-2">
          <FlameRow
            node={activeRoot}
            rootTotal={activeRoot.total}
            search={search}
            foldRuntime={foldRuntime}
            depth={0}
            maxDepth={maxDepth}
            onSelect={node => setZoom({ root, node })}
          />
        </div>
      )}

      {hotspots.length > 0 && (
        <section className="border-t border-line pt-3" aria-label={t('apm.profiling.hotspots')}>
          <h3 className="mb-2 text-[13px] font-semibold text-fg">{t('apm.profiling.hotspots')}</h3>
          <div className="ui-scroll max-h-[360px] divide-y divide-line overflow-y-auto">
            {hotspots.map(spot => {
              const share = total > 0 ? (spot.self / total) * 100 : 0;
              return (
                <div key={spot.name} className="relative flex items-center justify-between gap-4 px-2 py-2 text-xs">
                  <div
                    aria-hidden
                    className="pointer-events-none absolute inset-y-0 left-0 bg-accent-soft/60"
                    style={{ width: `${Math.min(100, share)}%` }}
                  />
                  <Tooltip content={spot.name}>
                    <span className="relative min-w-0 truncate font-mono text-fg">
                      {spot.name}
                    </span>
                  </Tooltip>
                  <span className="relative flex shrink-0 items-center gap-3 font-mono tabular-nums text-muted">
                    <span>{formatProfileValue(spot.self, data.unit)}</span>
                    <span className="w-14 text-right text-dim">{formatPercent(share, 'percent')}</span>
                  </span>
                </div>
              );
            })}
          </div>
        </section>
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
