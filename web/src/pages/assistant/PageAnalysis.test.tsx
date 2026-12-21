import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { useA2uiReply, type A2uiReply } from '../../genui/context';
import type { SelectionRef } from '../../genui/selection';
import assistant from '../../locales/en/assistant.json';
import { TooltipProvider } from '../../ui';
import { originGroupCount } from './draft';
import { PageAnalysis, pageAnalyses } from './PageAnalysis';
import type { Message, Step } from './types';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));
const rendered: A2uiReply[] = [];
vi.mock('../../genui/ShownUi', async importOriginal => ({
  ...await importOriginal<typeof import('../../genui/ShownUi')>(),
  ShownUi() {
    rendered.push(useA2uiReply());
    return null;
  },
}));

const source = (scope: string, label: string): SelectionRef => ({
  kind: 'page', page: { captured_ms: 1_700_000_000_000, scope, source: 'requests', label, detail: 'private raw payload' },
});
const question = (id: number, selections?: SelectionRef[]): Message => ({
  id, role: 'user', content: 'What changed?', status: 'complete', error: '', notice: '', model_name: '', run_id: null,
  created_at: '2026-12-03T00:00:00Z', selections,
});
const step = { kind: 'tool', name: 'show_ui', status: 'ok', id: 99, arguments: { components: [{ id: 'root', component: 'Table' }] } } as Step;
const reply = (id: number, status: Message['status'] = 'complete'): Message => ({
  ...question(id), role: 'assistant', status, model_name: 'Test', steps: [step],
});

it('follows only explicit source chains and local in-panel followups across completed UI turns', () => {
  const history = [
    question(1, [source('/topology', 'A'), source('/traces', 'B'), source('/traces', 'C')]), reply(2),
    question(3, [{ kind: 'table', message_id: 2, step_id: 99, component_id: 'root', rows: [2] }]), reply(4),
    question(5), reply(6),
    question(7), reply(8),
    question(9, [source('/devices', 'D')]), reply(10, 'failed'),
    question(11, [source('/devices', 'E')]), reply(12, 'streaming'),
    question(13, [source('/devices', 'F')]), { ...reply(14), steps: [{ ...step, arguments: {} }] },
    question(15, [{ kind: 'message', message_id: 900 }]), reply(16),
  ];
  const panels = pageAnalyses(history, new Map([[5, 4]]));
  expect(panels.map(panel => panel.reply.id)).toEqual([2, 4, 6]);
  expect(panels[2].origins).toHaveLength(3);
  expect(originGroupCount(panels[2].origins)).toBe(2);
  expect(pageAnalyses(history.slice(2), new Map())).toEqual([]);
});

it('renders masked origins and scopes selections to the displayed historical reply without enabling actions', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant } } });
  const [turn] = pageAnalyses([question(1, [source('/traces', 'Slow request'), {
    kind: 'report', report: { id: 3, version: 5, key: 'service/x' }, field: 'rows', rows: [1],
  }]), reply(2)], new Map());
  const onSelect = vi.fn();
  const onAction = vi.fn();
  const own = { ref: { kind: 'message' as const, message_id: 2 }, label: 'here' };
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><QueryClientProvider client={new QueryClient()}><MemoryRouter><TooltipProvider>
      <PageAnalysis historical turn={turn} onSelect={onSelect} onAction={onAction}
        selections={[own, { ref: { kind: 'message', message_id: 99 }, label: 'elsewhere' }]} />
    </TooltipProvider></MemoryRouter></QueryClientProvider></I18nextProvider>,
  );
  expect(html).toContain('Slow request');
  expect(html).toContain('/traces');
  expect(html).toContain('/reports/3/v/5?block=service%2Fx');
  expect(html).not.toContain('private raw payload');
  expect(rendered.at(-1)).toMatchObject({ historical: true, messageId: 2, selections: [own], onSelect, onAction: undefined });
  expect(onSelect).not.toHaveBeenCalled();
  expect(onAction).not.toHaveBeenCalled();
});
