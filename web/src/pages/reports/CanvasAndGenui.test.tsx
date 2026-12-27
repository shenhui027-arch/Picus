import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { strFromU8, unzipSync } from 'fflate';
import type { ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import {
  applyDraftToBlocks,
  buildRevisionPayload,
  CanvasEditBar,
  compatibleChartKinds,
  hasForbiddenInlineChars,
  initCanvasDraft,
  sortableTableColumns,
  sortTableRows,
  validateCanvasDraft,
  type CanvasEditController,
} from './CanvasEditBar';
import { PageView } from './blocks/PageView';
import { blockCountLabel } from './blocks/CoreBlocks';
import { CoverMiniVisual, pickCoverBlocks } from './blocks/Thumbnails';
import { projectExportBlock, exportPlan } from './exportPlan';
import { blockSheet } from './pptxContent';
import { buildReportDoc, buildVersionExportDoc, createReportTranslator, visibleSnapshot } from './reportDoc';
import { buildPptx } from './reportPptx';
import { buildReportDocx } from './reportWord';
import { ReportDetailPage } from './ReportDetailPage';
import { canvasRevisionPage } from './useCanvasEditSession';
import { ReportDocumentView } from './ReportDocumentView';
import { ReportInlineDeckView, ReportInlineDocumentView } from './ReportInlineViews';
import { formatTableBlockForWord } from './wordBlocks';
import type { PageDetail, PageSnapshot, ResolvedBlock, VersionExport } from './types';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const files = import.meta.glob<Record<string, unknown>>('../../locales/en/*.json', { eager: true, import: 'default' });
  const en = Object.fromEntries(Object.entries(files).map(([path, data]) => [path.split('/').at(-1)!.slice(0, -5), data]));
  const instance = createInstance();
  await instance.init({ lng: 'en', fallbackLng: false, defaultNS: 'common', resources: { en }, interpolation: { escapeValue: false } });
  return { default: instance };
});

vi.mock('../../ui/Time', async importOriginal => ({
  ...await importOriginal<typeof import('../../ui/Time')>(),
  Ago: ({ at }: { at: string }) => <time dateTime={at} />,
}));

function render(node: ReactNode, client = new QueryClient()) {
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/reports/42']}>
          <TooltipProvider>{node}</TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const visualCanvasBlock: ResolvedBlock = {
  key: 'vc-1',
  type: 'visual_canvas',
  title: 'Architecture Canvas',
  width: 'full',
  state: 'ok',
  data: {
    kind: 'visual_canvas',
    title: 'Checkout Path',
    subtitle: 'Interactive frozen canvas',
    caption: 'Captured at peak load',
    html: '<div class="canvas-card c-blue">Gateway → Order → Ledger</div>',
    height: 220,
    summary_notes: [{ field: 'Gateway', value: 'P99 42 ms' }],
    columns: [{ key: 'c1', label: 'field' }, { key: 'c2', label: 'value' }],
    rows: [{ c1: 'Gateway', c2: 'P99 42 ms' }],
    total: 1,
  },
};

const compareCardBlock: ResolvedBlock = {
  key: 'cc-1',
  type: 'compare_card',
  title: 'Canary vs Baseline',
  width: 'half',
  state: 'ok',
  data: {
    kind: 'compare_card',
    title: 'Canary vs Baseline',
    left_label: 'Before',
    right_label: 'After',
    summary: 'Error rate improved; missing metric kept as dash.',
    items: [
      { label: 'Error rate', left: 2.5, right: 0, left_display: '2.5%', right_display: '0%', delta: '-2.5 pp', tone: 'ok' },
      { label: 'Cache misses', left: null, right: null, left_display: null, right_display: null, delta: null },
    ],
  },
};

const whatIfOriginalBlock: ResolvedBlock = {
  key: 'wi-orig',
  type: 'what_if',
  title: 'Traffic Scale Simulation',
  width: 'half',
  state: 'ok',
  data: {
    kind: 'what_if',
    assumption_source: 'original_reply',
    assumption_note: 'Original reply assumption · Adjustments not saved',
    baseline: {
      controls: [{ key: 'replicas', label: 'Replicas', value: 4, display: '4', unit: '' }],
      metrics: [{ label: 'Projected CPU', value: 78, display: '78%', unit: '%', warn_at: 75, bad_at: 90 }],
    },
  },
};

const whatIfAdjustedBlock: ResolvedBlock = {
  key: 'wi-adj',
  type: 'what_if',
  title: 'User Adjusted Capacity Model',
  width: 'half',
  state: 'ok',
  data: {
    kind: 'what_if',
    assumption_source: 'user_adjusted',
    assumption_note: 'User-adjusted assumption · Non-observed',
    adjusted: {
      controls: [
        {
          key: 'replicas',
          label: 'Replicas',
          value: 8,
          display: '8',
          baseline_value: 4,
          baseline_display: '4',
          changed: true,
        },
      ],
      metrics: [
        { label: 'Projected CPU', value: 39, display: '39%', baseline_value: 78, baseline_display: '78%', unit: '%', warn_at: 75, bad_at: 90 },
        { label: 'Error budget', value: null, display: undefined, unit: '%' },
      ],
    },
  },
};

describe('Native Frozen GenUI Renderers (v0.1.6 / #836)', () => {
  it('renders visual_canvas in sandboxed iframe interactively and falls back to script-free summary in static/document exports', () => {
    const snap: PageSnapshot = {
      header: { title: 'Frozen GenUI Report' },
      blocks: [visualCanvasBlock],
      sources: [],
    };
    const interactiveHtml = render(<PageView snapshot={snap} />);
    expect(interactiveHtml).toContain('src="/canvas-sandbox.html"');
    expect(interactiveHtml).toContain('sandbox="allow-scripts"');
    // Embedded inside PageBlockCard: single crisp chrome with no nested card border or duplicate figcaption
    expect(interactiveHtml).toContain('data-canvas-embedded="true"');
    expect(interactiveHtml).not.toContain('picus-a2ui-card');
    expect(interactiveHtml).not.toContain('<figcaption');

    // Static export strips markup and renders safe summary card without iframe
    const projected = projectExportBlock(visualCanvasBlock);
    expect((projected.data as Record<string, unknown>).html).toBeUndefined();
    expect((projected.data as Record<string, unknown>).script).toBeUndefined();

    const doc = buildReportDoc(snap, 'general-analysis', 'en', 'UTC');
    const docHtml = render(<ReportDocumentView doc={doc} />);
    expect(docHtml).not.toContain('<iframe');
    expect(docHtml).toContain('Static summary');
    expect(docHtml).toContain('P99 42 ms');

    const exportManifest = exportPlan(
      { id: 1, version: 1, exported_at: '2026-12-25T10:00:00Z', timezone: 'UTC', language: 'en', status: 'done', snapshot: snap } as VersionExport,
      'html',
    );
    expect(exportManifest.issues.some(i => i.blockKey === 'vc-1' && i.handling === 'table')).toBe(true);
  });

  it('renders compare_card preserving 0 vs null (—) faithfully across Canvas, Word, and Deck', () => {
    const snap: PageSnapshot = { header: { title: 'Compare' }, blocks: [compareCardBlock], sources: [] };
    const html = render(<PageView snapshot={snap} />);
    expect(html).toContain('Before');
    expect(html).toContain('After');
    expect(html).toContain('0%');
    expect(html).toContain('-2.5 pp');
    expect(html).toContain('Cache misses');
    // Null cells must show em-dash, never coerced to 0
    expect(html).toMatch(/Cache misses<\/td><td[^>]*>—<\/td><td[^>]*>—<\/td>/);

    const t = createReportTranslator('en');
    const wordTbl = formatTableBlockForWord({ number: 1, caption: 'Canary', block: compareCardBlock }, t, 'UTC');
    expect(wordTbl?.headers).toEqual(['Metric', 'Before', 'After', 'Delta']);
    expect(wordTbl?.rows[1][1].text).toBe('—');
    expect(wordTbl?.rows[0][2].text).toBe('0%');

    const deckSheet = blockSheet({ number: 1, caption: 'Canary', block: compareCardBlock }, t, 'UTC');
    expect(deckSheet?.rows).toHaveLength(2);
  });

  it('clearly distinguishes What-If original_reply vs user_adjusted provenance badges (#836) and preserves null as —', () => {
    const snap: PageSnapshot = {
      header: { title: 'What-If Report' },
      blocks: [whatIfOriginalBlock, whatIfAdjustedBlock],
      sources: [],
    };
    const html = render(<PageView snapshot={snap} />);
    expect(html).toContain('data-whatif-provenance="original_reply"');
    expect(html).toContain('Original reply assumption · Adjustments not saved');
    expect(html).toContain('data-whatif-provenance="user_adjusted"');
    expect(html).toContain('User-adjusted assumption · Non-observed');
    expect(html).toContain('Adjusted');
    expect(html).toContain('39%');
    // Null metric output stays —
    expect(html).toMatch(/Error budget<\/span><span[^>]*>—<\/span>/);

    // Document & Word/Deck exports retain provenance note
    const doc = buildReportDoc(snap, 'general-analysis', 'en', 'UTC');
    const docHtml = render(<ReportDocumentView doc={doc} />);
    expect(docHtml).toContain('User-adjusted assumption · Non-observed');
    expect(docHtml).toContain('Original reply assumption · Adjustments not saved');

    const t = createReportTranslator('en');
    const wordAdjusted = formatTableBlockForWord({ number: 1, caption: 'Model', block: whatIfAdjustedBlock }, t, 'UTC');
    expect(wordAdjusted?.note).toContain('User-adjusted assumption');
    expect(wordAdjusted?.rows.some(r => r[2].text.includes('4 → 8'))).toBe(true);
  });

  it('keeps the original reply distinct from the saved projection on reopen, print and Office export', async () => {
    const reply = '4 replicas handle 300 req/s each.';
    const baseline = {
      controls: [{ key: 'n', label: 'Replicas', value: 4 }],
      metrics: [{ label: 'Per replica', value: 300, unit: 'req/s' }],
    };
    const excerpt: ResolvedBlock = {
      type: 'text', key: 'excerpt-42-2', refs: ['conversation_message:42'],
      width: 'full', state: 'ok', data: { body: reply },
    };
    const adjusted: ResolvedBlock = {
      ...whatIfAdjustedBlock,
      refs: ['display:sim'],
      data: {
        kind: 'what_if', assumption_source: 'user_adjusted',
        assumption_note_key: 'pages.whatIf.userAdjusted', assumption_note: 'User-adjusted assumptions · not observed metrics',
        baseline,
        adjusted: {
          controls: [{ key: 'n', label: 'Replicas', value: 8, display: 8, changed: true, baseline_value: 4, baseline_display: 4 }],
          metrics: [{ label: 'Per replica', value: 150, display: '150 req/s', unit: 'req/s' }],
        },
        columns: [{ key: 'c1', label: 'item' }, { key: 'c2', label: 'kind' }, { key: 'c3', label: 'value' }, { key: 'c4', label: 'detail' }],
        rows: [
          { c1: 'Replicas', c2: 'input', c3: 8, c4: 'key=n · range=1–16 · step=1 · baseline=4' },
          { c1: 'Per replica', c2: 'metric', c3: '150 req/s', c4: 'expr=1200/n · baseline=300 req/s' },
          { c1: 'assumption', c2: 'note', c3: 'User-adjusted assumptions · not observed metrics', c4: 'source=user_adjusted' },
        ], total: 3,
      },
    };
    const saved: VersionExport = {
      id: 1, version: 2, timezone: 'UTC', language: 'en', status: 'published', exported_at: '2026-12-25T10:00:00Z',
      snapshot: {
        header: { title: 'Capacity' }, sources: [
          { ref: 'conversation_message:42', kind: 'conversation_message', min_role: 'viewer' },
          { ref: 'display:sim', kind: 'show_ui', min_role: 'viewer', meta: { datasource: 'platform', samples: 3 } },
        ],
        blocks: [
          adjusted, excerpt,
          { ...excerpt, key: 'excerpt-17', refs: [], data: { body: 'Manual note.' } },
          { ...excerpt, key: 'excerpt-42', title: 'Operator heading', data: { body: 'Custom heading retained.' } },
        ],
      },
    };
    const original = structuredClone(saved);
    const doc = buildVersionExportDoc(saved, 'en');
    expect(blockCountLabel(adjusted)).toBe('2');
    const print = render(<ReportDocumentView doc={doc} />);
    expect(print).toContain('Assumption parameters 1');
    expect(print).toContain('Projected outputs 1');
    expect(print).not.toContain('3 samples');
    for (const html of [render(<PageView snapshot={saved.snapshot} />), print]) {
      const parameter = html.split('</tr>').find(row => row.includes('Replicas')) ?? '';
      expect(parameter.match(/>4</g)).toHaveLength(1);
      expect(parameter).toContain('>8<');
      expect(html).toContain('Original reply excerpt');
      expect(html).toContain(reply);
      expect(html).toContain('User-adjusted assumption · Non-observed');
      expect(html).toContain('150 req/s');
      expect(html).toContain('Operator heading');
    }
    async function documentXML(version: VersionExport) {
      const word = await buildReportDocx(buildVersionExportDoc(version, 'en', undefined, 'UTC', 'docx'), {
        language: 'en', timezone: 'UTC', renderFigure: async () => null,
      });
      return strFromU8(unzipSync(new Uint8Array(await word.arrayBuffer()))['word/document.xml']);
    }
    const deck = await buildPptx(null, saved, 'UTC', 'en');
    const slides = Object.entries(unzipSync(new Uint8Array(await deck.blob.arrayBuffer())))
      .filter(([name]) => /^ppt\/slides\/slide\d+\.xml$/.test(name)).map(([, bytes]) => strFromU8(bytes));
    for (const xml of [await documentXML(saved), slides.join('')]) {
      const text = xml.replace(/<[^>]*>/g, '');
      expect(text).toContain('Original reply excerpt' + reply);
      expect(text).toContain('NotesManual note.');
      expect(text).toContain('Operator headingCustom heading retained.');
      expect(text).toContain('User-adjusted assumption · Non-observed');
      expect(text).toContain('4 → 8');
      expect(text).toContain('150 req/s');
      expect(text).not.toContain('source=user_adjusted');
    }
    const noExcerpt = await documentXML({ ...saved, snapshot: { ...saved.snapshot, blocks: [adjusted] } });
    expect(noExcerpt).toContain('150 req/s');
    expect(noExcerpt).not.toContain('Original reply excerpt');
    expect(noExcerpt).not.toContain('300 req/s');
    const reset = { ...whatIfOriginalBlock, data: { kind: 'what_if', assumption_source: 'original_reply', baseline } };
    const resetText = (await documentXML({ ...saved, snapshot: { ...saved.snapshot, blocks: [reset] } })).replace(/<[^>]*>/g, '');
    expect(resetText).toContain('Original reply assumption · Adjustments not saved');
    expect(resetText).toContain('Replicas4');
    expect(resetText).toContain('300 req/s');
    expect(resetText).not.toContain('150 req/s');
    // Newly saved excerpts carry the title key even if layout changes their
    // internal keys. Restricted snapshots must never synthesize a missing quote.
    for (const [language, heading] of [['zh-CN', '原回答摘录'], ['zh-TW', '原回答摘錄'], ['en', 'Original reply excerpt']]) {
      const snapshot = { ...saved.snapshot, blocks: [adjusted, { ...excerpt, key: 'body', title_key: 'blocks.originalReplyExcerpt' }] };
      const published = buildVersionExportDoc({ ...saved, snapshot }, language);
      expect(published.sections.flatMap(s => s.blocks).find(b => b.key === 'body')?.title).toBe(heading);
    }
    const restricted = buildVersionExportDoc({
      ...saved, partial: true, snapshot: { ...saved.snapshot, sources: saved.snapshot.sources?.filter(src => src.kind === 'show_ui') },
    }, 'en');
    const html = render(<ReportDocumentView doc={restricted} />);
    expect(html).not.toContain('Original reply excerpt');
    expect(html).not.toContain(reply);
    expect(html).toContain('150 req/s');
    const revoked = buildVersionExportDoc({ ...saved, partial: true, snapshot: { ...saved.snapshot, sources: [] } }, 'en');
    expect(render(<ReportDocumentView doc={revoked} />)).not.toContain('150 req/s');
    expect(saved).toEqual(original);
  });
});

describe('WYSIWYG Canvas Edit Mode & 3-Mode View Switcher', () => {
  const blocks: ResolvedBlock[] = [
    {
      key: 'b1',
      type: 'chart',
      title: 'Latency Trend',
      width: 'two-thirds',
      state: 'ok',
      data: { kind: 'line', series: [{ label: 'P99', points: [[1000, 120], [2000, 180]] }] },
    },
    {
      key: 'b2',
      type: 'text',
      title: 'Summary Note',
      width: 'one-third',
      state: 'ok',
      data: { body: 'Observed spike during deploy.' },
    },
    {
      key: 'b3',
      type: 'callout',
      title: 'Hidden Auxiliary',
      width: 'full',
      hidden: true,
      state: 'ok',
      data: { tone: 'info', points: ['Auxiliary context'] },
    },
  ];

  it('builds atomic revision payloads with edits and order, and enforces compatible chart kinds', () => {
    expect(compatibleChartKinds(blocks[0])).toEqual(['line', 'area']);
    expect(compatibleChartKinds(blocks[1])).toEqual([]);

    const draft = initCanvasDraft(blocks);
    draft.order = ['b2', 'b1', 'b3'];
    draft.byKey.b1 = { ...draft.byKey.b1, title: 'Updated Latency', width: 'full', kind: 'area', takeaway: 'Peaked at 180ms' };
    draft.byKey.b2 = { ...draft.byKey.b2, hidden: true };

    const { payload, changeCount } = buildRevisionPayload(3, blocks, draft);
    expect(changeCount).toBe(6);
    expect(payload.version).toBe(3);
    expect(payload.order).toEqual(['b2', 'b1', 'b3']);
    expect(payload.edits).toEqual([
      { key: 'b2', hidden: true },
      { key: 'b1', title: 'Updated Latency', takeaway: 'Peaked at 180ms', width: 'full', kind: 'area' },
    ]);

    const applied = applyDraftToBlocks(blocks, draft);
    expect(applied.map(b => b.key)).toEqual(['b2', 'b1', 'b3']);
    expect((applied[1].data as { kind?: string }).kind).toBe('area');
  });

  it('hides hidden blocks in read mode & document exports, but shows collapsed strip in WYSIWYG edit mode', () => {
    const snap: PageSnapshot = { header: { title: 'Editable Report' }, blocks, sources: [] };
    const readHtml = render(<PageView snapshot={snap} />);
    expect(readHtml).toContain('Summary Note');
    expect(readHtml).not.toContain('Hidden Auxiliary');

    // visibleSnapshot omits hidden: true blocks for Document/Deck/Exports
    expect(visibleSnapshot(snap).snapshot.blocks.map(b => b.key)).toEqual(['b1', 'b2']);

    const draft = initCanvasDraft(blocks);
    const controller: CanvasEditController = {
      draft,
      draggingKey: null,
      setDraggingKey: () => {},
      updateBlock: () => {},
      moveBlock: () => {},
      reorderBlocks: () => {},
    };
    const editHtml = render(<PageView snapshot={snap} canvasEdit={controller} />);
    expect(editHtml).toContain('data-canvas-edit-grid');
    expect(editHtml).toContain('data-block-hidden="true"');
    expect(editHtml).toContain('Hidden Auxiliary');
    expect(editHtml).toContain('Show block');
  });

  it('supports table column sorting in WYSIWYG canvas edit mode with live sort preview and revision payload', () => {
    const tableBlock: ResolvedBlock = {
      key: 'tbl-1',
      type: 'table',
      title: 'Service Errors',
      width: 'full',
      state: 'ok',
      data: {
        columns: [
          { key: 'service', label: 'Service' },
          { key: 'errors', label: 'Errors' },
        ],
        rows: [
          { service: 'checkout', errors: 12 },
          { service: 'gateway', errors: 45 },
          { service: 'billing', errors: null },
        ],
        total: 3,
      },
    };
    const frozenTableBlock: ResolvedBlock = {
      key: 'tbl-fig',
      type: 'table',
      title: 'Frozen Figure',
      width: 'full',
      state: 'ok',
      data: {
        figure: { component: 'Topology' },
        columns: [{ key: 'c1', label: 'Node' }],
        rows: [{ c1: 'a' }],
      },
    };

    expect(sortableTableColumns(tableBlock).map(c => c.key)).toEqual(['service', 'errors']);
    expect(sortableTableColumns(frozenTableBlock)).toEqual([]);

    const sortedDesc = sortTableRows(
      (tableBlock.data as { rows: Record<string, unknown>[] }).rows,
      { field: 'errors', desc: true },
    );
    // Nulls stay last in both asc and desc
    expect(sortedDesc.map(r => r.service)).toEqual(['gateway', 'checkout', 'billing']);

    const draft = initCanvasDraft([tableBlock]);
    draft.byKey['tbl-1'] = { ...draft.byKey['tbl-1'], sort: { field: 'errors', desc: true } };

    const { payload, changeCount } = buildRevisionPayload(5, [tableBlock], draft);
    expect(changeCount).toBe(1);
    expect(payload.edits).toEqual([{ key: 'tbl-1', sort: { field: 'errors', desc: true } }]);

    const applied = applyDraftToBlocks([tableBlock], draft);
    expect(((applied[0].data as { rows: Record<string, unknown>[] }).rows).map(r => r.service)).toEqual([
      'gateway',
      'checkout',
      'billing',
    ]);

    const controller: CanvasEditController = {
      draft,
      draggingKey: null,
      setDraggingKey: () => {},
      updateBlock: () => {},
      moveBlock: () => {},
      reorderBlocks: () => {},
    };
    const html = render(
      <PageView snapshot={{ header: { title: 'Table Report' }, blocks: [tableBlock], sources: [] }} canvasEdit={controller} />,
    );
    expect(html).toContain('data-canvas-table-sort="tbl-1"');
    expect(html).toContain('Desc');
  });

  const page: PageDetail = {
    id: 42,
    kind: 'conversation',
    source_type: 'conversation',
    source_id: 99,
    owner_id: 7,
    visibility: 'private',
    language: 'en',
    title: 'Deploy Investigation',
    summary: 'Summary',
    object: 'checkout',
    status: 'done',
    current_version: 2,
    version: 2,
    path: '/reports/42',
    open_path: '/assistant/99',
    version_path: '/reports/42/v/2',
    published_at: '2026-12-25T10:00:00Z',
    updated_at: '2026-12-25T10:00:00Z',
    cover: null,
    partial: false,
    can_manage_visibility: true,
    can_delete: true,
    snapshot: { theme: 'executive', header: { title: 'Deploy Investigation' }, blocks: [compareCardBlock, whatIfAdjustedBlock], sources: [] },
  };

  it('keeps the edited version and snapshot together through refetches and respects loss of access', () => {
    const updated = { ...page, version: 3, current_version: 3, version_path: '/reports/42/v/3',
      snapshot: { ...page.snapshot, blocks: [] }, can_delete: false };
    const edited = canvasRevisionPage(updated, page);
    expect(edited?.version).toBe(2);
    expect(edited?.snapshot).toBe(page.snapshot);
    expect(edited?.version_path).toBe(page.version_path);
    expect(edited?.current_version).toBe(3);
    expect(edited?.can_delete).toBe(false);
    expect(canvasRevisionPage(undefined, page)).toBeUndefined();
    expect(canvasRevisionPage({ ...updated, id: 43 }, page)?.version).toBe(3);
  });

  it('renders 3-mode switcher and Edit Canvas trigger in ReportDetailPage, plus inline Document & Deck views', () => {
    const client = new QueryClient();
    client.setQueryData(['me'], { id: 7, username: 'alice', display_name: 'Alice', role: 'operator' });

    const detailMock = { isPending: false, isError: false, isSuccess: true, data: page, error: null, refetch: vi.fn() } as unknown as Parameters<typeof ReportDetailPage>[0]['detail'];
    const detailHtml = render(<ReportDetailPage pageId={42} versionNum={null} detail={detailMock} reading={false} />, client);
    expect(detailHtml).toContain('Canvas');
    expect(detailHtml).toContain('Document');
    expect(detailHtml).toContain('Deck');
    expect(detailHtml).toContain('Edit canvas');
    expect(detailHtml).toContain('report-theme-executive');

    const inlineDocHtml = render(<ReportInlineDocumentView snapshot={page.snapshot} page={page} />, client);
    expect(inlineDocHtml).toContain('data-inline-view="document"');
    expect(inlineDocHtml).toContain('A4 Document View');

    const inlineDeckHtml = render(<ReportInlineDeckView snapshot={page.snapshot} page={page} />, client);
    expect(inlineDeckHtml).toContain('data-inline-view="deck"');
    expect(inlineDeckHtml).toContain('16:9 Presentation Deck');
    expect(inlineDeckHtml).toContain('data-deck-picker');
  });

  it('validates forbidden {}[] characters inline on title/takeaway and disables Preview Diff & Save buttons', () => {
    expect(hasForbiddenInlineChars('Clean title 123')).toBe(false);
    for (const ch of ['{', '}', '[', ']']) {
      expect(hasForbiddenInlineChars(`Bad ${ch} text`)).toBe(true);
    }

    const draft = initCanvasDraft(blocks);
    expect(validateCanvasDraft(blocks, draft)).toEqual({ hasErrors: false, invalidBlocks: {} });

    draft.byKey.b1 = { ...draft.byKey.b1, title: 'Latency [P99]' };
    draft.byKey.b2 = { ...draft.byKey.b2, takeaway: 'Impact {critical}' };

    const validation = validateCanvasDraft(blocks, draft);
    expect(validation.hasErrors).toBe(true);
    expect(validation.invalidBlocks).toEqual({
      b1: { title: true },
      b2: { takeaway: true },
    });

    // Inline field errors render right beside invalid inputs in PageView
    const snap: PageSnapshot = { header: { title: 'Editable Report' }, blocks, sources: [] };
    const controller: CanvasEditController = {
      draft,
      validation,
      draggingKey: null,
      setDraggingKey: () => {},
      updateBlock: () => {},
      moveBlock: () => {},
      reorderBlocks: () => {},
    };
    const editHtml = render(<PageView snapshot={snap} canvasEdit={controller} />);
    expect(editHtml).toContain('data-canvas-field-error="title"');
    expect(editHtml).toContain('data-canvas-field-error="takeaway"');
    expect(editHtml).toContain('aria-invalid="true"');
    expect(editHtml).toContain('Title and takeaway cannot contain { } [ ]');

    // CanvasEditBar shows inline validation error and disables both Preview diff & Save as new version
    const barHtml = render(
      <CanvasEditBar
        changeCount={2}
        validationError="Title and takeaway cannot contain { } [ ]"
        canUndo
        saving={false}
        previewing={false}
        previewDiff={null}
        onClearPreview={() => {}}
        onUndo={() => {}}
        onReset={() => {}}
        onPreviewDiff={() => {}}
        onSave={() => {}}
        onCancel={() => {}}
      />,
    );
    expect(barHtml).toContain('data-canvas-validation-error=""');
    expect(barHtml).toContain('Title and takeaway cannot contain { } [ ]');
    expect(barHtml).toMatch(/<button[^>]*disabled=""[^>]*>[^<]*<svg[^>]*>[\s\S]*?<\/svg><span>Preview diff<\/span><\/button>/);
    expect(barHtml).toMatch(/<button[^>]*disabled=""[^>]*>[^<]*<svg[^>]*>[\s\S]*?<\/svg><span>Save as new version<\/span><\/button>/);

    // Clearing forbidden characters clears the error cleanly
    draft.byKey.b1 = { ...draft.byKey.b1, title: 'Latency P99' };
    draft.byKey.b2 = { ...draft.byKey.b2, takeaway: 'Impact critical' };
    expect(validateCanvasDraft(blocks, draft)).toEqual({ hasErrors: false, invalidBlocks: {} });
  });

  it('renders VisualCanvas gallery mini-preview with overflow-hidden, padding, and truncation for native and summary-table covers', () => {
    const nativeCover = pickCoverBlocks(undefined, [
      {
        key: 'vc-1',
        type: 'visual_canvas',
        title: 'order-api 连接池耗尽',
        state: 'ok',
        data: {
          kind: 'visual_canvas',
          title: 'order-api 连接池耗尽',
          subtitle: '左：checkout-web → order-api → mysql-orders 连接池排队',
          caption: '数值标注均为本轮取证（2026-12-25）',
        },
      },
    ]);
    expect(nativeCover.primaryVisual?.type).toBe('visual_canvas');
    const nativeHtml = render(<CoverMiniVisual block={nativeCover.primaryVisual!} />);
    expect(nativeHtml).toContain('data-cover-visual-canvas=""');
    expect(nativeHtml).toContain('overflow-hidden');
    expect(nativeHtml).toContain('px-2.5');
    expect(nativeHtml).toContain('truncate');
    expect(nativeHtml).toContain('checkout-web');

    // Legacy frozen VisualCanvas summary table (rows: title/subtitle/caption)
    const legacyTableCover = pickCoverBlocks(undefined, [
      {
        key: 'vc-legacy',
        type: 'table',
        title: 'order-api 连接池耗尽',
        state: 'ok',
        data: {
          columns: [
            { key: 'c1', label: 'field' },
            { key: 'c2', label: 'value' },
          ],
          rows: [
            { c1: 'title', c2: 'order-api 连接池耗尽' },
            { c1: 'subtitle', c2: '左：checkout-web → order-api 连接池耗尽导致请求排队' },
            { c1: 'caption', c2: '数值标注均为本轮取证（2026-12-25）' },
          ],
        },
      },
    ]);
    expect(legacyTableCover.primaryVisual?.type).toBe('table');
    const legacyHtml = render(<CoverMiniVisual block={legacyTableCover.primaryVisual!} />);
    expect(legacyHtml).toContain('data-cover-visual-canvas=""');
    expect(legacyHtml).toContain('overflow-hidden');
    expect(legacyHtml).toContain('truncate');
    expect(legacyHtml).toContain('checkout-web');
  });
});
