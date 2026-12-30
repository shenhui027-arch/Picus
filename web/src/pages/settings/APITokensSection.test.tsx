import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { loadDocumentI18n } from '../../i18n';
import { APITokensSection } from './APITokensSection';

it('shows an unscoped legacy API token as unusable while preserving revocation and expiration', async () => {
  const i18n = await loadDocumentI18n('en', ['settings', 'ui']);
  const client = new QueryClient();
  const row = {
    id: 1, name: 'script', created_by: 'admin', scopes: [], expires_at: '2099-01-01T00:00:00Z',
    last_used_at: null, revoked_at: null,
  };
  const render = (overrides: Partial<Record<keyof typeof row, unknown>>) => {
    client.setQueryData(['api-tokens'], { total: 1, items: [{ ...row, ...overrides }] });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}><APITokensSection /></QueryClientProvider>
      </I18nextProvider>,
    );
  };
  const legacy = render({});
  expect(legacy).toContain(i18n.t('settings:apiTokens.noScopes'));
  expect(legacy).toContain(i18n.t('settings:apiTokens.status.unusable'));
  expect(render({ revoked_at: '2025-01-01T00:00:00Z' })).toContain(i18n.t('settings:apiTokens.status.revoked'));
  expect(render({ expires_at: '2025-01-01T00:00:00Z' })).toContain(i18n.t('settings:apiTokens.status.expired'));
  const scoped = render({ scopes: ['reports'] });
  expect(scoped).toContain(i18n.t('settings:apiTokens.scopes.reports'));
  expect(scoped).toContain(i18n.t('settings:apiTokens.status.active'));
});
