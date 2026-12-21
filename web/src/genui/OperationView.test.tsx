import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { OperationView } from './OperationView';
import { SourceContext } from './source';
import { operationKinds } from './OperationFigure';
import capabilities from './components.json';

it('replays only the exact evidence, escapes log data and breaks sparse time series', async () => {
  expect(operationKinds).toEqual(capabilities.operations);
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const show = (kind: string, items: unknown[], source = 'E9') => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <SourceContext.Provider value={{ stepId: 1, originals: new Map([['render', 'saved']]), operations: {
        saved: { kind, items, tool: 'test', ref: 'E9', captured_at: '2026-12-21T09:00:00Z' },
      } }}>
        <OperationView componentId="render" source={source} kind={kind} />
      </SourceContext.Provider>
    </I18nextProvider>);
  expect(show('trace', [{ service: 'hidden' }], 'E3')).not.toContain('hidden');
  expect(show('logs', [{ line: '<script>' }])).toContain('&lt;script&gt;');
  expect(show('matrix', [{ service: 'demo', error_rate: 0.3206897 }])).toContain('32.07%');
  expect(show('flame', [{ name: 'handler', self: 581 }])).toContain('581');
  const html = show('resources', [{ samples: [['2026-12-21T00:00:00Z',1], ['2026-12-21T00:10:00Z',5]],
    data_gaps: [{ start: '2026-12-21T00:02:00Z' }] }]);
  expect(html).toMatch(/<path d="M[^"]+M/);
});
