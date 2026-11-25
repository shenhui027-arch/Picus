import { evidenceRowCount } from './format';
import type {
  CalloutBlockData,
  EvidenceBlockData,
  Interpolation,
  PageSnapshot,
  RankingBlockData,
  ResolvedBlock,
  ResolvedField,
  TableBlockData,
} from './types';

export interface SlidePaginationMeta {
  title: string;
  titleFallback: string;
  appendixTitle: string;
  partLabel: (part: number, total: number) => string;
  cleanText: (raw: string) => string;
  resolveLabel: (key?: string, fallback?: string, params?: Record<string, unknown>) => string;
  defaultBlockTitle: (block: ResolvedBlock) => string;
}

export interface SlideSpec {
  id: string;
  kind: 'cover' | 'visual' | 'split' | 'table' | 'appendix';
  title: string;
  subtitle?: string;
  columns: 1 | 2;
  blocks: ResolvedBlock[];
  spans: number[];
  pageNumber: number;
  totalPages: number;
  cover?: {
    summary: string;
    rawSummary: string;
    summaryKey?: string;
    points: { raw: string; clean: string }[];
    tone: string;
    badges: ResolvedField[];
    interpolations?: Interpolation[];
    /** Leading visual panel mirrored as a cover preview thumbnail (kept in full on later slides). */
    previewBlock?: ResolvedBlock;
  };
}

const WIDTH_COLS: Record<string, number> = {
  full: 12,
  'two-thirds': 8,
  half: 6,
  'one-third': 4,
};

const HERO_KPI_TYPES = new Set(['stats', 'scorecard', 'comparison']);

function chunkArray<T>(arr: T[], size: number): T[][] {
  const chunks: T[][] = [];
  for (let i = 0; i < arr.length; i += size) {
    chunks.push(arr.slice(i, i + size));
  }
  return chunks;
}

function expandOversizedBlock(
  block: ResolvedBlock,
  meta: SlidePaginationMeta,
): { block: ResolvedBlock; subtitle?: string; kind: SlideSpec['kind'] }[] {
  if (block.type === 'table' && block.data) {
    const data = block.data as TableBlockData;
    const rows = data.rows ?? [];
    if (rows.length > 8) {
      const chunks = chunkArray(rows, 8);
      return chunks.map((slice, idx) => ({
        kind: 'table',
        subtitle: meta.partLabel(idx + 1, chunks.length),
        block: {
          ...block,
          key: `${block.key}__p${idx + 1}`,
          data: { ...data, rows: slice },
        },
      }));
    }
  }
  if (block.type === 'ranking' && block.data) {
    const data = block.data as RankingBlockData;
    const items = data.items ?? [];
    if (items.length > 7) {
      const chunks = chunkArray(items, 7);
      return chunks.map((slice, idx) => ({
        kind: 'visual',
        subtitle: meta.partLabel(idx + 1, chunks.length),
        block: {
          ...block,
          key: `${block.key}__p${idx + 1}`,
          data: { ...data, items: slice },
        },
      }));
    }
  }
  return [{ kind: block.type === 'table' ? 'table' : 'visual', block }];
}

/**
 * Splits a PageSnapshot into 16:9 presentation slides ("one theme per slide"):
 * - Slide 1 (Cover): Action Title + executive summary + bullet points + leading hero KPIs.
 * - Slides 2..N-1: Dedicated visual/table slides or paired narrow panels (width sum <= 12).
 * - Appendix slide(s): Evidence table rows cleaned of interactive artifacts.
 */
export function paginateSlides(
  snapshot: PageSnapshot,
  localizedBlocks: ResolvedBlock[],
  meta: SlidePaginationMeta,
): SlideSpec[] {
  const { header } = snapshot;
  const rawSummary = meta.resolveLabel(header.summary_key, header.summary);
  const headerSummary = meta.cleanText(rawSummary);
  const headerPoints = (header.points ?? [])
    .map(pt => ({ raw: pt, clean: meta.cleanText(pt) }))
    .filter(item => item.clean.length > 0);

  const verdictTone =
    header.verdict === 'root_cause'
      ? 'ok'
      : header.verdict === 'no_fault'
        ? 'info'
        : header.verdict === 'inconclusive'
          ? 'warn'
          : undefined;
  let tone = header.tone && ['ok', 'warn', 'bad', 'info'].includes(header.tone) ? header.tone : verdictTone ?? 'info';
  const summaryTrimmed = headerSummary.trim();
  let mergedCallout = false;
  const bodyBlocks: ResolvedBlock[] = [];

  for (const block of localizedBlocks) {
    if (!mergedCallout && summaryTrimmed && block.type === 'callout') {
      const data = (block.data ?? {}) as CalloutBlockData;
      const pts = data.points ?? [];
      const repeatsSummary =
        (pts.length === 0 && (block.title ?? '').trim() === summaryTrimmed) ||
        (pts.length === 1 && (pts[0] ?? '').trim() === summaryTrimmed);
      if (repeatsSummary) {
        if (!header.tone && !verdictTone && data.tone && ['ok', 'warn', 'bad', 'info'].includes(data.tone)) {
          tone = data.tone;
        }
        mergedCallout = true;
        continue;
      }
    }
    bodyBlocks.push(block);
  }

  // Separate evidence blocks into appendix slides so primary slides stay focused on insights & charts.
  const evidenceBlocks: ResolvedBlock[] = [];
  const mainBlocks: ResolvedBlock[] = [];
  for (const block of bodyBlocks) {
    if (block.type === 'evidence') evidenceBlocks.push(block);
    else mainBlocks.push(block);
  }

  // Extract leading KPI blocks for the cover slide (up to 4 rollup stats or 1 scorecard/comparison/strip).
  const heroBlocks: ResolvedBlock[] = [];
  let cursor = 0;
  while (cursor < mainBlocks.length && heroBlocks.length < 4) {
    const candidate = mainBlocks[cursor];
    if (!HERO_KPI_TYPES.has(candidate.type) || candidate.state === 'missing') break;
    if (heroBlocks.length > 0 && candidate.type !== 'stats') break;
    heroBlocks.push(candidate);
    cursor += 1;
    if (candidate.type !== 'stats') break;
  }

  let rest = mainBlocks.slice(cursor);
  const hasCoverNarrative =
    Boolean(headerSummary) ||
    headerPoints.length > 0 ||
    (header.badges?.length ?? 0) > 0 ||
    heroBlocks.length > 0;

  // A lone chart can share the cover. Keep other panels in the normal pagination flow.
  if (!hasCoverNarrative && rest.length === 1 && rest[0].type === 'chart') {
    heroBlocks.push(rest[0]);
    rest = rest.slice(1);
  }

  // Mirror the first visual panel (chart / sparkline / topology) as a cover thumbnail when
  // the cover has no visual hero block yet, keeping the full-size version in the deck flow.
  const hasHeroVisual = heroBlocks.some(
    b => b.type === 'chart' || b.type === 'sparkline' || b.type === 'topology',
  );
  const previewBlock = !hasHeroVisual
    ? rest.find(
        b =>
          (b.type === 'chart' || b.type === 'sparkline' || b.type === 'topology') &&
          b.state !== 'missing' &&
          b.data,
      )
    : undefined;

  const slides: Omit<SlideSpec, 'pageNumber' | 'totalPages'>[] = [
    {
      id: 'slide-cover',
      kind: 'cover',
      title: meta.title || meta.titleFallback,
      columns: 1,
      blocks: heroBlocks,
      spans: heroBlocks.map(() => 12),
      cover: {
        summary: headerSummary,
        rawSummary,
        summaryKey: header.summary_key,
        points: headerPoints,
        tone,
        badges: (header.badges ?? []).slice(0, 4),
        interpolations: header.interpolations,
        previewBlock,
      },
    },
  ];

  // Expand oversized blocks first, then pack adjacent narrow panels (<= 12 cols) into split slides.
  const queue = rest.flatMap(b => expandOversizedBlock(b, meta));
  for (let i = 0; i < queue.length; i += 1) {
    const cur = queue[i];
    const next = queue[i + 1];
    const curCols = WIDTH_COLS[cur.block.width] ?? 12;
    const nextCols = next ? (WIDTH_COLS[next.block.width] ?? 12) : 12;

    const canPair =
      next &&
      !cur.subtitle &&
      !next.subtitle &&
      cur.block.type !== 'table' &&
      next.block.type !== 'table' &&
      curCols <= 8 &&
      nextCols <= 8 &&
      curCols + nextCols <= 12;

    if (canPair) {
      const leftTitle = meta.defaultBlockTitle(cur.block);
      const rightTitle = meta.defaultBlockTitle(next.block);
      const spanSum = curCols + nextCols;
      const spans =
        spanSum === 12
          ? [curCols, nextCols]
          : curCols === nextCols
            ? [6, 6]
            : curCols > nextCols
              ? [8, 4]
              : [4, 8];
      slides.push({
        id: `slide-${cur.block.key}-${next.block.key}`,
        kind: 'split',
        title: leftTitle === rightTitle ? leftTitle : `${leftTitle} · ${rightTitle}`,
        columns: 2,
        blocks: [cur.block, next.block],
        spans,
      });
      i += 1;
    } else {
      slides.push({
        id: `slide-${cur.block.key}`,
        kind: cur.kind,
        title: meta.defaultBlockTitle(cur.block),
        subtitle: cur.subtitle,
        columns: 1,
        blocks: [cur.block],
        spans: [12],
      });
    }
  }

  // Appendix slide(s) for evidence rows.
  for (const evBlock of evidenceBlocks) {
    const evData = (evBlock.data ?? {}) as EvidenceBlockData;
    const rows = evData.rows ?? [];
    if (rows.length === 0) continue;
    const chunks = chunkArray(rows, 8);
    chunks.forEach((slice, idx) => {
      const stateCounts = new Map<string, number>();
      let total = 0;
      for (const row of slice) {
        const count = evidenceRowCount(row);
        stateCounts.set(row.state, (stateCounts.get(row.state) ?? 0) + count);
        total += count;
      }
      slides.push({
        id: `slide-appendix-${evBlock.key}-${idx + 1}`,
        kind: 'appendix',
        title: meta.defaultBlockTitle(evBlock) || meta.appendixTitle,
        subtitle: chunks.length > 1 ? meta.partLabel(idx + 1, chunks.length) : undefined,
        columns: 1,
        blocks: [
          {
            ...evBlock,
            key: `${evBlock.key}__a${idx + 1}`,
            data: { ...evData, rows: slice, counts: Object.fromEntries(stateCounts), total },
          },
        ],
        spans: [12],
      });
    });
  }

  const totalPages = slides.length;
  return slides.map((slide, idx) => ({
    ...slide,
    pageNumber: idx + 1,
    totalPages,
  }));
}

export const coverPreviewKey = (blockKey: string) => `cover:${blockKey}`;

export function coverPreviewChartSize(hasKpis: boolean): { width: number; height: number } {
  return hasKpis ? { width: 452, height: 212 } : { width: 540, height: 320 };
}

/** Computes target pixel dimensions for ECharts SSR SVG inside a 1280x720 presentation slide. */
export function slideChartSize(
  slide: SlideSpec,
  blockIdx: number,
): { width: number; height: number } {
  if (slide.kind === 'cover') {
    return { width: 1120, height: 260 };
  }
  if (slide.columns === 2) {
    const span = slide.spans[blockIdx] ?? 6;
    const width = span >= 8 ? 720 : span <= 4 ? 360 : 540;
    return { width, height: 320 };
  }
  return { width: 1120, height: 360 };
}
