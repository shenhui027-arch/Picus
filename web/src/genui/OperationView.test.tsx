import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { beforeAll, expect, it, vi } from 'vitest';
import { A2uiReplyContext } from './context';
import { OperationView } from './OperationView';
import { SourceContext } from './source';
import { operationKinds, readOperation, type Operation } from './OperationFigure';
import { operationOrder } from './OperationFigureData';
import { samplePlot } from './OperationFigureSeries';
import capabilities from './components.json';

const i18n = createInstance();
beforeAll(async () => {
  await i18n.init({ lng: 'en', resources: { en: { assistant: { a2ui: { ops: { percentagePoints: 'pp' } } } } } });
});

function operation(kind: Operation['kind'], items: Operation['items'], tool = 'test'): Operation {
  return { kind, items, tool, ref: 'E9', captured_at: '2026-12-21T09:00:00Z' };
}

function show(op: Operation, source = 'E9', selection?: number) {
  const onSelect = vi.fn();
  const html = renderToStaticMarkup(<I18nextProvider i18n={i18n}>
    <A2uiReplyContext.Provider value={{ messageId: 3, timezone: 'Asia/Shanghai', onSelect, selections: selection == null ? [] : [{
      label: 'test', ref: { step_id: 1, message_id: 3, component_id: 'saved', kind: 'component', field: 'items', rows: [selection] },
    }] }}>
      <SourceContext.Provider value={{ stepId: 1, originals: new Map([['render', 'saved']]), operations: { saved: op } }}>
        <OperationView componentId="render" source={source} kind={op.kind} />
      </SourceContext.Provider>
    </A2uiReplyContext.Provider>
  </I18nextProvider>);
  expect(onSelect).not.toHaveBeenCalled();
  return html;
}

it('binds an archived source, escapes log and candidate fields and retains each original row target', () => {
  expect(operationKinds).toEqual(capabilities.operations);
  for (const kind of operationKinds) {
    const op = operation(kind, [{ name: 'first' }, { name: 'second' }]);
    expect(show(op, 'E9', 1)).toMatch(/data-figure-target="1"[^>]*aria-pressed="true"/);
  }
  expect(show(operation('trace', [{ service: 'hidden' }]), 'E3')).not.toContain('hidden');
  expect(readOperation(operation('matrix', Array.from({ length: 101 }, () => ({}))))).toBeUndefined();
  const logs = operation('logs', [{ line: 'healthy' }, { line: '<script>', level: 'error' }]);
  expect(show(logs)).toContain('&lt;script&gt;');
  expect(operationOrder(logs, 'ERROR')).toEqual([1]);
  const evidence = show(operation('evidence', [{ id: 'C5', object: 'checkout', kind: 'service',
    supports: [{ text: 'crash <img>', query: 'not displayed' }], against: ['healthy peer'] }]));
  expect(evidence).toContain('crash &lt;img&gt;');
  expect(evidence).toContain('healthy peer');
  expect(evidence).not.toContain('not displayed');
});

it('uses a common trace clock, preserves missing offsets and keeps explicit edge IDs distinct', () => {
  const trace = show(operation('trace', [{ service: 'gateway', offset_ms: -10, duration_ms: 100 },
    { service: 'worker', offset_ms: 15, duration_ms: 25 }, { service: 'missing', duration_ms: 22 }]));
  expect(trace).toContain('left:25%;width:25%');
  expect(trace).toContain('22 ms');
  expect(trace.match(/<i /g)).toHaveLength(2);
  const dependency = show(operation('dependencies', [{ from: 'api', from_id: 1, to: 'api', to_id: 3, relation: 'calls' }]));
  expect(dependency).toMatch(/#1.*calls.*#3/);
});

it('keeps source indices through chronological and self-time ranking, without inventing call frames', () => {
  const restart = operation('timeline', [{ down_at: '2026-12-21T09:00:00Z' }, { down_at: '2026-12-21T08:00:00Z', downtime_seconds: 0 }]);
  expect(operationOrder(restart)).toEqual([1, 0]);
  expect(show(restart)).toMatch(/0 s.*16:00:00.*17:00:00/);
  const hotspots = show(operation('flame', [{ name: 'parent', self: 10 }, { name: 'handler', self: 581 }]), 'E9', 1);
  expect(hotspots).toMatch(/data-figure-target="1"[^>]*aria-pressed="true".*handler.*581.*parent/);
  expect(hotspots).not.toContain('a2ui.ops.total');
  expect(show(operation('change', [{ title: 'release', from_version: 'v1.1', to_version: 'v1.2' }]))).toMatch(/v1.1.*v1.2/);
});

it('uses independent sample axes, preserves explicit breaks and never infers a forecast interval', () => {
  const samples = [['2026-12-21T00:00:00Z', 1], ['2026-12-21T00:10:00Z', 5]];
  const row = { samples, data_gaps: [{ start: '2026-12-21T00:02:00Z' }], unit: 'ms' };
  const series = show(operation('resources', [row, { samples: [[samples[0][0], 500000], [samples[1][0], 800000]], unit: 'B' }]));
  expect(series).toMatch(/<path d="M[^"]+M/);
  expect(series).toContain('800,000 B');
  expect(series).toContain('5 ms');
  const missing = samplePlot({ samples: [samples[0], ['2026-12-21T00:05:00Z', null], samples[1]] });
  expect(missing.points.map(p => [p.start, p.x, p.y])).toEqual([[true, 0, 100], [true, 100, 0]]);
  expect(samplePlot({ samples: [['bad', 99], [samples[0][0], null]] }).path).toBe('');
  expect(show(operation('forecast', [{ ...row, lower: 1 }]))).not.toContain('a2ui.ops.interval');
  expect(show(operation('forecast', [{ ...row, lower: 2, upper: 8 }]))).toContain('2 ms – 8 ms');
});

it('compares like units, displays rate differences in percentage points and leaves absent baselines blank', () => {
  const chart = show(operation('comparison', [
    { metric: 'error_rate', current: 0.3206897, baseline: 0.1 }, { metric: 'p95_ms', current: 1000, baseline: 2000 },
    { metric: 'rps', current: 8000 },
  ], 'query_apm'));
  expect(chart).toContain('32.07%');
  expect(chart).toContain('+22.07 pp');
  expect(chart).toContain('width:50%');
  expect(chart).toContain('8,000 req/s');
  expect(chart).toContain('a2ui.ops.baseline —');
  expect(show(operation('matrix', [{ service: 'demo', error_rate: 0.3206897 }]))).toContain('32.07%');
});

it('renders disjoint latency buckets, an open upper bound and a missing count without interpolation', () => {
  const html = show(operation('distribution', [{ upper_ms: 5, points: [[5, 10]] },
    { upper_ms: 10, points: [[5, 8]] }, { upper_ms: null, points: [[5, null]] }], 'query_apm'));
  expect(html).toMatch(/≤ 5 ms.*\(5, 10\] ms.*width:80%.*&gt; 10 ms.*—/);
  const range = show(operation('distribution', [{ min: -7, avg: 2, max: 9, unit: 'ms' }]));
  expect(range).toContain('2 ms');
  expect(range).toContain('-7 ms');
  expect(range).toContain('9 ms');
});
