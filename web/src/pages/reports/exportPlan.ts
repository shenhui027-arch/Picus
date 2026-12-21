import type { ActionListBlockData, ChartBlockData, KvBlockData, KvPair, ResolvedBlock, TableBlockData, VersionExport } from './types';
import { readFrozenFigure } from './blocks/frozenFigureData';
import { formatExportInstant, resolveExportTimezone } from './format';

export function versionExportTimezone(data: VersionExport, siteTimezone?: string) {
  return resolveExportTimezone(data.snapshot.timezone, data.timezone, siteTimezone);
}

// Compatibility for older export responses. Match server/internal/pages/version_export.go
// on field names only, preserving the original spelling and order of public cells.
const privateField = /password|passwd|passphrase|credential|cookie|secret|token|authorization|api.?key|access.?key|private.?key|promql|logql|traceql|^(?:pwd|auth|args?|arguments?|tool_args|params?|parameters?|command|request_id|raw|raw_.*|query|query_text|selector|sql|url|explore_url|href|path|__proto__|constructor|prototype)$|密码|密碼|密钥|密鑰|凭据|憑據|口令|令牌|查询原文|查詢原文/i;

function isPrivateField(name: unknown) {
  return typeof name === 'string' && privateField.test(name.trim());
}

function privatePair(pair: KvPair) {
  return isPrivateField(pair.key) || isPrivateField(pair.field?.label);
}

function tablePrivacy(table: TableBlockData) {
  const source = table.columns ?? [];
  const columns = source.filter(c => !isPrivateField(c.key) && !isPrivateField(c.label));
  const names: string[] = [];
  const values = new Set<string>();
  for (const { key, label } of columns) {
    const roles = [key, label].map(s => s?.trim().toLowerCase());
    if (roles.some(role => role === 'label' || role === 'name' || role === 'key')) names.push(key);
    if (roles.includes('value')) values.add(key);
  }
  const masked = new Set(values.size ? table.rows?.filter(row =>
    names.some(key => Object.hasOwn(row, key) && isPrivateField(row[key]))) : []);
  return { columns, values, masked, restricted: columns.length !== source.length || masked.size > 0 };
}

// Older snapshots may contain drill-down targets and cells outside the public columns.
export function projectExportBlock(block: ResolvedBlock): ResolvedBlock {
  if (block.state === 'missing') return { ...block, data: undefined, takeaway: undefined };
  if (!block.data) return block;
  if (block.type === 'action_list') {
    const { items } = block.data as ActionListBlockData;
    return { ...block, data: { items: items?.map(({ kind, title, refs }) => ({ kind, title, refs })) } };
  }
  if (block.type === 'kv') {
    const { pairs } = block.data as KvBlockData;
    return { ...block, data: { pairs: pairs?.map(pair => privatePair(pair) ? { key: pair.key, label_key: pair.label_key } : pair) } };
  }
  if (block.type === 'table') {
    const table = block.data as TableBlockData;
    const { columns: visible, values, masked, restricted } = tablePrivacy(table);
    const columns = visible.map(({ key, label }) => ({ key, label }));
    const rows = (table.rows ?? []).map(row => Object.fromEntries(columns.map(({ key }) => {
      if (masked.has(row) && values.has(key)) return [key, null];
      const value = Object.hasOwn(row, key) ? row[key] : null;
      return [key, typeof value === 'string' || typeof value === 'boolean' ||
        (typeof value === 'number' && Number.isFinite(value)) ? value : null];
    })));
    const figure = restricted ? undefined : readFrozenFigure(table);
    return { ...block, data: { columns, rows, total: table.total, ...(figure && { figure }) } };
  }
  if (block.type === 'chart' || block.type === 'sparkline') {
    const { window, annotations, kind, unit, scale, orientation, palette, axis_units, time_x, stack, threshold,
      thresholds, highlight, coverage, series, categories, slices, field, points, links, nodes } = block.data as ChartBlockData;
    return { ...block, data: {
      window, annotations, kind, unit, scale, orientation, palette, axis_units, time_x, stack, threshold,
      thresholds, highlight, coverage, categories, slices, field, points, links, nodes,
      series: series?.map(({ label, label_key, label_params, points, unit, axis, semantic, polarity, coverage }) =>
        ({ label, label_key, label_params, points, unit, axis, semantic, polarity, coverage })),
    } };
  }
  return block;
}

export type OfficeChart = {
  kind: 'line' | 'bar';
  unit: string;
  horizontal?: boolean;
  axis?: { min: number; max: number; step: number };
  seriesOffset?: number;
  part?: { index: number; count: number };
  detailLabel?: string;
  data: { name: string; labels: string[]; values: number[] }[];
};

// Never convert a time gap into zero, space uneven samples equally, discard
// thresholds, or silently turn ratio data into percentage points.
export function editableChart(block: ResolvedBlock, zone: string): OfficeChart | undefined {
  if (block.type !== 'chart' || !block.data || block.truncated || block.state === 'missing') return;
  const d = block.data as ChartBlockData;
  if (d.stack || d.axis_units || d.annotations?.length || d.highlight || d.threshold ||
      d.thresholds?.length || d.coverage?.partial || d.scale || d.palette === 'signals') return;
  const categories = d.categories ?? [];
  const series = d.series ?? [];
  const units = new Set([...categories, ...series].map(s => s.unit || d.unit || ''));
  const unit = units.values().next().value ?? '';
  if (units.size !== 1 || unit === 'ratio' || unit === 'fraction') return;
  if (d.kind === 'bar' && !series.length && categories.length && categories.length <= 32 &&
      categories.every(c => c.label && !c.series && !c.semantic && Number.isFinite(c.value))) {
    return { kind: 'bar', horizontal: d.orientation === 'horizontal', unit, data: [{
      name: block.title || block.key, labels: categories.map(c => c.label), values: categories.map(c => c.value),
    }] };
  }
  if (d.kind !== 'line' || d.time_x === false || !series.length || series.length > 8 || categories.length) return;
  const points = series[0].points;
  if (!points || points.length < 2 || points.length > 1000) return;
  const step = points[1][0] - points[0][0];
  if (step < 1000 || !points.every(([at], i) => at === points[0][0] + step * i)) return;
  const labels = points.map(([at]) => formatExportInstant(at, zone));
  if (labels.includes('') || new Set(labels).size !== labels.length) return;
  const data: OfficeChart['data'] = [];
  for (const s of series) {
    if (!s.label || s.axis || s.semantic || s.coverage?.partial || s.points?.length !== points.length) return;
    const values: number[] = [];
    for (const [i, [at, value]] of s.points.entries()) {
      if (at !== points[i][0] || value == null || !Number.isFinite(value)) return;
      values.push(value);
    }
    data.push({ name: s.label, labels: [...labels], values });
  }
  return { kind: 'line', unit, data };
}

export type ExportFormat = 'pdf' | 'docx' | 'html' | 'pptx';
export type ExportIssue = {
  blockKey: string;
  format: ExportFormat;
  issue: 'missing' | 'truncated' | 'partial' | 'interactive' | 'unsupported' | 'private' | 'restricted';
  handling: 'marked' | 'static' | 'table' | 'omitted';
};

export function blockQuality(b: ResolvedBlock) {
  const data = b.data as { total?: number; rows?: unknown[]; items?: unknown[]; omitted?: number } | undefined;
  const received = b.type === 'table' ? data?.rows?.length : b.type === 'ranking' ? data?.items?.length : undefined;
  const truncated = !!b.truncated || !!data?.omitted ||
    (received !== undefined && data?.total !== undefined && data.total > received);
  const chart = b.type === 'chart' || b.type === 'sparkline' ? b.data as ChartBlockData | undefined : undefined;
  const figure = b.type === 'table' && b.data && b.state !== 'missing' ? readFrozenFigure(b.data as TableBlockData) : undefined;
  const partial = !!(chart?.coverage?.partial || chart?.series?.some(s => s.coverage?.partial || s.points?.some(([, n]) => n == null)) ||
    (figure?.component === 'OpsView' && figure.operation.partial));
  return { key: b.key, refs: b.refs ?? [], state: b.state, truncated, partial };
}

// A verification manifest carries references and observation times, not tool
// arguments, raw results or drill-down links.
export function exportPlan(data: VersionExport, format: ExportFormat = 'pdf', siteTimezone?: string) {
  const zone = versionExportTimezone(data, siteTimezone);
  const blocks = data.snapshot.blocks.map(blockQuality);
  const issues: ExportIssue[] = [];
  if (data.partial) issues.push({ format, blockKey: '', issue: 'restricted', handling: 'omitted' });
  data.snapshot.blocks.forEach((block, i) => {
    const b = blocks[i];
    const add = (issue: ExportIssue['issue'], handling: ExportIssue['handling']) =>
      issues.push({ blockKey: b.key, format, issue, handling });
    if (b.state === 'missing') { add('missing', 'marked'); return; }
    if (b.truncated) add('truncated', 'marked');
    if (b.partial) add('partial', 'marked');
    if (block.type === 'table' && block.data) {
      const table = block.data as TableBlockData;
      const { restricted } = tablePrivacy(table);
      if (restricted) add('private', 'omitted');
      if (table.figure) {
        const figure = readFrozenFigure(table);
        if (!restricted && figure && ['OpsView', 'Diagram', 'Topology'].includes(figure.component)) add('interactive', 'static');
        else add('unsupported', 'table');
      }
    }
    if (block.type === 'kv' && (block.data as KvBlockData | undefined)?.pairs?.some(privatePair)) add('private', 'omitted');
    if (block.type === 'action_list' && (block.data as ActionListBlockData | undefined)?.items?.some(item => item.command || item.path)) {
      add('private', 'omitted');
    }
    if (['chart', 'sparkline', 'topology'].includes(block.type) && !(format === 'pptx' && editableChart(block, zone))) {
      add('interactive', 'static');
    }
  });
  return {
    format, id: data.id, version: data.version, published: data.published_at, zone, language: data.language, partial: !!data.partial,
    sources: (data.snapshot.sources ?? []).map(({ ref, meta }) => ({
      ref, captured: meta?.captured_at ?? meta?.fetched_at, start: meta?.window_start, end: meta?.window_end,
    })),
    excluded: ['query', 'tool_arguments', 'private_metadata'], issues,
    blocks, affected: blocks.filter(b => b.state === 'missing' || b.truncated || b.partial),
  };
}

// Ignore the clock of export itself. A changed snapshot (including a newly
// hidden block) must never be combined with previously rendered slide DOM.
export function sameProjection(a: VersionExport, b: VersionExport) {
  return a.id === b.id && a.version === b.version && a.language === b.language && !!a.partial === !!b.partial &&
    a.timezone === b.timezone && a.status === b.status && a.template_key === b.template_key &&
    a.object === b.object && a.published_at === b.published_at &&
    JSON.stringify(a.snapshot) === JSON.stringify(b.snapshot);
}
