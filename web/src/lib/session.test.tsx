import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vitest';
import { uploadFile } from '../pages/terminal/workspace/api';
import { api, readSessionDraft, sessionDraft, sessionFetch, sessionGenerationHeader } from './api';
import { askAboutTrends, assistantDock, useAssistantDock } from './assistantDock';
import { followSessionChanges, followSessionExpired, useMe, type User } from './session';

vi.mock('../i18n', () => ({ default: { language: 'en', exists: () => false } }));
const first: User = { id: 1, role: 'admin', username: 'one', display_name: '', initial_password: false, must_change_password: false, session_generation: 'first' };
const second: User = { ...first, id: 2, username: 'two', session_generation: 'second' };
const cleanups: (() => void)[] = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()!();
  assistantDock.reset();
  vi.unstubAllGlobals();
});

it('drops private queries and pending selection transfers when a refreshed identity or role changes', async () => {
  for (const next of [{ ...first, display_name: 'One' }, { ...first, role: 'viewer' }, second, { ...first, session_generation: 'new-login' }]) {
    const client = new QueryClient();
    client.setQueryData(['me'], first);
    client.setQueryData(['assistant', 'conversation', '3'], { id: 3 });
    client.setQueryData(['pages', 1], { id: 1 });
    client.setQueryData(['system-public'], { site: { name: 'site' } });
    assistantDock.setConversation('3');
    askAboutTrends([{ key: 'a', label: 'A', detail: 'sample', page: { scope: '/', source: 'a', label: 'A', captured_ms: 42 } }]);
    vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json(next)));
    let refetch!: ReturnType<typeof useMe>['refetch'];
    let dock!: ReturnType<typeof useAssistantDock>;
    function Read() {
      refetch = useMe().refetch;
      dock = useAssistantDock();
      return null;
    }
    const read = () => renderToStaticMarkup(<QueryClientProvider client={client}><Read /></QueryClientProvider>);
    read();
    const session = dock.session;
    const changed = next.id !== first.id || next.role !== first.role || next.session_generation !== first.session_generation;
    expect((await refetch()).data).toEqual(changed ? null : next);
    read();
    expect(client.getQueryData(['session-state']) === 'changed').toBe(changed);
    expect(client.getQueryData(['assistant', 'conversation', '3'])).toEqual(changed ? undefined : { id: 3 });
    expect(client.getQueryData(['pages', 1])).toEqual(changed ? undefined : { id: 1 });
    expect(client.getQueryData(['system-public'])).toEqual({ site: { name: 'site' } });
    expect(dock.session).toBe(changed ? session + 1 : session);
    expect(dock.open).toBe(!changed);
    expect(dock.conversation).toBe(changed ? undefined : '3');
    expect(dock.prompt === null).toBe(changed);
    client.clear();
  }
});

function watch(user: User | null) {
  const tab = new EventTarget();
  vi.stubGlobal('window', tab);
  vi.stubGlobal('document', Object.assign(new EventTarget(), { visibilityState: 'visible' }));
  const client = new QueryClient();
  client.setQueryData(['me'], user);
  client.setQueryData(['private'], 'draft');
  cleanups.push(() => client.clear(), followSessionChanges(client), followSessionExpired(client));
  return { tab, client };
}

it('holds old JSON, multipart, XHR and stream writes behind a fresh focus check across 20 equal-role switches', async () => {
  const xhr = vi.fn();
  vi.stubGlobal('XMLHttpRequest', xhr);
  for (let i = 0; i < 20; i++) {
    const [from, to] = i % 2 ? [first, second] : [second, first];
    const { tab, client } = watch(from);
    let answer!: (value: Response) => void;
    const pending = new Promise<Response>(resolve => { answer = resolve; });
    const fetch = vi.fn(async (url: string) => url === '/api/v1/auth/me' ? pending : new Response(null, { status: 204 }));
    vi.stubGlobal('fetch', fetch);
    tab.dispatchEvent(new Event('blur'));
    tab.dispatchEvent(new Event('focus'));
    const form = new FormData();
    form.append('files', new Blob(['old attachment']), 'a.txt');
    const results = Promise.allSettled([
      api('/approvals/1', { method: 'POST', body: { answer: 'old' } }),
      sessionFetch('/api/v1/knowledge/documents', { method: 'POST', body: form }),
      uploadFile(1, '/a.txt', new File(['old attachment'], 'a.txt'), false, vi.fn(), new AbortController().signal),
      sessionFetch('/api/v1/assistant/conversations/1/messages', { method: 'POST', headers: { Accept: 'text/event-stream' } }),
    ]);
    expect(fetch.mock.calls).toEqual([['/api/v1/auth/me', expect.anything()]]);
    answer(Response.json(to));
    for (const result of await results) expect(result).toMatchObject({ status: 'rejected', reason: { code: 'auth.session_changed' } });
    expect(client.getQueryData(['me'])).toBeNull();
    expect(client.getQueryData(['private'])).toBeUndefined();
    await expect(api('/auth/logout', { method: 'POST', body: {} })).rejects.toMatchObject({ code: 'auth.session_changed' });
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(xhr).not.toHaveBeenCalled();
  }
});

it('keeps the draft after a same-identity check and binds later writes without polling me per POST', async () => {
  const { client, tab } = watch(first);
  const fetch = vi.fn(async (url: string, _init?: RequestInit) =>
    url === '/api/v1/auth/me' ? Response.json({ ...first, display_name: 'updated' }) : new Response(null, { status: 204 }));
  vi.stubGlobal('fetch', fetch);
  tab.dispatchEvent(Object.assign(new Event('storage'), { key: 'picus.sessionChanged' }));
  await api('/workflows/1', { method: 'PUT', body: { title: 'kept' } });
  await sessionFetch('/api/v1/knowledge/documents', { method: 'POST', body: new FormData() });
  expect(fetch.mock.calls.map(([url]) => url)).toEqual(['/api/v1/auth/me', '/api/v1/workflows/1', '/api/v1/knowledge/documents']);
  const headers = fetch.mock.calls.map(([, init]) => new Headers(init?.headers));
  expect(headers.map(h => h.get(sessionGenerationHeader))).toEqual([null, 'first', 'first']);
  expect(headers.map(h => h.get('Content-Type'))).toEqual([null, 'application/json', null]);
  expect(client.getQueryData(['private'])).toBe('draft');
});

it('fails closed on a lost verification and retries the check, never the write, after expiry', async () => {
  const { tab, client } = watch(first);
  const fetch = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(
    Response.json({ error: 'expired', code: 'auth.session_expired' }, { status: 401 }),
  );
  vi.stubGlobal('fetch', fetch);
  tab.dispatchEvent(new Event('blur'));
  await expect(api('/write', { method: 'DELETE' })).rejects.toMatchObject({ code: 'network.unreachable' });
  expect(client.getQueryData(['private'])).toBe('draft');
  await expect(api('/write', { method: 'DELETE' })).rejects.toMatchObject({ code: 'auth.session_changed' });
  expect(client.getQueryData(['me'])).toBeNull();
  expect(client.getQueryData(['private'])).toBeUndefined();
  expect(fetch.mock.calls.map(([url]) => url)).toEqual(['/api/v1/auth/me', '/api/v1/auth/me']);
});

it('locks a tab on a server-detected cookie race even if the browser delivered no storage or focus event', async () => {
  const { client } = watch(first);
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ error: 'changed', code: 'auth.session_changed' }, { status: 409 }));
  vi.stubGlobal('fetch', fetch);
  await expect(api('/write', { method: 'POST' })).rejects.toMatchObject({ status: 409, code: 'auth.session_changed' });
  await expect(api('/write', { method: 'POST' })).rejects.toMatchObject({ code: 'auth.session_changed' });
  expect(client.getQueryData(['session-state'])).toBe('changed');
  expect(client.getQueryData(['private'])).toBeUndefined();
  expect(fetch).toHaveBeenCalledTimes(1);
});

it('restores history drafts only to their own session, including a new login by the same person', () => {
  watch(first);
  const draft = structuredClone(sessionDraft({ rule: 'old draft' }));
  expect(readSessionDraft(draft)).toEqual({ rule: 'old draft' });
  watch({ ...first, session_generation: 'new-login' });
  expect(readSessionDraft(draft)).toBeUndefined();
  watch(second);
  expect(readSessionDraft(draft)).toBeUndefined();
});

it('ignores an obsolete response when a login announcement overtakes a pending focus check', async () => {
  const { tab, client } = watch(first);
  let answer!: (value: Response) => void;
  const old = new Promise<Response>(resolve => { answer = resolve; });
  const fetch = vi.fn().mockReturnValueOnce(old).mockResolvedValueOnce(Response.json(second));
  vi.stubGlobal('fetch', fetch);
  tab.dispatchEvent(new Event('focus'));
  tab.dispatchEvent(Object.assign(new Event('storage'), { key: 'picus.sessionChanged' }));
  await expect(api('/write', { method: 'POST' })).rejects.toMatchObject({ code: 'auth.session_changed' });
  answer(Response.json(first));
  await old;
  expect(client.getQueryData(['session-state'])).toBe('changed');
  expect(client.getQueryData(['me'])).toBeNull();
  expect(fetch.mock.calls.map(([url]) => url)).toEqual(['/api/v1/auth/me', '/api/v1/auth/me']);
});

it('keeps login and public requests independent of an authenticated generation', async () => {
  watch(null);
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ site: { name: 'test' } })).mockResolvedValueOnce(Response.json(first));
  vi.stubGlobal('fetch', fetch);
  await api('/system/public');
  await expect(api('/auth/login', { method: 'POST', body: {} })).resolves.toEqual(first);
  expect(fetch.mock.calls.map(([, init]) => new Headers(init.headers).has(sessionGenerationHeader))).toEqual([false, false]);
});
