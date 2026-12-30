import { QueryClient, QueryClientProvider, QueryObserver } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { MouseEvent, ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api, ApiError } from '../../lib/api';
import notify from '../../locales/en/notify.json';
import en from '../../locales/en/workflows.json';
import { Button, StaleStrip, TooltipProvider } from '../../ui';
import { runPollInterval, type Definition, type Run, type Workflow } from './api';
import { sameRevision } from './model';
import { EditorPage } from './Editor';
import { useHistoryStack } from './history';
import { RunPage } from './RunView';
import { RunDialog } from './runs';

const { start, cancel, refetch, state, editor } = vi.hoisted(() => ({
  editor: { isError: false, isFetchedAfterMount: true },
  start: vi.fn(), cancel: vi.fn(), refetch: vi.fn(), state: { isError: false, isFetchedAfterMount: true, run: undefined as Run | undefined },
}));

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../lib/leave', () => ({ useLeaveGuard: () => ({ held: false }) }));
vi.mock('./Canvas', () => ({ Canvas: () => null, dragType: 'workflow-step' }));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui, Button: vi.fn(ui.Button), StaleStrip: vi.fn(ui.StaleStrip),
    DialogContent: ({ title, children }: { title: string; children: ReactNode }) => <section>{title}{children}</section>,
  };
});
vi.mock('./api', async importOriginal => {
  const actual = await importOriginal<typeof import('./api')>();
  return {
    ...actual,
    useWorkflow: (id: number | null) => ({ ...actual.useWorkflow(id), ...(id === null ? {} : editor) }),
    useStartRun: () => ({ reset: vi.fn(), mutate: start }),
    useCancelRun: () => ({ mutate: cancel }),
    useRun: () => ({
      ...state, refetch, dataUpdatedAt: Date.parse('2026-12-01T09:30:00Z'),
      data: state.run ?? {
        id: 8, workflow_id: 5, workflow_name: 'Daily check', version: 2, trigger_kind: 'manual',
        status: 'running', created_at: '2026-12-01T09:29:00Z', started_at: '2026-12-01T09:29:00Z',
      },
    }),
  };
});

async function render(path: string, role = 'operator') {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { workflows: en, notify } } });
  const client = new QueryClient();
  const definition: Definition = { trigger: { type: 'manual', position: { x: 0, y: 0 } }, steps: [], edges: [] };
  client.setQueryData(['me'], { role });
  client.setQueryData(['workflows', 'one', 5], { id: 5, name: 'Daily check', version: 3, definition, updated_at: '' });
  client.setQueryData(['workflows', 'version', 5, 2], { version: 2, definition, created_at: '2026-12-01T09:00:00Z' });
  vi.mocked(Button).mockClear();
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider>
          <MemoryRouter initialEntries={[path]}>
            <Routes>
              <Route path="/workflows/:id" element={<EditorPage />} />
              <Route path="/workflows/:id/runs/:runId" element={<RunPage />} />
            </Routes>
          </MemoryRouter>
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return {
    html,
    button: (label: string) => vi.mocked(Button).mock.calls.find(([props]) => [props.children].flat().includes(label))?.[0],
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  state.isError = false;
  state.isFetchedAfterMount = true;
  state.run = undefined;
  editor.isError = false;
  editor.isFetchedAfterMount = true;
});

afterEach(() => vi.unstubAllGlobals());

it('restores the graph synchronously when a delete removes both edges and nodes in one batch', () => {
  let history!: ReturnType<typeof useHistoryStack<number>>;
  function Probe() {
    history = useHistoryStack(0);
    return null;
  }
  renderToStaticMarkup(<Probe />);
  history.record(1);
  history.record(2, 'delete');
  history.record(3, 'delete');
  history.breakCoalesce();
  history.record(4, 'delete');
  expect(history.undo()).toBe(3);
  expect(history.undo()).toBe(1);
  expect(history.redo()).toBe(3);
  expect(history.redo()).toBe(4);
});

it('offers no run on v2 history and pins the request to v3 in the current editor', async () => {
  const historical = await render('/workflows/5?version=2');
  expect(historical.button(en.editor.run)).toBeUndefined();
  const current = await render('/workflows/5');
  const run = current.button(en.editor.run);
  expect(run?.disabled).toBe(false);
  run?.onClick?.({} as MouseEvent<HTMLButtonElement>);
  expect(start).toHaveBeenCalledWith({ version: 3, inputs: {} }, expect.anything());
});

it('allows cancellation only after a successful read and offers retry on a failed poll', async () => {
  state.isFetchedAfterMount = false;
  expect((await render('/workflows/5/runs/8')).button(en.run.cancel)).toBeUndefined();
  state.isFetchedAfterMount = true;
  expect((await render('/workflows/5/runs/8')).button(en.run.cancel)).toBeDefined();
  state.isError = true;
  const stale = await render('/workflows/5/runs/8');
  expect(stale.html).toContain('Daily check');
  expect(stale.button(en.run.cancel)).toBeUndefined();
  expect(stale.html).toContain(en.retry);
  vi.mocked(StaleStrip).mock.calls.at(-1)?.[0].onRetry?.();
  expect(refetch).toHaveBeenCalledOnce();
  expect(cancel).not.toHaveBeenCalled();
});

it('keeps the approval link but hides the MCP request and private tool output from viewers', async () => {
  const now = new Date().toISOString();
  const input = { action: 'mcp.call', mcp_tool: 'mcp_tickets_create', reason: 'reason-marker', mcp_arguments: { title: 'argument-marker' } };
  state.run = {
    id: 8, workflow_id: 5, workflow_name: 'Daily check', version: 2, trigger_kind: 'manual', trigger: null, triggered_by: 'ops',
    status: 'failed', reason_code: '', reason_params: null, created_at: now, started_at: now, finished_at: now,
    definition: {
      trigger: { type: 'manual', position: { x: 0, y: 0 } }, edges: [],
      steps: [{ id: 'p', type: 'propose', name: 'File ticket', position: { x: 200, y: 0 }, config: input }],
    },
    steps: [{
      step_id: 'p', type: 'propose', name: 'File ticket', status: 'failed', reason_code: 'action_failed', reason_params: null,
      input, output: { request_id: 42, status: 'failed', error_text: 'error-marker', result: { detail: 'result-marker' } },
      output_truncated: false, started_at: now, finished_at: now,
    }],
  };
  const viewer = await render('/workflows/5/runs/8', 'viewer');
  expect(viewer.html).toContain('mcp_tickets_create');
  expect(viewer.html).toContain('/approvals?scope=all&amp;id=42');
  expect(viewer.button(en.run.edit)).toBeUndefined();
  const operator = await render('/workflows/5/runs/8');
  for (const marker of ['argument-marker', 'reason-marker', 'error-marker', 'result-marker']) {
    expect(viewer.html).not.toContain(marker);
    expect(operator.html).toContain(marker);
  }
});

it('separates canceled deliveries from sent and unconfirmed ones, then stops polling on a late receipt', async () => {
  const now = new Date().toISOString();
  const deliveries = [
    { id: 1, channel: 'Mail', recipient: 'a@example.org', status: 'sent', error: '' },
    { id: 2, channel: 'Mail', recipient: 'b@example.org', status: 'failed', error: '', error_code: 'notify.delivery_abandoned', error_params: { reason: 'workflow_cancelled' } },
    { id: 3, channel: 'Ops', recipient: '', status: 'skipped', error: '', error_code: 'notify.delivery_unknown' },
  ];
  const run: Run = {
    id: 8, workflow_id: 5, workflow_name: 'Daily check', version: 2, trigger_kind: 'manual', trigger: null, triggered_by: 'ops',
    status: 'cancelled', reason_code: 'cancelled', reason_params: null, created_at: now, started_at: now, finished_at: now,
    definition: {
      trigger: { type: 'manual', position: { x: 0, y: 0 } }, edges: [],
      steps: [{ id: 'n', type: 'notify', name: 'Notify', position: { x: 200, y: 0 }, config: { channel_id: 0, title: '', text: '' } }],
    },
    steps: [{
      step_id: 'n', type: 'notify', name: 'Notify', status: 'unknown', reason_code: 'delivery_unknown', reason_params: null,
      input: null, output: { deliveries }, output_truncated: false, started_at: now, finished_at: now,
    }],
  };
  state.run = run;
  const { html } = await render('/workflows/5/runs/8');
  expect(html).toContain(notify.status.sent);
  expect(html).toContain(notify.stopReason.workflow_cancelled);
  expect(html).toContain(notify.status.unknown);
  expect(html).not.toContain(notify.status.skipped);
  expect(runPollInterval(run)).toBe(5000);
  expect(runPollInterval({ ...run, finished_at: new Date(Date.now() - 80_000).toISOString() })).toBe(false);
  deliveries[2] = { id: 3, channel: 'Ops', recipient: '', status: 'sent', error: '' };
  expect(runPollInterval(run)).toBe(false);
  const late = await render('/workflows/5/runs/8');
  expect(late.html).not.toContain(notify.status.unknown);
  expect(late.html).toContain(en.reason.delivery_unknown);
});

it('keeps the reviewed inputs visible and blocks a form whose version changed', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { workflows: en } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <RunDialog
        open version={2} changed unavailable={false} inputs={['old_target']} incident={false} dirty={false}
        error={null} pending={false} onClose={vi.fn()} onRun={start}
      />
    </I18nextProvider>,
  );
  expect(html).toContain('v2');
  expect(html).toContain('old_target');
  expect(html).toContain(en.run.changed);
  expect(vi.mocked(Button).mock.calls.find(([props]) => props.type === 'submit')?.[0].disabled).toBe(true);
});

it('invalidates both save and delete reviews when the object disappears or changes without a version bump', () => {
  const reviewed = { id: 5, version: 2, name: 'Night check', enabled: true, updated_at: '2026-12-01T09:00:00Z' };
  expect(sameRevision(reviewed, { ...reviewed })).toBe(true);
  for (const edit of [{ version: 3 }, { name: 'Day check' }, { enabled: false }, { updated_at: '2026-12-01T09:00:01Z' }]) {
    expect(sameRevision(reviewed, { ...reviewed, ...edit })).toBe(false);
  }
  expect(sameRevision(reviewed, undefined)).toBe(false);
});

it('blocks manual runs before a slow opening read and after its 503, then allows a verified retry', async () => {
  const client = new QueryClient();
  const queryKey = ['workflows', 'one', 5];
  client.setQueryData(queryKey, { id: 5, version: 3 });
  let respond!: (response: Response) => void;
  const slow = new Promise<Response>(resolve => { respond = resolve; });
  const fetcher = vi.fn().mockReturnValueOnce(slow).mockResolvedValueOnce(Response.json({ id: 5, version: 3 }));
  vi.stubGlobal('fetch', fetcher);
  const observer = new QueryObserver(client, { queryKey, queryFn: () => api<Workflow>('/workflows/5'), retry: false });
  const unsubscribe = observer.subscribe(() => {});
  const runButton = async () => {
    const read = observer.getCurrentResult();
    editor.isFetchedAfterMount = read.isFetchedAfterMount;
    editor.isError = read.isError;
    return (await render('/workflows/5')).button(en.editor.run);
  };
  try {
    const opening = observer.refetch({ cancelRefetch: false });
    const cached = await runButton();
    expect(cached?.disabled).toBe(true);
    cached?.onClick?.({} as MouseEvent<HTMLButtonElement>);
    respond(Response.json({ error: 'unavailable' }, { status: 503 }));
    const failed = await opening;
    expect(failed.error).toBeInstanceOf(ApiError);
    expect((failed.error as ApiError).status).toBe(503);
    const stale = await runButton();
    expect(stale?.disabled).toBe(true);
    stale?.onClick?.({} as MouseEvent<HTMLButtonElement>);
    expect(start).not.toHaveBeenCalled();
    await observer.refetch();
    expect((await runButton())?.disabled).toBe(false);
    editor.isFetchedAfterMount = false;
    expect((await render('/workflows/new')).button(en.editor.save)?.disabled).toBe(false);
  } finally {
    unsubscribe();
    client.clear();
  }
});
