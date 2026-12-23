import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import { MarkdownBlocks } from './MarkdownBlocks';

vi.mock('../../lib/session', () => ({ useTimezone: () => 'UTC' }));
vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

it('aligns numeric columns with their header and preserves explicit and mixed column alignment', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const body = [
    '| Service | Prior | Current | Rank | Notes |',
    '| --- | --- | --- | :---: | --- |',
    '| A | 0.3% | **7.5%**（约 25 倍） | 1 | 3 |',
    '| B | — | 1.2 s (5x) | 2 | pending |',
  ].join('\n');
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><MarkdownBlocks body={body} /></I18nextProvider>,
  );
  const alignment = [...html.matchAll(/<t[hd]\b([^>]*)>/g)]
    .map(([, attrs]) => /text-align:(\w+)/.exec(attrs)?.[1] ?? 'left');
  const row = ['left', 'right', 'right', 'center', 'left'];
  expect(alignment).toEqual([...row, ...row, ...row]);
});

it('places a verified panel once after a cited block, keeping other runs, code, links and unbound views separate', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, evidence: {} } } });
  const panels = ['E2', 'E1', 'E3'].map(key => ({ key, refs: [key], content: <strong key={key}>view-{key}</strong> }));
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <MarkdownBlocks body={'`[E2]` [m3:E2] [link [E2]](https://example.com)\n\nPrimary [E1]\n\nDetails [E2][E1]\n\nNext steps'} panels={panels} />
    </I18nextProvider>,
  );
  expect(html.match(/view-E\d/g)).toEqual(['view-E1', 'view-E2', 'view-E3']);
  expect(html).toMatch(/Primary.*<\/p>.*view-E1.*Details.*<\/p>.*view-E2.*Next steps.*view-E3/s);
});

it('renders each citation group once and continues through the rest of the reply', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, evidence: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <MarkdownBlocks body="Timeout [E1][E1]. Retry [m42:E2, E3]. Done. `[E4]`" />
    </I18nextProvider>,
  );
  expect(html.match(/<sup\b/g)).toHaveLength(2);
  expect(html).toContain('Done.');
  expect(html).toContain('[E4]');
});
