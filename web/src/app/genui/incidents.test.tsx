import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import { A2uiReplyContext } from '../../genui/context';
import { SourceContext } from '../../genui/source';
import { IncidentCardView, TimelineView } from './incidents';
import { timelineOrder } from '../../genui/timelineOrder';

vi.mock('../../pages/incidents/api', () => ({
  useIncident: () => ({
    data: {
      incident: { id: 42, severity: 'P1', title: 'DB', status: 'firing', started_at: '2026-01-02T00:00:00Z', alert_count: 7, firing_count: 2 },
      timeline: [],
    },
  }),
}));
vi.mock('../../lib/session', () => ({ useTimezone: () => 'UTC' }));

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

it('orders only dated instants and keeps source indices for selection, including ties across offsets', async () => {
  const items = [
    { time: '2026-12-18T00:12:00+08:00', title: 'Recovered' },
    { time: '2026-12-17T23:59:00+08:00', title: 'Alert' },
    { time: '2026-12-17T15:59:00Z', title: 'Sample' },
  ];
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <A2uiReplyContext.Provider value={{ messageId: 31, onSelect: vi.fn() }}>
        <SourceContext.Provider value={{ stepId: 41, originals: new Map() }}>
          <TimelineView componentId="saved" items={items} />
        </SourceContext.Provider>
      </A2uiReplyContext.Provider>
    </I18nextProvider>,
  );
  expect(html.match(/data-figure-target="\d+"/g)).toEqual(['data-figure-target="1"', 'data-figure-target="2"', 'data-figure-target="0"']);
  expect(timelineOrder([{ time: '23:59' }, { time: '00:02' }])).toEqual([0, 1]);
  expect(timelineOrder([...items, { time: '2026-02-30T12:00:00Z' }])).toEqual([0, 1, 2, 3]);
  expect(timelineOrder([...items, {}])).toEqual([0, 1, 2, 3]);
  // Sub-millisecond ordering across time zones and stability for identical instants (#835).
  const a = '2026-12-24T09:10:00.123000001+08:00';
  const b = '2026-12-24T01:10:00.123000002Z';
  const aSameUtc = '2026-12-24T01:10:00.123000001Z';
  expect(timelineOrder([{ time: b }, { time: a }])).toEqual([1, 0]);
  expect(timelineOrder([{ time: a }, { time: aSameUtc }])).toEqual([0, 1]);
  expect(timelineOrder([{ time: '2026-12-24T01:10:00.123000Z' }, { time: '2026-12-24T01:10:00.123Z' }])).toEqual([0, 1]);
});
