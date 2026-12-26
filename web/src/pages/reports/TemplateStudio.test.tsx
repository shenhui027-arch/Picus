import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { MouseEvent, ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { Button, Drawer, TooltipProvider } from '../../ui';
import { compatibleSlotPicks } from '../workflows/model';
import { TemplateLibrary } from './TemplateLibrary';
import { customTemplateToPageTemplate } from './templatePreview';
import { TemplateStudioDrawer } from './TemplateStudioDrawer';
import {
  appendStudioBlock,
  appendStudioSection,
  buildLayoutSpecFromDraft,
  createBlankStudioDraft,
  createDefaultSlotForPaletteItem,
  defaultSourcesForChartKind,
  draftFromCustomTemplate,
  draftToPreviewTemplate,
  generateUniqueBlockKey,
  MAX_STUDIO_SLOTS,
  removeStudioBlock,
  STUDIO_PALETTE,
  updateStudioBlock,
  validateStudioDraft,
} from './templateStudioPalette';
import type { CustomTemplate, PageTemplate } from './types';
import { studioCloseAction } from './useTemplateStudioDraft';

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

vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return { ...ui, Drawer: vi.fn(ui.Drawer), Button: vi.fn(ui.Button) };
});

function render(node: ReactNode, client = new QueryClient()) {
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/reports?tab=templates']}>
          <TooltipProvider>{node}</TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const ts = '2026-12-25T10:00:00Z';

const samplePreset: PageTemplate = {
  key: 'service-health',
  version: 2,
  title: 'Service Health Analysis',
  purpose: 'Summarize request rate, error rate, and latency',
  category: 'analysis',
  entrypoints: ['assistant'],
  skills: [],
  slots: [{ key: 'trend', label: 'Trend', required: false, sources: [{ kind: 'query_promql', pick: 'series' }] }],
  blocks: [
    { key: 'summary', type: 'callout', title: 'Summary', width: 'full', slots: [] },
    { key: 'trend', type: 'chart', kind: 'line', title: 'Latency', width: 'half', slots: ['trend'] },
  ],
  cover: ['trend'],
  example: true,
  assistant_eligible: true,
};

const personalCustom: CustomTemplate = {
  id: 11,
  key: 'custom:11',
  name: 'Checkout Release Check',
  description: 'Personal pre-release verification layout',
  category: 'analysis',
  scope: 'personal',
  theme: 'editorial',
  base_template_key: 'service-health',
  template_key: 'service-health',
  template_version: 2,
  layout_spec: {
    layout_preset: 'editorial',
    blocks: [
      { key: 'kpi', type: 'stats', title: 'Release KPI', width: 'half', slots: [] },
      { key: 'cmp', type: 'compare_card', title: 'Canary vs Base', width: 'half', slots: [] },
    ],
    sections: [{ number: '1', title: 'Overview', block_keys: ['kpi', 'cmp'] }],
    cover: ['kpi'],
    slots: [],
  },
  bindings: {},
  owner_id: 7,
  assistant_eligible: true,
  can_edit: true,
  can_delete: true,
  created_at: ts,
  updated_at: ts,
};

const platformCustom: CustomTemplate = {
  ...personalCustom,
  id: 12,
  key: 'custom:12',
  name: 'SRE Weekly Executive',
  description: 'Shared executive platform template',
  scope: 'platform',
  theme: 'executive',
  owner_id: 1,
  can_edit: false,
  can_delete: false,
};

describe('Report Template Studio & Library', () => {
  it('renders preset, personal, and platform shared templates with studio actions based on role & permissions', () => {
    const client = new QueryClient();
    client.setQueryData(['me'], { id: 7, username: 'alice', display_name: 'Alice', role: 'operator' });
    client.setQueryData(['pages', 'templates', 'all'], { items: [samplePreset] });
    client.setQueryData(['pages', 'custom-templates', {}], { items: [personalCustom, platformCustom], total: 2 });
    client.setQueryData(['pages', 'personal-templates', 'all'], { items: [] });

    const html = render(<TemplateLibrary />, client);

    // Prominent "New blank template" button for operator
    expect(html).toContain('New blank template');
    // Scope filter chips include Personal, Platform shared, Preset
    expect(html).toContain('Platform shared');
    // Custom templates rendered with edit/fork/delete gated by can_edit / can_delete
    expect(html).toContain('Checkout Release Check');
    expect(html).toContain('SRE Weekly Executive');
    expect(html).toContain('Edit template · Checkout Release Check');
    expect(html).toContain('Delete · Checkout Release Check');
    expect(html).not.toContain('Edit template · SRE Weekly Executive');
    expect(html).not.toContain('Delete · SRE Weekly Executive');
    // Fork action available on both shared custom and preset templates
    expect(html).toContain('Fork &amp; edit · SRE Weekly Executive');
    expect(html).toContain('Fork &amp; edit');
  });

  it('hides create/fork controls for read-only viewer role', () => {
    const client = new QueryClient();
    client.setQueryData(['me'], { id: 9, username: 'bob', display_name: 'Bob', role: 'viewer' });
    client.setQueryData(['pages', 'templates', 'all'], { items: [samplePreset] });
    client.setQueryData(['pages', 'custom-templates', {}], { items: [platformCustom], total: 1 });
    client.setQueryData(['pages', 'personal-templates', 'all'], { items: [] });

    const html = render(<TemplateLibrary />, client);
    expect(html).not.toContain('New blank template');
    expect(html).not.toContain('Fork &amp; edit');
  });

  it('supports all 12 component palette slots including GenUI slots and validates studio drafts cleanly', () => {
    const types = STUDIO_PALETTE.map(p => p.type);
    expect(STUDIO_PALETTE).toHaveLength(12);
    expect(types).toContain('visual_canvas');
    expect(types).toContain('compare_card');
    expect(types).toContain('what_if');

    const draft = createBlankStudioDraft({ callout: 'Summary', stats: 'KPI', trend: 'Trend' });
    expect(validateStudioDraft(draft)).toBe('studio.validation.nameRequired');

    draft.name = 'Bad <script> Name';
    expect(validateStudioDraft(draft)).toBe('studio.validation.invalidChars');

    draft.name = 'Release Verification';
    draft.theme = 'technical';
    draft.sections = [{ id: '1', title: 'Core Metrics' }];
    draft.blocks[0].sectionId = '1';
    draft.blocks[1].width = 'one-third';
    draft.blocks.push({
      key: generateUniqueBlockKey('whatif', draft.blocks.map(b => b.key)),
      type: 'what_if',
      title: 'Capacity What-If',
      width: 'two-thirds',
      fold: true,
      slots: [],
      sectionId: '1',
    });

    expect(validateStudioDraft(draft)).toBeNull();
    const spec = buildLayoutSpecFromDraft(draft);
    expect(spec.blocks).toHaveLength(4);
    expect(spec.blocks[1].width).toBe('one-third');
    expect(spec.blocks[3]).toMatchObject({ key: 'whatif', type: 'what_if', width: 'two-thirds', fold: true });
    expect(spec.sections).toEqual([{ number: '1', title: 'Core Metrics', block_keys: ['summary', 'whatif'] }]);
    expect(spec.cover).toEqual(['kpi', 'trend']);

    const preview = draftToPreviewTemplate(draft, 'Untitled');
    expect(preview.theme).toBe('technical');
    expect(preview.blocks).toHaveLength(4);
    expect(spec.slots).toBeDefined();
    expect(spec.slots!.map(s => s.key)).toEqual(['summary', 'kpi', 'kpi_2', 'trend']);
    const trendSlot = spec.slots!.find(s => s.key === 'trend');
    expect(trendSlot?.required).toBe(true);
    expect(trendSlot?.sources).toContainEqual({ kind: 'query_promql', pick: 'series' });
    expect(spec.blocks[0].slots).toEqual(['summary']);
    expect(spec.blocks[1].slots).toEqual(['kpi', 'kpi_2']);
    expect(spec.blocks[2].slots).toEqual(['trend']);
  });

  it('accepts 15 blocks and keeps oversized saved layouts intact until explicitly reduced', () => {
    const checklist = STUDIO_PALETTE.find(item => item.type === 'checklist')!;
    let draft = createBlankStudioDraft({ callout: 'Summary', stats: 'KPI', trend: 'Trend' });
    draft.name = 'Operations';
    for (let n = 1; n <= 12; n++) draft = appendStudioBlock(draft, checklist, `Check ${n}`);
    expect(draft.blocks).toHaveLength(15);
    expect(draft.slots).toHaveLength(16);
    expect(validateStudioDraft(draft)).toBeNull();
    expect(appendStudioBlock(draft, checklist, 'Extra')).toBe(draft);

    const spec = buildLayoutSpecFromDraft(draft);
    const legacy = { ...spec, blocks: [...spec.blocks, { ...spec.blocks.at(-1)!, key: 'extra' }] };
    const reopened = draftFromCustomTemplate({ ...personalCustom, layout_spec: legacy }, [], () => '');
    expect(buildLayoutSpecFromDraft(reopened)).toEqual(legacy);
    expect(validateStudioDraft(reopened)).toBe('studio.validation.blocksRange');
    const reduced = removeStudioBlock(reopened, 'extra');
    expect(validateStudioDraft(reduced)).toBeNull();
    expect(buildLayoutSpecFromDraft(reduced)).toEqual(spec);
  });

  it('limits Markdown to two blocks without blocking other components or trimming saved notes', () => {
    const note = STUDIO_PALETTE.find(item => item.type === 'text')!;
    const draft = draftFromCustomTemplate(personalCustom, [], () => '');
    const pair = appendStudioBlock(appendStudioBlock(draft, note, 'First'), note, 'Second');
    expect(validateStudioDraft(pair)).toBeNull();
    expect(appendStudioBlock(pair, note, 'Third')).toBe(pair);
    const evidence = STUDIO_PALETTE.find(item => item.type === 'evidence')!;
    expect(appendStudioBlock(pair, evidence, 'Evidence').blocks).toHaveLength(pair.blocks.length + 1);
    const spec = buildLayoutSpecFromDraft(pair);
    spec.blocks.push({ ...spec.blocks.at(-1)!, key: 'third', title: 'Third' });
    const reopened = draftFromCustomTemplate({ ...personalCustom, layout_spec: spec }, [], () => '');
    expect(reopened.blocks.at(-1)?.title).toBe('Third');
    expect(validateStudioDraft(reopened)).toBe('studio.validation.textLimit');
    expect(validateStudioDraft(removeStudioBlock(reopened, 'third'))).toBeNull();
  });

  it('keeps checklist and evidence bindable and selects the appropriate log chart default', () => {
    let draft = draftFromCustomTemplate(personalCustom, [], () => '');
    for (const id of ['checklist', 'evidence', 'chart-bar']) {
      draft = appendStudioBlock(draft, STUDIO_PALETTE.find(item => item.id === id)!, id);
    }
    const spec = buildLayoutSpecFromDraft(draft);
    const saved = { ...personalCustom, layout_spec: spec };
    const workflow = customTemplateToPageTemplate(saved, [])!;
    const query = { type: 'query' as const, name: 'Logs', id: 'logs', position: { x: 0, y: 0 } };
    const logs = { ...query, config: { tool: 'query_logql', args: {} } };
    const stats = { ...query, config: { tool: 'log_stats', args: {} } };
    for (const key of ['checklist', 'evidence']) {
      expect(workflow.blocks.find(block => block.key === key)?.slots).toEqual([key]);
      expect(compatibleSlotPicks(workflow.slots.find(slot => slot.key === key)!, logs)).toEqual(['']);
    }
    const chart = workflow.slots.find(slot => slot.key === 'compare_chart')!;
    expect(compatibleSlotPicks(chart, stats)).toEqual(['services', 'categories']);
    const stacked = updateStudioBlock(draft, chart.key, { kind: 'stacked_bar' });
    expect(compatibleSlotPicks(stacked.slots.find(slot => slot.key === chart.key)!, stats)).toEqual(['categories', 'services']);
    const bindings = { [chart.key]: { kind: 'log_stats', pick: 'categories' } };
    const reopened = draftFromCustomTemplate({ ...saved, bindings }, [], () => '');
    expect(reopened.bindings).toEqual(bindings);
    expect(buildLayoutSpecFromDraft(reopened)).toEqual(spec);
  });

  it('keeps each Studio KPI pair independently bindable through workflow selection, reopen and removal', () => {
    const blank = createBlankStudioDraft({ callout: 'Summary', stats: 'Traffic', trend: 'Trend' });
    const stats = STUDIO_PALETTE.find(item => item.type === 'stats')!;
    const added = appendStudioBlock(blank, stats, 'Metrics');
    const block = added.blocks.at(-1)!;
    const renamed = updateStudioBlock(added, block.key, { title: 'Errors' });
    const [first, second] = block.slots!;
    const bindings = {
      [first]: { kind: 'query_promql', pick: 'value' },
      [second]: { kind: 'query_logql', pick: 'count' },
    };
    const saved = { ...personalCustom, layout_spec: buildLayoutSpecFromDraft(renamed), bindings };
    for (const key of [first, second]) {
      expect(saved.layout_spec.slots!.find(slot => slot.key === key)?.sources).toContainEqual(bindings[key]);
    }
    const workflow = customTemplateToPageTemplate(saved, [])!;
    const metrics = workflow.slots.filter(slot => block.slots!.includes(slot.key));
    expect(metrics.map(slot => slot.label)).toEqual(['Errors 1', 'Errors 2']);
    const query = { name: 'Query', type: 'query' as const, position: { x: 0, y: 0 } };
    expect(compatibleSlotPicks(metrics[0], {
      ...query, id: 'requests', config: { tool: 'query_promql', args: { instant: true } },
    })).toEqual(['value']);
    expect(compatibleSlotPicks(metrics[1], {
      ...query, id: 'errors', config: { tool: 'query_logql', args: {} },
    })).toEqual(['count']);

    const reopened = draftFromCustomTemplate(saved, [], () => '');
    expect(reopened.bindings).toEqual(bindings);
    expect(buildLayoutSpecFromDraft(reopened)).toEqual(saved.layout_spec);
    const removed = removeStudioBlock(reopened, block.key);
    expect(removed.bindings).toEqual({});
    expect(removed.slots).toEqual(blank.slots);

    const legacy = buildLayoutSpecFromDraft(blank);
    legacy.blocks[1].slots = ['kpi'];
    legacy.slots = legacy.slots!.filter(slot => slot.key !== 'kpi_2');
    legacy.slots[1].label = 'Traffic';
    const original = { kpi: bindings[first] };
    const repaired = draftFromCustomTemplate({ ...saved, layout_spec: legacy, bindings: original }, [], () => '');
    expect(repaired.slots).toEqual(blank.slots);
    expect(repaired.bindings).toEqual(original);
    expect(legacy.blocks[1].slots).toEqual(['kpi']);

    while (legacy.slots.length < MAX_STUDIO_SLOTS) {
      legacy.slots.push({ ...blank.slots[0], key: `extra_${legacy.slots.length}` });
    }
    const full = draftFromCustomTemplate({ ...saved, layout_spec: legacy, bindings: original }, [], () => '');
    expect(validateStudioDraft(full)).toBe('studio.validation.slotsLimit');
    const freed = removeStudioBlock(full, 'summary');
    expect(validateStudioDraft(freed)).toBeNull();
    expect(freed.blocks[0].slots).toEqual(['kpi', 'kpi_2']);
    const almostFull = removeStudioBlock(freed, 'trend');
    expect(almostFull.slots).toHaveLength(MAX_STUDIO_SLOTS - 1);
    expect(appendStudioBlock(almostFull, stats, 'Errors')).toBe(almostFull);
  });

  it('attaches bindable default slots to every palette item and adapts chart kind sources', () => {
    const usedKeys: string[] = [];
    for (const item of STUDIO_PALETTE) {
      const slot = createDefaultSlotForPaletteItem(item.keyPrefix, item, item.id, usedKeys);
      expect(slot).not.toBeNull();
      expect(slot!.sources.length).toBeGreaterThan(0);
      usedKeys.push(slot!.key);
    }
    expect(defaultSourcesForChartKind('line')).toContainEqual({ kind: 'query_promql', pick: 'series' });
    expect(defaultSourcesForChartKind('heatmap')).toEqual([{ kind: 'query_promql', pick: 'histogram' }]);
    expect(defaultSourcesForChartKind('bar')).toContainEqual({ kind: 'query_promql', pick: 'vector.topk' });
    expect(defaultSourcesForChartKind('gauge')).toContainEqual({ kind: 'query_promql', pick: 'value' });
  });

  it('keeps sections distinct after a deletion and preserves translated title keys on save', () => {
    const remaining = draftFromCustomTemplate({
      ...personalCustom,
      layout_spec: {
        ...personalCustom.layout_spec!,
        sections: [{ number: '2', title_key: 'overview', block_keys: ['kpi'] }],
      },
    }, [samplePreset], () => 'Overview');
    const draft = appendStudioSection(remaining, 'Comparison');
    draft.blocks[1].sectionId = draft.sections[1].id;
    expect(buildLayoutSpecFromDraft(draft).sections).toEqual([
      { number: '1', title_key: 'overview', block_keys: ['kpi'] },
      { number: '2', title: 'Comparison', block_keys: ['cmp'] },
    ]);
  });

  it('guards edited metadata, block order and unfinished sections, but allows closing a clean draft', () => {
    const draft = draftFromCustomTemplate(personalCustom, [samplePreset], () => '');
    const reordered = { ...draft, blocks: [...draft.blocks].reverse() };
    expect(studioCloseAction(draft, { ...draft }, '', false)).toBe('close');
    expect(studioCloseAction(draft, { ...draft, description: 'Revised' }, '', false)).toBe('confirm');
    expect(studioCloseAction(draft, reordered, '', false)).toBe('confirm');
    expect(studioCloseAction(draft, draft, 'Next section', false)).toBe('confirm');
    expect(studioCloseAction(draft, reordered, '', true)).toBe('ignore');
    expect(reordered.blocks.map(block => block.key)).toEqual(['cmp', 'kpi']);
  });

  it('keeps fork feedback and its dismiss action in the drawer header, separate from save and cancel', () => {
    const draft = draftFromCustomTemplate(personalCustom, [samplePreset], (_s, idx) => `Section ${idx + 1}`);
    expect(draft.editingId).toBe(11);
    expect(draft.theme).toBe('editorial');
    expect(draft.blocks.map(b => b.key)).toEqual(['kpi', 'cmp']);
    expect(draft.sections).toEqual([{ id: '1', title: 'Overview', titleKey: undefined }]);

    const client = new QueryClient();
    client.setQueryData(['me'], { id: 1, username: 'admin', display_name: 'Admin', role: 'admin' });
    render(
      <TemplateStudioDrawer open forked template={personalCustom} presets={[samplePreset]} onClose={() => {}} />,
      client,
    );
    const drawer = vi.mocked(Drawer).mock.calls.at(-1)![0];
    const header = render(drawer.meta);
    const footer = render(drawer.footer);
    expect(header).toContain('role="status"');
    expect(header).toContain('aria-label="Dismiss"');
    expect(footer).not.toContain('role="status"');
    expect(footer).toContain('Save changes');
    expect(footer).toContain('Cancel');
  });

  it('submits the original microsecond version once and keeps the editor open on conflict', async () => {
    const original = { ...personalCustom, updated_at: '2026-12-25T10:00:00.123456Z' };
    const latest = { ...original, description: 'Saved elsewhere', updated_at: '2026-12-25T10:00:00.123457Z' };
    const request = vi.fn<typeof fetch>().mockResolvedValue(Response.json({
      code: 'pages.template_conflict', error: 'conflict', params: { latest },
    }, { status: 409 }));
    const close = vi.fn();
    const saved = vi.fn();
    vi.stubGlobal('fetch', request);
    try {
      render(<TemplateStudioDrawer open template={original} presets={[samplePreset]} onClose={close} onSaved={saved} />);
      const drawer = vi.mocked(Drawer).mock.calls.at(-1)![0];
      vi.mocked(Button).mockClear();
      render(drawer.footer);
      const save = vi.mocked(Button).mock.calls.find(([props]) => props.variant === 'primary')![0];
      const first = save.onClick!({} as MouseEvent<HTMLButtonElement>);
      save.onClick!({} as MouseEvent<HTMLButtonElement>);
      drawer.onClose();
      await first;
      expect(request).toHaveBeenCalledOnce();
      expect(request.mock.calls[0][0]).toBe('/api/v1/pages/templates/custom/11');
      expect(JSON.parse(String(request.mock.calls[0][1]?.body))).toMatchObject({
        expected_updated_at: original.updated_at, description: original.description, bindings: {},
      });
      expect(close).not.toHaveBeenCalled();
      expect(saved).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
