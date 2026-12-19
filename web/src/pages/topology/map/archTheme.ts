import { getExportChartTheme, PRESENTATION_LIGHT_THEME } from '../../../ui/chart/exportTheme';
import { createContext } from 'react';
import type { MapStatus } from './api';
import type { ArchBandItem, ArchBlock, ArchChipItem, ArchModel, ArchRow } from './archModel';
import { estimateTextWidth, type TierTone, type TierTokens } from './visual';

export const ARCH_OUTER_PAD = 24;
export const ARCH_LABEL_COL_W = 88;
export const ARCH_BAND_PAD_X = 16;
export const ARCH_BAND_PAD_Y = 14;
export const ARCH_RANK_GAP_MIN = 40;
export const ARCH_ROW_CONTENT_W = 1060;
export const ARCH_CARD_FONT_SIZE = 13;
export const ARCH_MIN_FIT_ZOOM = 11 / ARCH_CARD_FONT_SIZE;
export const ARCH_TRACK_STEP = 12;
export const ARCH_CORRIDOR_PAD = 14;
export const ARCH_NODE_GAP = 20;
export const ARCH_SYS_HEAD_H = 32;
export const ARCH_SYS_PAD_X = 12;
export const ARCH_SYS_PAD_BOTTOM = 12;
export const ARCH_CHIP_H = 24;
export const ARCH_CHIP_GAP = 8;
export const ARCH_BAND_ITEM_H = 26;
export const ARCH_BAND_ITEM_GAP = 8;

export const ARCH_FONT_SANS = PRESENTATION_LIGHT_THEME.fontSans;
export const ARCH_FONT_MONO = PRESENTATION_LIGHT_THEME.fontMono;

export function archRowTierTone(row: ArchRow): TierTone {
  if (row === 'access') return 'access';
  if (row === 'app') return 'app';
  if (row === 'middleware') return 'mw';
  if (row === 'data') return 'data';
  return 'neutral';
}

export interface ArchTierPalette extends TierTokens {
  border: string;
}

export interface ArchThemePalette {
  bg: string;
  bandLine: string;
  card: string;
  cardLine: string;
  cardHighlight: string;
  frame: string;
  frameLine: string;
  chipBg: string;
  chipLine: string;
  fg: string;
  muted: string;
  dim: string;
  sub: string;
  edge: string;
  edgeWeak: string;
  edgeStrong: string;
  accent: string;
  ok: string;
  warn: string;
  warnSoft: string;
  bad: string;
  badSoft: string;
  badText: string;
  pillBg: string;
  tiers: Record<TierTone, ArchTierPalette>;
  fontSans: string;
  fontMono: string;
}

const SCREEN_PALETTE: ArchThemePalette = {
  bg: 'var(--color-bg)',
  bandLine: 'var(--color-line)',
  card: 'var(--color-topo-card)',
  cardLine: 'var(--color-topo-card-line)',
  cardHighlight: 'color-mix(in srgb, var(--color-fg) 4.5%, transparent)',
  frame: 'var(--color-topo-frame)',
  frameLine: 'var(--color-topo-frame-line)',
  chipBg: 'var(--color-topo-card)',
  chipLine: 'var(--color-topo-card-line)',
  fg: 'var(--color-fg)',
  muted: 'var(--color-muted)',
  dim: 'var(--color-dim)',
  sub: 'var(--color-topo-sub)',
  edge: 'var(--color-topo-edge)',
  edgeWeak: 'var(--color-topo-edge-weak)',
  edgeStrong: 'var(--color-topo-edge-strong)',
  accent: 'var(--color-accent-fg)',
  ok: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  warnSoft: 'var(--color-warn-soft)',
  bad: 'var(--color-bad)',
  badSoft: 'var(--color-bad-soft)',
  badText: 'var(--color-bad-text)',
  pillBg: 'var(--color-panel)',
  tiers: {
    access: {
      fg: 'var(--color-topo-tier-access-fg)',
      soft: 'var(--color-topo-tier-access-soft)',
      wash: 'var(--color-topo-tier-access-wash)',
      line: 'var(--color-topo-tier-access-line)',
      border: 'color-mix(in srgb, var(--color-topo-tier-access-line) 14%, var(--color-line))',
    },
    app: {
      fg: 'var(--color-topo-tier-app-fg)',
      soft: 'var(--color-topo-tier-app-soft)',
      wash: 'var(--color-topo-tier-app-wash)',
      line: 'var(--color-topo-tier-app-line)',
      border: 'color-mix(in srgb, var(--color-topo-tier-app-line) 14%, var(--color-line))',
    },
    mw: {
      fg: 'var(--color-topo-tier-mw-fg)',
      soft: 'var(--color-topo-tier-mw-soft)',
      wash: 'var(--color-topo-tier-mw-wash)',
      line: 'var(--color-topo-tier-mw-line)',
      border: 'color-mix(in srgb, var(--color-topo-tier-mw-line) 14%, var(--color-line))',
    },
    data: {
      fg: 'var(--color-topo-tier-data-fg)',
      soft: 'var(--color-topo-tier-data-soft)',
      wash: 'var(--color-topo-tier-data-wash)',
      line: 'var(--color-topo-tier-data-line)',
      border: 'color-mix(in srgb, var(--color-topo-tier-data-line) 14%, var(--color-line))',
    },
    neutral: {
      fg: 'var(--color-topo-tier-neutral-fg)',
      soft: 'var(--color-topo-tier-neutral-soft)',
      wash: 'var(--color-topo-tier-neutral-wash)',
      line: 'var(--color-topo-tier-neutral-line)',
      border: 'color-mix(in srgb, var(--color-topo-tier-neutral-line) 14%, var(--color-line))',
    },
  },
  fontSans: 'var(--font-sans)',
  fontMono: 'var(--font-mono)',
};

function hexAlpha(hex: string, alpha: number): string {
  const match = /^#([0-9a-f]{6})$/i.exec(hex.trim());
  if (!match) return hex;
  const value = parseInt(match[1], 16);
  return `rgba(${(value >> 16) & 255},${(value >> 8) & 255},${value & 255},${alpha})`;
}

// Standalone SVGs have no stylesheet. Use the exact component palette as concrete values.
function exportPalette(mode: 'light' | 'dark'): ArchThemePalette {
  const theme = getExportChartTheme(mode);
  const t = theme.topology;
  function tier(tone: TierTone): ArchTierPalette {
    const key = 'tier-' + tone + '-';
    return {
      fg: t[key + 'fg'], soft: t[key + 'soft'], wash: t[key + 'wash'],
      line: t[key + 'line'], border: theme.line,
    };
  }
  return {
    bg: theme.bg, bandLine: theme.line, card: t.card, cardLine: t['card-line'],
    cardHighlight: mode === 'dark' ? hexAlpha(theme.text, 0.045) : hexAlpha(theme.panel, 0.9),
    frame: t.frame, frameLine: t['frame-line'], chipBg: t.card, chipLine: t['card-line'],
    fg: theme.text, muted: theme.muted, dim: theme.dim, sub: t.sub,
    edge: t.edge, edgeWeak: t['edge-weak'], edgeStrong: t['edge-strong'],
    accent: theme.accent, ok: theme.ok, warn: theme.warn, warnSoft: theme.warnSoft,
    bad: theme.danger, badSoft: theme.badSoft, badText: theme.badText, pillBg: theme.panel,
    tiers: { access: tier('access'), app: tier('app'), mw: tier('mw'), data: tier('data'), neutral: tier('neutral') },
    fontSans: theme.fontSans, fontMono: theme.fontMono,
  };
}

const LIGHT_PALETTE = exportPalette('light');
const DARK_PALETTE = exportPalette('dark');

export function archPalette(theme: 'screen' | 'light' | 'dark'): ArchThemePalette {
  if (theme === 'light') return LIGHT_PALETTE;
  if (theme === 'dark') return DARK_PALETTE;
  return SCREEN_PALETTE;
}

export interface ArchLabels {
  rows: Record<ArchRow, string>;
  usersLabel: string;
  topology: Record<string, string>;
  legendSync: string;
  legendAsync: string;
  legendTcp: string;
  legendManual: string;
  legendInstances: string;
  legendOk: string;
  legendWarn: string;
  legendBad: string;
  legendUnknown: string;
  moreUnits: (count: number) => string;
  orphanCount: (count: number) => string;
  observabilityCount: (count: number) => string;
}

export const DEFAULT_ARCH_LABELS_ZH: ArchLabels = {
  rows: {
    users: '用户',
    access: '接入',
    app: '应用',
    middleware: '中间件',
    data: '数据',
    observability: '可观测',
    infra: '基础设施',
  },
  usersLabel: '用户',
  topology: {
    primary_replica: '主从',
    cluster: '集群',
    split: 'FE+CN',
  },
  legendSync: '调用',
  legendAsync: '异步消息',
  legendTcp: '观测到连接',
  legendManual: '手工',
  legendInstances: '×N 实例数',
  legendOk: '正常',
  legendWarn: '降级',
  legendBad: '故障',
  legendUnknown: '无数据',
  moreUnits: count => `+${count} 个单元`,
  orphanCount: count => `另有 ${count} 个组件无拓扑连线`,
  observabilityCount: count => `${count} 个`,
};

export const DEFAULT_ARCH_LABELS_EN: ArchLabels = {
  rows: {
    users: 'Users',
    access: 'Access',
    app: 'Apps',
    middleware: 'Middleware',
    data: 'Data',
    observability: 'Observability',
    infra: 'Infrastructure',
  },
  usersLabel: 'Users',
  topology: {
    primary_replica: 'Primary-Replica',
    cluster: 'Cluster',
    split: 'FE+CN',
  },
  legendSync: 'Call',
  legendAsync: 'Async',
  legendTcp: 'Observed',
  legendManual: 'Manual',
  legendInstances: '×N instances',
  legendOk: 'Healthy',
  legendWarn: 'Degraded',
  legendBad: 'Down',
  legendUnknown: 'No data',
  moreUnits: count => `+${count} units`,
  orphanCount: count => `${count} other component${count === 1 ? '' : 's'} with no topology links`,
  observabilityCount: count => `${count} unit${count === 1 ? '' : 's'}`,
};

const DEFAULT_ARCH_LABELS_TW: ArchLabels = {
  ...DEFAULT_ARCH_LABELS_ZH,
  moreUnits: count => `+${count} 個單元`,
  orphanCount: count => `另有 ${count} 個元件無拓撲連線`,
  observabilityCount: count => `${count} 個`,
};

export const ArchLabelsContext = createContext<ArchLabels>(DEFAULT_ARCH_LABELS_ZH);

export function pickExportLabels(sampleText: string): ArchLabels {
  if (/來源|系統架構圖/.test(sampleText)) return DEFAULT_ARCH_LABELS_TW;
  const hasCjk = /[\u4e00-\u9fff]/.test(sampleText);
  if (!hasCjk && sampleText.trim().length > 0) return DEFAULT_ARCH_LABELS_EN;
  return DEFAULT_ARCH_LABELS_ZH;
}

const PROTOCOL_DISPLAY: Record<string, string> = {
  http: 'HTTP',
  https: 'HTTPS',
  grpc: 'gRPC',
  tcp: 'TCP',
  udp: 'UDP',
  mysql: 'MySQL',
  mariadb: 'MariaDB',
  postgresql: 'PostgreSQL',
  postgres: 'PostgreSQL',
  redis: 'Redis',
  valkey: 'Valkey',
  kafka: 'Kafka',
  zookeeper: 'ZooKeeper',
  clickhouse: 'ClickHouse',
  starrocks: 'StarRocks',
  doris: 'Doris',
  rabbitmq: 'AMQP',
  amqp: 'AMQP',
  elasticsearch: 'HTTP',
  mongodb: 'MongoDB',
  memcached: 'Memcached',
  etcd: 'gRPC',
  nats: 'NATS',
  messaging: 'Async',
};

/** Formats a protocol token concisely for link labels (§4.4 / §5.5). */
export function formatArchProtocol(protocol: string, port?: number): string {
  const clean = protocol.trim();
  if (!clean) return port && port > 0 ? `:${port}` : '';
  const mapped = PROTOCOL_DISPLAY[clean.toLowerCase()] ?? clean;
  if (port && port > 0 && port !== 80 && port !== 443 && port !== 8080 && port !== 8443) {
    return `${mapped} :${port}`;
  }
  return mapped;
}

export interface PlacedChipRect {
  key: string;
  label: string;
  status?: MapStatus;
  isMore?: boolean;
  x: number;
  y: number;
  w: number;
  h: number;
}

/** Keep two rows, reserving the last slot for a summary if the remainder does not fit. */
function fitChipRows<T>(
  items: T[],
  available: number,
  gap: number,
  width: (item: T) => number,
  summary: (hidden: number) => T,
): { item: T; x: number; row: number; w: number }[] {
  const placed: { item: T; x: number; row: number; w: number }[] = [];
  let x = 0;
  let row = 0;
  for (const item of items) {
    const w = Math.min(available, width(item));
    if (x + w > available) {
      if (row === 1) break;
      row = 1;
      x = 0;
    }
    placed.push({ item, x, row, w });
    x += w + gap;
  }
  if (placed.length < items.length) {
    const w = Math.min(available, width(summary(items.length - placed.length)));
    while (x + w > available) {
      x = placed.pop()!.x;
    }
    placed.push({ item: summary(items.length - placed.length), x, row, w });
  }
  return placed;
}

/** Computes exact chip rectangles inside a folded system box (shared between ArchSvg and draw.io export). */
export function layoutFoldedChips(
  block: ArchBlock,
  box: { x: number; y: number; w: number; h: number },
): PlacedChipRect[] {
  const chips = block.chips ?? [];
  const items: Pick<PlacedChipRect, 'key' | 'label' | 'status' | 'isMore'>[] = [...chips];
  const more = (count: number) => ({
    key: `${block.key}:more`, label: `+${count + (block.more ?? 0)}`, isMore: true,
  });
  const needsSummary = Boolean(block.more);
  if (needsSummary) items.push(more(0));
  const innerW = Math.max(120, box.w - ARCH_SYS_PAD_X * 2);
  const placed = fitChipRows(items, innerW, ARCH_CHIP_GAP, item => {
    const hasDot = !item.isMore && (item.status === 'bad' || item.status === 'warn');
    return Math.max(46, estimateTextWidth(item.label, 11) + 16 + (hasDot ? 10 : 0));
  }, hidden => more(hidden - Number(needsSummary)));
  return placed.map(({ item, x, row, w }) => ({
    ...item,
    x: box.x + ARCH_SYS_PAD_X + x,
    y: box.y + ARCH_SYS_HEAD_H + 4 + row * (ARCH_CHIP_H + ARCH_CHIP_GAP),
    w,
    h: ARCH_CHIP_H,
  }));
}

/** Returns the ordered members hidden behind a folded system box's `+N` chip (both cap-trimmed and row-wrapped). */
export function foldedOverflowMembers(
  block: ArchBlock,
  placedChips: PlacedChipRect[],
): ArchChipItem[] {
  const visibleKeys = new Set(placedChips.filter(c => !c.isMore).map(c => c.key));
  const allMembers = [...(block.chips ?? []), ...(block.hiddenChips ?? [])];
  return allMembers.filter(c => !visibleKeys.has(c.key));
}

export interface PlacedBandItemRect extends ArchBandItem {
  x: number;
  y: number;
  w: number;
  h: number;
}

/** Measures the horizontal chip width of a bottom-band item (observability unit or host). */
export function measureBandItemWidth(item: ArchBandItem, isInfra: boolean): number {
  if (item.summary) return item.summary === 'orphans' ? 88 : 120;
  const iconSpace = isInfra ? 18 : 0;
  const countW = item.count !== undefined ? estimateTextWidth(String(item.count), 11) + 10 : 0;
  return Math.min(256, Math.max(76, estimateTextWidth(item.label, 11.5) + 18 + iconSpace + countW));
}

export function bandSummaryLabel(item: ArchBandItem, labels: ArchLabels): string {
  if (item.summary === 'orphans') return labels.observabilityCount(item.count!);
  if (item.summary === 'units') return labels.moreUnits(item.count!);
  return item.label;
}

/** Computes wrapped item rectangles inside a bottom narrow band (shared between ArchSvg and draw.io export). */
export function layoutBandItems(
  band: ArchModel['bands'][number],
  bandBox: { x: number; y: number; w: number; h: number },
): PlacedBandItemRect[] {
  const isInfra = band.row === 'infra';
  const startX = bandBox.x + ARCH_LABEL_COL_W + ARCH_BAND_PAD_X;
  const availW = Math.max(160, bandBox.w - ARCH_LABEL_COL_W - ARCH_BAND_PAD_X * 2);
  return fitChipRows<ArchBandItem>(
    band.items, availW, ARCH_BAND_ITEM_GAP, item => measureBandItemWidth(item, isInfra),
    count => ({ key: `${band.row}:overflow`, label: '', count, summary: 'units' }),
  ).map(({ item, x, row, w }) => ({
    ...item,
    x: startX + x,
    y: bandBox.y + 10 + row * (ARCH_BAND_ITEM_H + ARCH_BAND_ITEM_GAP),
    w,
    h: ARCH_BAND_ITEM_H,
  }));
}
