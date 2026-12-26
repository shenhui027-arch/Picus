import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { MouseEvent, ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { afterEach, describe, expect, it, vi } from 'vitest';
import authEn from '../../locales/en/auth.json';
import authZh from '../../locales/zh-CN/auth.json';
import commonEn from '../../locales/en/common.json';
import commonZh from '../../locales/zh-CN/common.json';
import type { User } from '../../lib/session';
import { Button } from '../../ui';
import { PasswordPrompt } from './PasswordPrompt';

const navigate = vi.fn();

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));
vi.mock('react-router', async importOriginal => ({
  ...await importOriginal<typeof import('react-router')>(),
  useNavigate: () => navigate,
}));
vi.mock('../login/AuthLayout', () => ({
  AuthLayout: ({ children }: { children: ReactNode }) => <div data-testid="auth-layout">{children}</div>,
}));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui,
    Button: vi.fn(ui.Button),
  };
});

afterEach(() => {
  navigate.mockReset();
  vi.mocked(Button).mockClear();
  vi.unstubAllGlobals();
});

async function createI18n(lng: 'en' | 'zh-CN' = 'en') {
  const i18n = createInstance();
  await i18n.init({
    lng,
    resources: {
      en: { auth: authEn, common: commonEn },
      'zh-CN': { auth: authZh, common: commonZh },
    },
  });
  return i18n;
}

function findButtonByText(text: string) {
  return vi.mocked(Button).mock.calls
    .map(([props]) => props)
    .find(props => renderToStaticMarkup(<>{props.children}</>).includes(text));
}

describe('PasswordPrompt', () => {
  it('signs out, clears session queries, and navigates to /login when clicking back to sign in on initial password screen', async () => {
    const i18n = await createI18n('zh-CN');
    const client = new QueryClient();
    const admin: User = {
      id: 1,
      username: 'admin',
      display_name: 'Admin',
      role: 'admin',
      initial_password: true,
      must_change_password: false,
    };
    client.setQueryData(['me'], admin);
    client.setQueryData(['incidents'], [{ id: 1 }]);
    client.setQueryData(['system-public'], { site: { name: 'Picus' } });

    const fetchMock = vi.fn().mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal('fetch', fetchMock);

    const onSkip = vi.fn();
    const html = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter initialEntries={['/']}>
            <PasswordPrompt onSkip={onSkip} />
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );

    expect(html).toContain(authZh.prompt.title);
    expect(html).toContain(authZh.password.submit);
    expect(html).toContain(authZh.prompt.skip);
    expect(html).toContain(authZh.prompt.backToLogin);

    const backButton = findButtonByText(authZh.prompt.backToLogin);
    expect(backButton).toBeDefined();
    expect(backButton?.variant).toBe('ghost');

    backButton?.onClick?.({} as MouseEvent<HTMLButtonElement>);
    await vi.waitFor(() => {
      expect(navigate).toHaveBeenCalledWith('/login', { replace: true });
    });

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/auth/logout',
      expect.objectContaining({
        method: 'POST',
        credentials: 'same-origin',
        body: '{}',
      }),
    );
    expect(client.getQueryData(['me'])).toBeNull();
    expect(client.getQueryData(['incidents'])).toBeUndefined();
    expect(client.getQueryData(['system-public'])).toEqual({ site: { name: 'Picus' } });
    expect(onSkip).not.toHaveBeenCalled();
    client.clear();
  });

  it('keeps the back-to-sign-in exit action available when skip is hidden or password change is required', async () => {
    const i18n = await createI18n('en');

    for (const props of [{ required: false }, { required: true }]) {
      vi.mocked(Button).mockClear();
      navigate.mockReset();

      const client = new QueryClient();
      client.setQueryData(['me'], {
        id: 2,
        username: 'operator',
        display_name: '',
        role: 'operator',
        initial_password: !props.required,
        must_change_password: props.required,
      } satisfies User);

      const fetchMock = vi.fn().mockResolvedValueOnce(new Response(null, { status: 204 }));
      vi.stubGlobal('fetch', fetchMock);

      const html = renderToStaticMarkup(
        <I18nextProvider i18n={i18n}>
          <QueryClientProvider client={client}>
            <MemoryRouter initialEntries={['/settings']}>
              <PasswordPrompt {...props} />
            </MemoryRouter>
          </QueryClientProvider>
        </I18nextProvider>,
      );

      expect(html).not.toContain(authEn.prompt.skip);
      expect(html).toContain(authEn.prompt.backToLogin);

      const backButton = findButtonByText(authEn.prompt.backToLogin);
      expect(backButton).toBeDefined();
      backButton?.onClick?.({} as MouseEvent<HTMLButtonElement>);

      await vi.waitFor(() => {
        expect(navigate).toHaveBeenCalledWith('/login', { replace: true });
      });
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/v1/auth/logout',
        expect.objectContaining({ method: 'POST' }),
      );
      expect(client.getQueryData(['me'])).toBeNull();
      client.clear();
    }
  });
});
