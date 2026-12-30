import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Children, isValidElement, type ComponentProps, type ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { afterEach, expect, it, vi } from 'vitest';
import { loadDocumentI18n } from '../../i18n';
import { DialogContent, Switch, TooltipProvider } from '../../ui';
import { InspectionsPage } from './InspectionsPage';
import { TaskDialog } from './TaskDialog';
import type { Result, Run, Task } from './api';

// Render portal contents inline so the server render exercises the actual page and form.
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui,
    Drawer: ({ open, title, meta, actions, children }: ComponentProps<typeof ui.Drawer>) =>
      open ? <aside>{title}{meta}{actions}{children}</aside> : null,
    DialogContent: vi.fn(({ children }: ComponentProps<typeof ui.DialogContent>) => <>{children}</>),
    Switch: vi.fn(ui.Switch),
  };
});

const i18n = await loadDocumentI18n('en', ['inspections', 'ui']);
const stamp = '2026-12-29T04:00:00Z';
const task: Task = {
  id: 77, name: 'Morning', checks: [{ id: 'disk' }], device_ids: [1, 5001], interval_minutes: 1440,
  enabled: true, next_run_at: null, created_at: stamp, created_by: 'operator', last_run: null,
};

function render(client: QueryClient, children: ReactNode, url = '/inspections') {
  client.setQueryData(['me'], { role: 'operator' });
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[url]}><TooltipProvider>{children}</TooltipProvider></MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

afterEach(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

it('opens archived task links outside the active list and never offers a new run', () => {
  const client = new QueryClient();
  client.setQueryData(['inspections', 'tasks'], { items: [], total: 0 });
  const archived = { ...task, enabled: false, archived_at: stamp };
  const show = (last_run: Run | null) => {
    client.setQueryData(['inspections', 'tasks', task.id], { ...archived, last_run });
    if (last_run) client.setQueryData(['inspections', 'run', last_run.id], { run: last_run, results: [] });
    return render(client, <InspectionsPage />, '/inspections?task=77');
  };
  const run: Run = {
    id: 91, task_id: 77, trigger: 'schedule', triggered_by: '', status: 'done',
    created_at: stamp, started_at: stamp, finished_at: stamp,
    counts: { pass: 0, fail: 1, warn: 1, nodata: 3 },
    progress: { requested: 5, completed: 5, covered: 2, skipped: 1, failed: 2 },
  };
  client.setQueryData(['pages', 'by-source', 'inspection_run', run.id], { items: [{ id: 8, path: '/reports/8' }] });
  const html = show(run);
  expect(html).toContain('Archived');
  expect(html).toContain('History');
  expect(html).toContain('href="/reports/8"');
  expect(html).not.toContain('Run “Morning” now');
  expect([...html.matchAll(/<dd\b[^>]*>(\d+)<\/dd>/g)].map(match => match[1])).toEqual(['5', '5', '2', '1', '2']);
  const legacy = show({ ...run, id: 90, status: 'failed', progress: null });
  expect(legacy).toContain('This run did not finish');
  expect(legacy).not.toContain('Run again');
  expect(legacy).not.toContain('Devices requested');
  expect(show(null)).not.toContain('Run now');
  client.setQueryData(['inspections', 'tasks'], { items: [{ ...task, enabled: false }], total: 1 });
  const disabled = render(client, <InspectionsPage />, '/inspections?task=77');
  expect(disabled).toContain('Disabled');
  expect(disabled).toContain('Run now');
  expect(render(client, <InspectionsPage />, '/inspections?task=7.7e1')).not.toContain('<aside>');
});

it('ranks and counts the full report before rendering just the first page of results', () => {
  const client = new QueryClient();
  const run: Run = {
    id: 92, task_id: task.id, trigger: 'schedule', triggered_by: '', status: 'done',
    created_at: stamp, started_at: stamp, finished_at: stamp,
    counts: { pass: 50, fail: 1, warn: 0, nodata: 0 }, progress: null,
  };
  const results = Array.from({ length: 51 }, (_, index): Result => {
    const id = index + 1;
    const status = id === 51 ? 'fail' : 'pass';
    return {
      id, device_id: id, device_name: `host-${id}`, check_id: 'disk', status, previous_status: '',
      unit: 'percent', warn: 80, fail: 90, error_code: '', error_text: '', incident_id: null,
      readings: [{ target: '/', value: status === 'fail' ? 98 : 42, text: '', error: '', status }],
    };
  });
  client.setQueryData(['inspections', 'tasks'], { items: [{ ...task, device_ids: [], last_run: run }], total: 1 });
  client.setQueryData(['inspections', 'run', run.id], { run, results });
  const html = render(client, <InspectionsPage />, '/inspections?task=77');
  expect(html.match(/>host-\d+</g)).toHaveLength(50);
  expect(html).toContain('>host-51<');
  expect(html).not.toContain('>host-50<');
  expect(html).toContain(i18n.t('ui:pagination.range', { from: 1, to: 50, total: 51 }));
});

it('preserves a target beyond the inventory limit when saving and disabling a task', async () => {
  const client = new QueryClient();
  const first = { id: 1, name: 'first', status: 'online' };
  client.setQueryData(['devices'], { items: [first], total: 1 });
  client.setQueryData(['devices', 'inspection-targets', 0, ''], { items: [first], next_after: 1 });
  client.setQueryData(['inspections', 'checks'], { items: [{ id: 'disk', targets: 'none', unit: 'percent', warn: 80, fail: 90 }] });
  client.setQueryData(['inspections', 'tasks'], { items: [task], total: 1 });
  const writes: unknown[] = [];
  vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
    writes.push([url, init.method, JSON.parse(String(init.body))]);
    return Response.json(task);
  });
  const html = render(client, <TaskDialog open task={task} onClose={() => {}} />);
  expect(html).toContain('#5001');
  expect(html).toContain(i18n.t('ui:pagination.next'));
  expect(html).not.toContain(i18n.t('inspections:errors.device_not_found'));
  const children = vi.mocked(DialogContent).mock.calls[0][0].children;
  const form = Children.toArray(children).find(child => isValidElement(child) && child.type === 'form');
  if (!isValidElement<ComponentProps<'form'>>(form)) throw new Error('Missing inspection form');
  form.props.onSubmit?.({ preventDefault() {} } as Parameters<NonNullable<ComponentProps<'form'>['onSubmit']>>[0]);
  await vi.waitFor(() => expect(writes).toHaveLength(1));
  vi.mocked(Switch).mockClear();
  render(client, <InspectionsPage />);
  vi.mocked(Switch).mock.calls[0][0].onCheckedChange?.(false);
  await vi.waitFor(() => expect(writes).toEqual([true, false].map(enabled => [
    '/api/v1/inspections/tasks/77', 'PUT', expect.objectContaining({ enabled, device_ids: [1, 5001] }),
  ])));
});
