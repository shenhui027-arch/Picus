import { createContext } from 'react';
import type { MapStatus } from './api';
import type { ArchBandItem, ArchBlock, ArchChipItem, ArchModel, ArchRow } from './archModel';
import { estimateTextWidth, type TierTone, type TierTokens } from './visual';

export const ARCH_OUTER_PAD = 24;
export const ARCH_LABEL_COL_W = 88;
export const ARCH_BAND_PAD_X = 16;
export const ARCH_BAND_PAD_Y = 14;
export const ARCH_RANK_GAP_MIN = 40;
export const ARCH_ROW_CONTENT_W = 1200;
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

export const ARCH_FONT_SANS =
  "'Segoe UI', -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', sans-serif";
export const ARCH_FONT_MONO =
  "'Cascadia Mono', 'SF Mono', Consolas, 'Liberation Mono', Menlo, monospace";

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

const DARK_PALETTE: ArchThemePalette = {
  bg: '#101112',
  bandLine: '#333638',
  card: '#1b1d1f',
  cardLine: '#3a3d40',
  cardHighlight: 'rgba(255,255,255,0.045)',
  frame: '#151617',
  frameLine: '#2c2e30',
  chipBg: '#1b1d1f',
  chipLine: '#3a3d40',
  fg: '#f3f4f3',
  muted: '#b5b9bd',
  dim: '#999fa5',
  sub: '#a7adb0',
  edge: '#858c92',
  edgeWeak: '#636a70',
  edgeStrong: '#b5b9bd',
  accent: '#cefa46',
  ok: '#6dceaa',
  warn: '#f7bc63',
  warnSoft: '#352b1c',
  bad: '#ff7e79',
  badSoft: '#362323',
  badText: '#ff9792',
  pillBg: '#1b1d1f',
  tiers: {
    access: { fg: '#6dcfdf', soft: '#2c3c48', wash: '#10161a', line: '#3c6d77', border: '#293039' },
    app: { fg: '#89bafa', soft: '#31394c', wash: '#12151c', line: '#4a6284', border: '#2b2e3b' },
    mw: { fg: '#b1ce8e', soft: '#303a29', wash: '#151a13', line: '#637653', border: '#383f35' },
    data: { fg: '#ec9ac4', soft: '#413443', wash: '#171319', line: '#7c526a', border: '#322c37' },
    neutral: { fg: '#aeb8ca', soft: '#373844', wash: '#141519', line: '#5d626d', border: '#2e2e38' },
  },
  fontSans: ARCH_FONT_SANS,
  fontMono: ARCH_FONT_MONO,
};

const LIGHT_PALETTE: ArchThemePalette = {
  bg: '#ffffff',
  bandLine: '#e2e8f0',
  card: '#ffffff',
  cardLine: '#b6c2d2',
  cardHighlight: 'rgba(255,255,255,0.9)',
  frame: '#f4f6fa',
  frameLine: '#d9e0ea',
  chipBg: '#ffffff',
  chipLine: '#b6c2d2',
  fg: '#0f172a',
  muted: '#475569',
  dim: '#64748b',
  sub: '#5b6b82',
  edge: '#64748b',
  edgeWeak: '#8493a8',
  edgeStrong: '#334155',
  accent: '#486800',
  ok: '#0b7a53',
  warn: '#b45309',
  warnSoft: '#fef5e0',
  bad: '#c62828',
  badSoft: '#fdecec',
  badText: '#991b1b',
  pillBg: '#ffffff',
  tiers: {
    access: { fg: '#0c7599', soft: '#e7f1f5', wash: '#f3f8fa', line: '#86bacc', border: '#cddbe6' },
    app: { fg: '#2460b7', soft: '#e9eff8', wash: '#f4f7fb', line: '#92b0db', border: '#cfd9e8' },
    mw: { fg: '#527132', soft: '#eff4e8', wash: '#f7f9f4', line: '#acc393', border: '#d8e0d1' },
    data: { fg: '#a13170', soft: '#f6eaf1', wash: '#faf5f8', line: '#d098b8', border: '#d8d6e3' },
    neutral: { fg: '#5a6475', soft: '#eff0f1', wash: '#f7f7f8', line: '#adb2ba', border: '#d3dae3' },
  },
  fontSans: ARCH_FONT_SANS,
  fontMono: ARCH_FONT_MONO,
};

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
