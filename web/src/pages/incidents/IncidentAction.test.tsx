import { QueryClient, QueryClientProvider, QueryObserver } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vitest';
import { takeoverInput, useIncidentAction } from './api';
import { incidentDetailQuery } from './detailQueries';

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const incidents = (await import('../../locales/en/incidents.json')).default;
  await i18n.init({ lng: 'en', resources: { en: { incidents } } });
  return { default: i18n };
});

afterEach(() => vi.unstubAllGlobals());

it.each(['', 'alice'])('refreshes a conflicting claim from "%s" and waits for a new confirmation', async original => {
  const client = new QueryClient();
  const query = incidentDetailQuery('21');
  const detail = (assignee: string) => ({ incident: { id: 21, assignee, assignee_name: assignee ? 'On call' : '' }, timeline: [], group: null });
  client.setQueryData(query.queryKey, detail(original));
  const fetcher = vi.fn()
    .mockResolvedValueOnce(Response.json({
      code: 'incidents.assigned_to_other', error: 'conflict', params: { assignee: 'bob', assignee_name: 'On call' },
    }, { status: 409 }))
    .mockResolvedValueOnce(Response.json(detail('bob')));
  vi.stubGlobal('fetch', fetcher);
  const observer = new QueryObserver(client, query);
  const unsubscribe = observer.subscribe(() => {});
  let submit!: ReturnType<typeof useIncidentAction>['mutateAsync'];
  function Probe() {
    submit = useIncidentAction('21').mutateAsync;
    return null;
  }
  try {
    renderToStaticMarkup(<QueryClientProvider client={client}><Probe /></QueryClientProvider>);
    const path = '/api/v1/incidents/21';
    const first = original ? takeoverInput(original, original)! : { action: 'acknowledge' } as const;
    await expect(submit(first)).rejects.toMatchObject({ status: 409, code: 'incidents.assigned_to_other' });
    expect(fetcher.mock.calls).toEqual([
      [path + '/acknowledge', expect.objectContaining({ method: 'POST', body: JSON.stringify(original ? { takeover: true, expected_assignee: original } : {}) })],
      [path, expect.objectContaining({ method: 'GET' })],
    ]);
    const current = observer.getCurrentResult().data!.incident.assignee;
    expect(current).toBe('bob');
    // The same display name cannot make the previous confirmation valid.
    expect(takeoverInput(original, current)).toBeNull();
    expect(takeoverInput(current, '')).toBeNull();

    // A poll begun before the confirmed handoff may finish after its response.
    let finish!: (response: Response) => void;
    fetcher.mockReturnValueOnce(new Promise<Response>(resolve => { finish = resolve; }))
      .mockResolvedValueOnce(Response.json(detail('carol')));
    const poll = observer.refetch();
    await submit(takeoverInput(current, current)!);
    expect(fetcher).toHaveBeenLastCalledWith(path + '/acknowledge', expect.objectContaining({
      method: 'POST', body: JSON.stringify({ takeover: true, expected_assignee: 'bob' }),
    }));
    finish(Response.json(detail('bob')));
    await poll;
    expect(observer.getCurrentResult().data!.incident.assignee).toBe('carol');
  } finally {
    unsubscribe();
    client.clear();
  }
});
