import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vitest';
import { askAboutTrends, assistantDock, useAssistantDock } from './assistantDock';
import { useMe, type User } from './session';

vi.mock('../i18n', () => ({ default: { language: 'en' } }));
afterEach(() => {
  assistantDock.reset();
  vi.unstubAllGlobals();
});

it('drops private queries and pending selection transfers when a refreshed identity or role changes', async () => {
  const first: User = { id: 1, role: 'admin', username: 'one', display_name: '', initial_password: false, must_change_password: false };
  for (const next of [{ ...first, display_name: 'One' }, { ...first, role: 'viewer' }, { ...first, id: 2 }]) {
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
    expect((await refetch()).data).toEqual(next);
    read();
    const changed = next.id !== first.id || next.role !== first.role;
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
