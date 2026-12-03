import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import topology from '../../locales/en/topology.json';
import { IncidentNotice, IncidentOffFlowNotice, showAllAfter } from './TopologyPage';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

it('names the incident that matched nothing and offers the full map instead of focusing another failure', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { topology } } });
  const render = (failed: boolean) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <IncidentNotice id={42} failed={failed} onRetry={() => undefined} onShowAll={() => undefined} />
    </I18nextProvider>,
  );
  const unmatched = render(false);
  expect(unmatched).toContain(topology.incident.noMatch.replace('{{id}}', '42'));
  expect(unmatched).toContain(topology.incident.showAll);
  expect(unmatched).not.toContain(topology.state.retry);
  expect(render(true)).toContain(topology.state.retry);
});

it('names the host an incident matched when the flow has no component for it, and offers the deployment view', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { topology } }, interpolation: { escapeValue: false } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <IncidentOffFlowNotice id={7} node={{ kind: 'host', name: 'db-01' }} onOpenDeploy={() => undefined} />
    </I18nextProvider>,
  );
  expect(html).toContain('db-01');
  expect(html).toContain(topology.kind.host);
  expect(html).toContain(topology.incident.openDeploy);
});

it('quiets the automatic focus only until another incident arrives', () => {
  expect(showAllAfter(7, undefined)).toBe(7);
  expect(showAllAfter(7, 7)).toBe(7);
  expect(showAllAfter(7, 8)).toBeNull();
  expect(showAllAfter(null, undefined)).toBeNull();
});
