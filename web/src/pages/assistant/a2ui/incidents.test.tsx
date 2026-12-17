import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { A2uiReplyContext } from './context';
import { SourceContext } from './source';
import { IncidentCardView, TimelineView } from './incidents';

vi.mock('../../incidents/api', () => ({
  useIncident: () => ({
    data: {
      incident: { id: 42, severity: 'P1', title: 'DB', status: 'firing', started_at: '2026-01-02T00:00:00Z', alert_count: 7, firing_count: 2 },
      timeline: [],
    },
  }),
}));
vi.mock('../../../lib/session', () => ({ useTimezone: () => 'UTC' }));

it('reports all linked alerts even when only some are firing and identifies an empty history', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {}, incidents: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter>
        <A2uiReplyContext.Provider value={{ messageId: 31, onSelect: vi.fn() }}>
          <SourceContext.Provider value={{ stepId: 41, originals: new Map() }}>
            <IncidentCardView componentId="card" incident={42} />
            <TimelineView componentId="events" incident={42} />
            <TimelineView componentId="saved" items={[{ time: '10:00', title: 'Alert fired' }]} />
          </SourceContext.Provider>
        </A2uiReplyContext.Provider>
      </MemoryRouter>
    </I18nextProvider>,
  );
  expect(html).toMatch(/a2ui.incident.alerts<\/dt><dd[^>]*>7<\/dd>/);
  expect(html).toContain('detail.timeline.empty');
  expect(html.match(/a2ui.figure.liveReference/g)).toHaveLength(2);
  expect(html.match(/data-figure-target="whole"/g)).toHaveLength(3);
  expect(html.match(/data-figure-target="0"/g)).toHaveLength(1);
});
