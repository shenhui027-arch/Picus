import type { TFunction } from 'i18next';
import type {
  PageSnapshot,
  PageTemplate,
  PersonalTemplate,
  ResolvedBlock,
  TemplateBlock,
} from './types';

const SAMPLE_BASE_TS = 1763975700000;
const tsAt = (idx: number) => SAMPLE_BASE_TS + idx * 60_000;
const dayTsAt = (idx: number) => SAMPLE_BASE_TS + idx * 86_400_000;

export function sampleDataForBlock(tplKey: string, blk: TemplateBlock): unknown {
  const k = `${tplKey}:${blk.key}`;
  switch (k) {
    case 'rca-investigation:metrics':
      return {
        items: [
          { label: 'P99', ref: 's1', pick: 'p99', value: 412, unit: 'ms', state: 'ok' },
          { label: 'Err', ref: 's2', pick: 'err', value: 4.8, unit: '%', state: 'ok' },
          { label: 'Evid', ref: 's3', pick: 'ev', value: 7, unit: 'count', state: 'ok' },
          { label: 'Check', ref: 's4', pick: 'ck', value: 5, unit: 'count', state: 'ok' },
        ],
      };
    case 'rca-investigation:candidates':
      return {
        verdict: 'adopted',
        items: [
          { id: 'c1', object: 'checkout-db', kind: 'datastore', bar: 92, status: 'adopted' },
          { id: 'c2', object: 'payment-api', kind: 'service', bar: 44, status: 'excluded' },
          { id: 'c3', object: 'redis-cart', kind: 'datastore', bar: 21, status: 'excluded' },
        ],
      };
    case 'service-error-spike:metrics':
      return {
        items: [
          { label: '5xx', ref: 'a', pick: 'a', value: 6.4, unit: '%', state: 'ok' },
          { label: 'RPS', ref: 'b', pick: 'b', value: 1840, unit: 'count', state: 'ok' },
          { label: 'Span', ref: 'c', pick: 'c', value: 318, unit: 'ms', state: 'ok' },
        ],
      };
    case 'latency-degradation:quantiles':
      return {
        items: [
          { label: 'P50', ref: 'p50', pick: 'p50', value: 34, unit: 'ms', state: 'ok' },
          { label: 'P95', ref: 'p95', pick: 'p95', value: 280, unit: 'ms', state: 'ok' },
          { label: 'P99', ref: 'p99', pick: 'p99', value: 890, unit: 'ms', state: 'ok' },
        ],
      };
    case 'pod-oom-restart:metrics':
      return {
        items: [
          { label: 'RSS', ref: 'rss', pick: 'rss', value: 94.2, unit: '%', state: 'ok' },
          { label: 'Restarts', ref: 're', pick: 're', value: 6, unit: 'count', state: 'ok' },
          { label: 'OOM', ref: 'oom', pick: 'oom', value: 3, unit: 'count', state: 'ok' },
        ],
      };
    case 'log-surge-analysis:metrics':
      return {
        items: [
          { label: 'Logs/s', ref: 'l', pick: 'l', value: 4200, unit: 'count', state: 'ok' },
          { label: 'Errors', ref: 'e', pick: 'e', value: 12.1, unit: '%', state: 'ok' },
          { label: 'Patterns', ref: 'p', pick: 'p', value: 4, unit: 'count', state: 'ok' },
        ],
      };
    case 'daily-health-brief:metrics':
      return {
        items: [
          { label_key: 'pages.slots.alerts', ref: 'a1', pick: 'alerts', value: 2, unit: 'count', state: 'ok' },
          { label_key: 'pages.slots.active_incidents', ref: 'a2', pick: 'active_incidents', value: 1, unit: 'count', state: 'ok' },
          { label_key: 'pages.slots.approvals', ref: 'a3', pick: 'approvals', value: 3, unit: 'count', state: 'ok' },
        ],
      };
    case 'daily-health-brief:incidents':
      return {
        kind: 'bar',
        unit: 'count',
        categories: [
          { label: '11-18', value: 3 },
          { label: '11-19', value: 1 },
          { label: '11-20', value: 4 },
          { label: '11-21', value: 2 },
          { label: '11-22', value: 0 },
          { label: '11-23', value: 2 },
          { label: '11-24', value: 1 },
        ],
      };
    case 'daily-health-brief:waterline':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: '%',
        categories: [
          { label: 'db-01 /var/lib/pg', value: 86.4, unit: '%' },
          { label: 'app-02 /var/log', value: 74.1, unit: '%' },
          { label: 'app-01 /data', value: 62.8, unit: '%' },
          { label: 'cache-01 /', value: 41.5, unit: '%' },
        ],
      };
    case 'daily-health-brief:services':
      return {
        columns: [
          { key: 'name' },
          { key: 'namespace' },
          { key: 'environment' },
          { key: 'status' },
          { key: 'error_rate' },
          { key: 'p99_seconds' },
        ],
        rows: [
          { name: 'order-api', namespace: 'commerce', environment: 'prod', status: 'affected', error_rate: 0.024, p99_seconds: 0.412 },
          { name: 'checkout-svc', namespace: 'commerce', environment: 'prod', status: 'ok', error_rate: 0.002, p99_seconds: 0.148 },
          { name: 'auth-gateway', namespace: 'core', environment: 'prod', status: 'ok', error_rate: 0.001, p99_seconds: 0.056 },
        ],
        total: 3,
      };
    case 'capacity-forecast:hosts':
      return {
        kind: 'line',
        unit: '%',
        series: [
          {
            label: 'db-01 (/data)',
            unit: '%',
            points: [
              [dayTsAt(0), 68.2],
              [dayTsAt(1), 70.5],
              [dayTsAt(2), 73.1],
              [dayTsAt(3), 76.4],
              [dayTsAt(4), 79.8],
              [dayTsAt(5), 82.9],
              [dayTsAt(6), 86.4],
            ],
          },
          {
            label: 'app-02 (/var/log)',
            unit: '%',
            points: [
              [dayTsAt(0), 61.0],
              [dayTsAt(1), 62.4],
              [dayTsAt(2), 64.9],
              [dayTsAt(3), 66.2],
              [dayTsAt(4), 69.1],
              [dayTsAt(5), 71.8],
              [dayTsAt(6), 74.1],
            ],
          },
        ],
      };
    case 'capacity-forecast:services':
      return {
        kind: 'line',
        unit: '%',
        series: [
          {
            label: 'order-api',
            unit: '%',
            points: [
              [dayTsAt(0), 54.0],
              [dayTsAt(1), 56.2],
              [dayTsAt(2), 59.8],
              [dayTsAt(3), 61.4],
              [dayTsAt(4), 63.7],
              [dayTsAt(5), 67.1],
              [dayTsAt(6), 69.5],
            ],
          },
          {
            label: 'search-worker',
            unit: '%',
            points: [
              [dayTsAt(0), 48.5],
              [dayTsAt(1), 49.0],
              [dayTsAt(2), 51.2],
              [dayTsAt(3), 50.8],
              [dayTsAt(4), 52.6],
              [dayTsAt(5), 54.1],
              [dayTsAt(6), 55.3],
            ],
          },
        ],
      };
    case 'capacity-forecast:top':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: '%',
        categories: [
          { label: 'db-01 /data', value: 86.4, unit: '%' },
          { label: 'app-02 /var/log', value: 74.1, unit: '%' },
          { label: 'order-api (mem)', value: 69.5, unit: '%' },
          { label: 'search-worker (mem)', value: 55.3, unit: '%' },
        ],
      };
    case 'capacity-forecast:forecast':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: '%',
        categories: [
          { label: 'db-01 /data', value: 112.4, unit: '%' },
          { label: 'app-02 /var/log', value: 94.8, unit: '%' },
          { label: 'order-api (mem)', value: 88.2, unit: '%' },
          { label: 'search-worker (mem)', value: 64.0, unit: '%' },
        ],
      };
    case 'security-posture:severity':
      return {
        items: [
          { label_key: 'pages.slots.critical', ref: 's1', pick: 'critical', value: 2, unit: 'count', state: 'ok' },
          { label_key: 'pages.slots.high', ref: 's2', pick: 'high', value: 5, unit: 'count', state: 'ok' },
          { label_key: 'pages.slots.fixed', ref: 's3', pick: 'fixed', value: 8, unit: 'count', state: 'ok' },
          { label_key: 'pages.slots.scanned', ref: 's4', pick: 'scanned', value: 24, unit: 'count', state: 'ok' },
        ],
      };
    case 'security-posture:progress':
      return {
        kind: 'donut',
        slices: [
          { key: 'open', value: 7 },
          { key: 'fixed', value: 8 },
          { key: 'accepted', value: 3 },
          { key: 'ignored', value: 2 },
        ],
      };
    case 'security-posture:findings':
      return {
        columns: [
          { key: 'host' },
          { key: 'rule' },
          { key: 'severity' },
          { key: 'status' },
          { key: 'title' },
        ],
        rows: [
          { host: 'edge-prod-01', rule: 'ssh_root_login', severity: 'critical', status: 'open', title: 'PermitRootLogin enabled in sshd_config' },
          { host: 'db-prod-02', rule: 'sudo_nopasswd', severity: 'high', status: 'open', title: 'Unrestricted NOPASSWD sudo rule present' },
          { host: 'app-prod-03', rule: 'world_writable', severity: 'high', status: 'fixed', title: 'World-writable service unit directory' },
        ],
        total: 3,
      };
    case 'scheduled-inspection:counts':
      if (blk.type === 'stats') {
        return {
          items: [
            { label_key: 'pages.inspection.pass', ref: 'r', pick: 'pass', value: 48, unit: 'count', state: 'ok' },
            { label_key: 'pages.inspection.warn', ref: 'r', pick: 'warn', value: 5, unit: 'count', state: 'ok' },
            { label_key: 'pages.inspection.fail', ref: 'r', pick: 'fail', value: 2, unit: 'count', state: 'ok' },
            { label_key: 'pages.inspection.nodata', ref: 'r', pick: 'nodata', value: 0, unit: 'count', state: 'ok' },
          ],
        };
      }
      break;
    case 'scheduled-inspection:distribution':
      if (blk.type === 'chart') {
        return {
          kind: blk.kind ?? 'donut',
          slices: [
            { key: 'pass', value: 48 },
            { key: 'warn', value: 5 },
            { key: 'fail', value: 2 },
          ],
        };
      }
      break;
    case 'post-release-verify:comparison':
      if (blk.type === 'comparison') {
        return {
          items: [
            {
              label: 'P99',
              before: { ref: 'b', pick: 'p99', value: 380, unit: 'ms', state: 'ok' },
              after: { ref: 'a', pick: 'p99', value: 312, unit: 'ms', state: 'ok' },
              delta: -68,
              change: -0.18,
              tone: 'ok',
              state: 'ok',
            },
            {
              label: '5xx',
              before: { ref: 'b', pick: 'err', value: 0.9, unit: '%', state: 'ok' },
              after: { ref: 'a', pick: 'err', value: 0.5, unit: '%', state: 'ok' },
              delta: -0.4,
              change: -0.44,
              tone: 'ok',
              state: 'ok',
            },
          ],
        };
      }
      break;
    default:
      break;
  }

  switch (blk.type) {
    case 'stats':
      return {
        items: [
          { label: 'Total', ref: 'a', pick: 'a', value: 48, unit: 'count', state: 'ok' },
          { label: 'Warn', ref: 'b', pick: 'b', value: 3, unit: 'count', state: 'ok' },
          { label: 'Health', ref: 'c', pick: 'c', value: 96, unit: '%', state: 'ok' },
        ],
      };
    case 'scorecard':
      return { score: 91, coverage: { passed: 38, judged: 40 } };
    case 'ranking':
      return {
        items: [
          { label: 'node-prod-01', value: 84, unit: '%' },
          { label: 'node-prod-02', value: 67, unit: '%' },
          { label: 'node-prod-03', value: 41, unit: '%' },
        ],
      };
    case 'timeline':
      return {
        events: [
          { at: 1, label: 'Alert', kind: 'alert' },
          { at: 2, label: 'Shift', kind: 'root_cause' },
          { at: 3, label: 'Recover', kind: 'recovery' },
        ],
      };
    case 'topology':
      return {
        center: 'api',
        nodes: [
          { id: 'gw', name: 'gw', kind: 'service', hops: 0, status: 'ok' },
          { id: 'api', name: 'api', kind: 'service', hops: 1, status: 'bad', highlight: true },
          { id: 'db', name: 'db', kind: 'datastore', hops: 2, status: 'warn' },
        ],
        edges: [
          { from: 'gw', to: 'api', state: 'ok' },
          { from: 'api', to: 'db', state: 'bad' },
        ],
      };
    case 'waterfall':
      return {
        duration_ms: 100,
        rows: [
          { service: 'gateway', offset_ms: 0, duration_ms: 95 },
          { service: 'orders', offset_ms: 12, duration_ms: 68, highlight: true },
          { service: 'postgres', offset_ms: 28, duration_ms: 48, status: 'error' },
        ],
      };
    case 'comparison':
      return {
        items: [
          {
            label: 'CPU',
            before: { ref: 'b', pick: 'cpu', value: 54, unit: '%', state: 'ok' },
            after: { ref: 'a', pick: 'cpu', value: 68, unit: '%', state: 'ok' },
            delta: 14,
            change: 0.26,
            tone: 'bad',
            state: 'ok',
          },
          {
            label: 'Err',
            before: { ref: 'b', pick: 'err', value: 0.8, unit: '%', state: 'ok' },
            after: { ref: 'a', pick: 'err', value: 0.5, unit: '%', state: 'ok' },
            delta: -0.3,
            change: -0.37,
            tone: 'ok',
            state: 'ok',
          },
        ],
      };
    case 'callout':
      return { tone: 'ok' };
    case 'table':
      return {
        columns: [{ key: 'target' }, { key: 'value' }, { key: 'status' }],
        rows: [
          { target: '/data', value: '86%', status: 'warn' },
          { target: '/var/log', value: '74%', status: 'ok' },
          { target: '/tmp', value: '31%', status: 'ok' },
        ],
        total: 3,
      };
    case 'evidence':
      return { rows: [{ ref: 'E1', tool: 'query', state: 'abnormal' }], counts: { abnormal: 1 }, total: 4 };
    case 'checklist':
      return {
        items: [
          { text: 'Primary DB healthy', result: 'pass' },
          { text: 'Replica lag < 50ms', result: 'pass' },
          { text: 'Error budget', result: 'fail' },
        ],
      };
    case 'kv':
      return {
        pairs: [
          { key: 'version', text: '8.0.36' },
          { key: 'role', text: 'primary' },
          { key: 'region', text: 'ap-east-1' },
        ],
      };
    case 'log_excerpt':
      return {
        lines: [
          { index: 1, level: 'ERROR', line: 'timeout connecting to pg-primary:5432' },
          { index: 2, level: 'WARN', line: 'retry backoff 200ms attempt=2' },
        ],
      };
    case 'action_list':
      return { items: [{ title: 'Inspect pool', kind: 'read_only' }] };
    case 'sparkline':
    case 'chart': {
      const kind = blk.kind ?? 'line';
      const palette = blk.palette;
      if (kind === 'pie' || kind === 'donut') {
        return {
          kind,
          slices: [
            { key: 'pass', value: 78 },
            { key: 'warn', value: 15 },
            { key: 'fail', value: 7 },
          ],
        };
      }
      if (kind === 'bar' || kind === 'stacked_bar') {
        return {
          kind,
          palette,
          orientation: blk.orientation,
          categories: [
            { label: 'C', value: 91 },
            { label: 'A', value: 72 },
            { label: 'B', value: 48 },
            { label: 'D', value: 36 },
          ],
        };
      }
      if (kind === 'heatmap') {
        return {
          kind,
          palette,
          points: [
            { x: '1', y: 'a', value: 2 },
            { x: '2', y: 'a', value: 8 },
            { x: '3', y: 'a', value: 5 },
            { x: '1', y: 'b', value: 6 },
            { x: '2', y: 'b', value: 9 },
            { x: '3', y: 'b', value: 3 },
          ],
        };
      }
      if (kind === 'gauge' || kind === 'progress') {
        return { kind, palette, field: { ref: 'f', pick: 'p', value: 76, unit: '%', state: 'ok' } };
      }
      if (kind === 'scatter') {
        return {
          kind,
          points: [
            { x: 1, y: 20 },
            { x: 2, y: 42 },
            { x: 3, y: 38 },
            { x: 4, y: 84 },
            { x: 5, y: 65 },
          ],
        };
      }
      if (kind === 'sankey') {
        return {
          kind,
          links: [
            { from: 'ingress', to: 'api', value: 80 },
            { from: 'api', to: 'db', value: 55 },
            { from: 'api', to: 'cache', value: 25 },
          ],
        };
      }
      if (palette === 'signals') {
        return {
          kind,
          palette,
          axis_units: ['%', 'ms'],
          series: [
            {
              label: 'order-api (%)',
              unit: '%',
              points: [
                [tsAt(0), 0.28],
                [tsAt(1), 0.31],
                [tsAt(2), 0.26],
                [tsAt(3), 0.38],
                [tsAt(4), 0.31],
              ],
            },
            {
              label: 'order-api (ms)',
              unit: 'ms',
              axis: 1,
              points: [
                [tsAt(0), 265],
                [tsAt(1), 240],
                [tsAt(2), 255],
                [tsAt(3), 260],
                [tsAt(4), 252],
              ],
            },
          ],
        };
      }
      return {
        kind,
        palette,
        series: [
          {
            label: blk.title || blk.key,
            label_key: blk.title_key,
            points: [
              [tsAt(0), 18],
              [tsAt(1), 24],
              [tsAt(2), 21],
              [tsAt(3), 48],
              [tsAt(4), 76],
              [tsAt(5), 54],
              [tsAt(6), 42],
            ],
          },
          ...(tplKey === 'trend-comparison'
            ? [
                {
                  label: 'order-api',
                  points: [
                    [tsAt(0), 40],
                    [tsAt(1), 28],
                    [tsAt(2), 31],
                    [tsAt(3), 35],
                    [tsAt(4), 53],
                    [tsAt(5), 64],
                    [tsAt(6), 62],
                  ],
                },
              ]
            : []),
        ],
      };
    }
    default:
      return {};
  }
}

export function buildTemplateSnapshot(
  tpl: PageTemplate,
  showExample: boolean,
  t: TFunction<'reports'>,
  options?: { title?: string; summary?: string; sampleKey?: string },
): PageSnapshot {
  const sampleKey = options?.sampleKey ?? tpl.key;
  const title = options?.title ?? t(`templates.titles.${sampleKey}`, { defaultValue: tpl.title });
  const summary = options?.summary ?? t(`templates.summaries.${sampleKey}`, { defaultValue: tpl.purpose || title });
  const blocks: ResolvedBlock[] = [];

  if (showExample && sampleKey === 'error-latency-dual-axis') {
    blocks.push(
      {
        key: 'signals-metrics-1',
        type: 'stats',
        title: 'order-api (%)',
        width: 'half',
        state: 'ok',
        data: {
          items: [
            { label_key: 'pages.metrics.latest', ref: 'E8', pick: 'series.last', value: 0.31, unit: '%', state: 'ok' },
            { label_key: 'pages.metrics.peak', ref: 'E8', pick: 'series.max', value: 0.38, unit: '%', state: 'ok' },
            { label_key: 'pages.metrics.average', ref: 'E8', pick: 'series.avg', value: 0.31, unit: '%', state: 'ok' },
            { label_key: 'pages.metrics.change', ref: 'E8', pick: 'series.delta', value: 0.03, unit: 'pp', state: 'ok' },
          ],
        },
      },
      {
        key: 'signals-metrics-2',
        type: 'stats',
        title: 'order-api (ms)',
        width: 'half',
        state: 'ok',
        data: {
          items: [
            { label_key: 'pages.metrics.latest', ref: 'E9', pick: 'series.last', value: 252, unit: 'ms', state: 'ok' },
            { label_key: 'pages.metrics.peak', ref: 'E9', pick: 'series.max', value: 265, unit: 'ms', state: 'ok' },
            { label_key: 'pages.metrics.average', ref: 'E9', pick: 'series.avg', value: 254, unit: 'ms', state: 'ok' },
            { label_key: 'pages.metrics.change', ref: 'E9', pick: 'series.delta', value: -13, unit: 'ms', state: 'ok' },
          ],
        },
      },
    );
  }

  for (const blk of tpl.blocks) {
    if (blk.fold) continue;
    const rawData = showExample ? sampleDataForBlock(sampleKey, blk) : undefined;
    const data =
      blk.kind && rawData && typeof rawData === 'object' && !('kind' in rawData)
        ? { ...(rawData as Record<string, unknown>), kind: blk.kind }
        : rawData;
    blocks.push({
      key: blk.key,
      type: blk.type,
      title: blk.title || t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.key }),
      title_key: blk.title_key ?? (blk.type === 'callout' ? 'pages.conclusion.title' : undefined),
      width: blk.width,
      state: showExample ? 'ok' : 'missing',
      data,
    });
  }

  return {
    header: { title, summary },
    blocks,
    sources: [],
  };
}

/** Projects a saved personal template onto its base PageTemplate, narrowing slots with fixed bindings. */
export function resolvePersonalTemplate(
  personal: PersonalTemplate,
  presets: PageTemplate[],
): PageTemplate | null {
  const base = presets.find(item => item.key === personal.template_key);
  if (!base) return null;
  return {
    ...base,
    key: personal.key,
    version: personal.template_version || base.version,
    title: personal.name,
    slots: base.slots.map(slot => {
      const bound = personal.bindings?.[slot.key];
      return bound ? { ...slot, sources: [bound] } : slot;
    }),
  };
}

export function templateDisplayTitle(
  key: string,
  presets: PageTemplate[],
  personals: PersonalTemplate[],
  tReports: TFunction<'reports'>,
): string {
  const personal = personals.find(item => item.key === key);
  if (personal) return personal.name;
  const preset = presets.find(item => item.key === key);
  return tReports(`templates.titles.${key}`, { defaultValue: preset?.title || key });
}
