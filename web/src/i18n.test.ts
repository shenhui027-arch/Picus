import { afterEach, expect, test, vi } from 'vitest';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.doUnmock('i18next');
  vi.resetModules();
});

test.each([
  { saved: null, browser: 'fr-FR', expected: 'en' },
  { saved: null, browser: 'zh-HK', expected: 'zh-TW' },
  { saved: 'zh-CN', browser: 'en-US', expected: 'zh-CN' },
])('resolves $expected with site default en, saved $saved and browser $browser', async ({ saved, browser, expected }) => {
  vi.doMock('i18next', async () => {
    const actual = await vi.importActual<typeof import('i18next')>('i18next');
    return { ...actual, default: actual.createInstance() };
  });
  vi.stubGlobal('document', { documentElement: { lang: 'en' } });
  vi.stubGlobal('navigator', { languages: [browser], language: browser });
  vi.stubGlobal('window', { localStorage: { getItem: () => saved, setItem: vi.fn(), removeItem: vi.fn() } });
  const { default: i18n } = await import('./i18n');
  if (!i18n.isInitialized) await new Promise<void>(resolve => i18n.on('initialized', () => resolve()));
  expect(i18n.language).toBe(expected);
});
