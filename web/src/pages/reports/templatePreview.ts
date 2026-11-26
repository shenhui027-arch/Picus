import type { TFunction } from 'i18next';
import type {
  PageSnapshot,
  PageTemplate,
  PersonalTemplate,
  ResolvedBlock,
  ResolvedComparison,
  ResolvedField,
  TemplateBlock,
  TemplateSlot,
} from './types';

const SAMPLE_BASE_TS = 1763975700000;
const tsAt = (idx: number) => SAMPLE_BASE_TS + idx * 60_000;
const dayTsAt = (idx: number) => SAMPLE_BASE_TS + idx * 86_400_000;

const MERGED_TEMPLATE_KEY_MAP: Record<string, string> = {
  'service-error-spike': 'service-health',
  'latency-degradation': 'service-health',
  'error-latency-dual-axis': 'service-health',
  'before-after': 'post-release-verify',
  'capacity-waterline': 'capacity-forecast',
};

export function canonicalTemplateKey(tplKey: string): string {
  return MERGED_TEMPLATE_KEY_MAP[tplKey] ?? tplKey;
}

function makeField(
  label: string,
  value: number,
  unit?: string,
  opts?: {
    polarity?: ResolvedField['polarity'];
    compare?: ResolvedComparison;
  },
): ResolvedField {
  return {
    label,
    ref: 'sample',
    pick: 'latest',
    value,
    unit,
    polarity: opts?.polarity ?? 'lower_better',
    compare: opts?.compare,
    state: 'ok',
  };
}

function makeCompare(
  kind: ResolvedComparison['kind'],
  value: number,
  delta: number,
  unit: string | undefined,
  tone: ResolvedComparison['tone'],
  direction?: ResolvedComparison['direction'],
  deltaUnit?: string,
): ResolvedComparison {
  return {
    kind,
    label_key: `kpiCompare.${kind}`,
    ref: 'sample',
    value,
    unit,
    delta,
    delta_unit: deltaUnit ?? unit,
    direction: direction ?? (delta > 0 ? 'up' : delta < 0 ? 'down' : 'flat'),
    tone,
  };
}

const MONTHLY_TREND_COUNTS: readonly [number, number, number, number][] = [
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 0],
  [0, 1, 1, 1],
  [0, 0, 0, 2],
  [0, 0, 0, 0],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 0],
  [1, 0, 1, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 0],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 1, 1, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 0],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 0, 0],
  [0, 0, 1, 1],
  [0, 0, 0, 1],
  [0, 0, 1, 1],
  [0, 0, 1, 0],
  [0, 0, 0, 0],
];

function buildMonthlyTrendCategories() {
  const severities: { name: string; semantic?: 'error' | 'warn' }[] = [
    { name: 'P1', semantic: 'error' },
    { name: 'P2', semantic: 'warn' },
    { name: 'P3' },
    { name: 'P4' },
  ];
  const categories: { label: string; series: string; value: number; unit: string; semantic?: 'error' | 'warn' }[] = [];
  for (let dayIdx = 0; dayIdx < MONTHLY_TREND_COUNTS.length; dayIdx += 1) {
    const dt = new Date(Date.UTC(2026, 9, 27 + dayIdx));
    const mm = String(dt.getUTCMonth() + 1).padStart(2, '0');
    const dd = String(dt.getUTCDate()).padStart(2, '0');
    const label = `${mm}-${dd}`;
    const counts = MONTHLY_TREND_COUNTS[dayIdx];
    for (let sIdx = 0; sIdx < severities.length; sIdx += 1) {
      const sev = severities[sIdx];
      categories.push({
        label,
        series: sev.name,
        value: counts[sIdx],
        unit: 'count',
        ...(sev.semantic ? { semantic: sev.semantic } : {}),
      });
    }
  }
  return categories;
}

export function sampleDataForBlock(tplKey: string, blk: TemplateBlock, t?: TFunction<'reports'>): unknown {
  const tr = (key: string, fallback: string) => (t ? t(key, { defaultValue: fallback }) : fallback);
  if (blk.type === 'chart' && (tplKey === 'error-latency-dual-axis' || blk.key === 'signals')) {
    return {
      kind: 'line',
      palette: 'signals',
      axis_units: ['ratio', 'ms'],
      series: [
        {
          label: 'order-api (%)',
          unit: 'ratio',
          axis: 0,
          semantic: 'error',
          points: [
            [tsAt(0), 0.004],
            [tsAt(5), 0.008],
            [tsAt(10), 0.048],
            [tsAt(15), 0.032],
            [tsAt(20), 0.012],
          ],
        },
        {
          label: 'order-api (ms)',
          unit: 'ms',
          axis: 1,
          points: [
            [tsAt(0), 120],
            [tsAt(5), 185],
            [tsAt(10), 640],
            [tsAt(15), 420],
            [tsAt(20), 210],
          ],
        },
      ],
    };
  }
  const canonicalKey = canonicalTemplateKey(tplKey);
  const k = `${canonicalKey}:${blk.key}`;

  switch (k) {
    case 'rca-investigation:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.incidentDuration', 'Incident duration'), 18, 'min', {
            compare: makeCompare('previous', 10, 8, 'min', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p99Peak', 'P99 peak'), 2450, 'ms', {
            compare: makeCompare('threshold', 500, 1950, 'ms', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.048, 'ratio', {
            compare: makeCompare('threshold', 0.01, 0.038, 'ratio', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.affectedServices', 'Affected services'), 3, undefined, {
            compare: makeCompare('baseline', 1, 2, undefined, 'bad'),
          }),
        ],
      };
    case 'rca-investigation:candidates':
      return {
        items: [
          { object: 'datastore-01 · pool', kind: 'datastore', bar: 0.86, status: 'adopted', reason: 'lock wait' },
          { object: 'order-service · api', kind: 'service', bar: 0.54, status: 'undecided', reason: 'timeout' },
          { object: 'cache-01 · cluster', kind: 'cache', bar: 0.21, status: 'excluded', reason: 'latency' },
        ],
      };
    case 'service-health:metrics':
    case 'service-health:signals':
      return {
        items: [
          makeField(tr('templates.samples.metrics.requestRate', 'Request rate'), 1280, 'rps', {
            polarity: 'higher_better',
            compare: makeCompare('baseline', 1120, 160, 'rps', 'ok'),
          }),
          makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.048, 'ratio', {
            compare: makeCompare('threshold', 0.01, 0.038, 'ratio', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p95Latency', 'P95 latency'), 420, 'ms', {
            compare: makeCompare('baseline', 185, 235, 'ms', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p99Latency', 'P99 latency'), 1480, 'ms', {
            compare: makeCompare('threshold', 500, 980, 'ms', 'bad'),
          }),
        ],
      };
    case 'service-health:quantiles':
      return {
        items: [
          makeField(tr('templates.samples.metrics.p50Latency', 'P50 latency'), 42, 'ms', {
            compare: makeCompare('baseline', 38, 4, 'ms', 'info'),
          }),
          makeField(tr('templates.samples.metrics.p95Latency', 'P95 latency'), 420, 'ms', {
            compare: makeCompare('threshold', 300, 120, 'ms', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p99Latency', 'P99 latency'), 1480, 'ms', {
            compare: makeCompare('threshold', 500, 980, 'ms', 'bad'),
          }),
        ],
      };
    case 'service-health:error_rate':
      return {
        kind: 'line',
        unit: 'ratio',
        threshold: makeField(tr('kpiCompare.threshold', 'Threshold'), 0.02, 'ratio'),
        series: [
          {
            label: tr('templates.samples.metrics.errorRate', 'Error rate'),
            unit: 'ratio',
            semantic: 'error',
            points: [
              [tsAt(0), 0.002],
              [tsAt(5), 0.003],
              [tsAt(10), 0.048],
              [tsAt(15), 0.036],
              [tsAt(20), 0.011],
            ],
          },
        ],
      };
    case 'service-health:qps':
    case 'service-health:latency':
      return {
        kind: 'line',
        unit: 'rps',
        series: [
          {
            label: tr('templates.samples.metrics.requestRate', 'Request rate'),
            unit: 'rps',
            points: [
              [tsAt(0), 1120],
              [tsAt(5), 1180],
              [tsAt(10), 1340],
              [tsAt(15), 1290],
              [tsAt(20), 1280],
            ],
          },
        ],
      };
    case 'service-health:error_groups':
      return {
        kind: 'bar',
        unit: '',
        categories: [
          { label: '504 Gateway Timeout', value: 184, semantic: 'error' },
          { label: '503 Service Unavailable', value: 76, semantic: 'warn' },
          { label: '500 Internal Error', value: 42 },
          { label: '429 Rate Limited', value: 19 },
        ],
      };
    case 'service-health:hotspots':
      return {
        items: [
          { label: 'POST /api/v1/orders', value: 1480, unit: 'ms' },
          { label: 'GET /api/v1/inventory', value: 640, unit: 'ms' },
          { label: 'GET /api/v1/catalog', value: 120, unit: 'ms' },
        ],
      };
    case 'pod-oom-restart:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.memoryUsage', 'Memory usage'), 0.94, 'ratio', {
            compare: makeCompare('threshold', 0.85, 0.09, 'ratio', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.restarts', 'Restarts'), 7, undefined, {
            compare: makeCompare('threshold', 0, 7, undefined, 'bad'),
          }),
          makeField(tr('templates.samples.metrics.oomKills', 'OOM kills'), 3, undefined, {
            compare: makeCompare('previous', 0, 3, undefined, 'bad'),
          }),
        ],
      };
    case 'log-surge-analysis:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.errorLogRate', 'Error log rate'), 2840, '/s', {
            compare: makeCompare('baseline', 120, 2720, '/s', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.errorShare', 'Error share'), 0.184, 'ratio', {
            compare: makeCompare('threshold', 0.05, 0.134, 'ratio', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.newPatterns', 'New patterns'), 4, undefined, {
            compare: makeCompare('previous', 1, 3, undefined, 'bad'),
          }),
        ],
      };
    case 'daily-health-brief:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.totalChecks', 'Total checks'), 1840, undefined, {
            polarity: 'higher_better',
            compare: makeCompare('previous', 1810, 30, undefined, 'ok'),
          }),
          makeField(tr('templates.samples.metrics.warnCount', 'Warnings'), 2, undefined, {
            compare: makeCompare('target', 0, 2, undefined, 'bad'),
          }),
          makeField(tr('templates.samples.metrics.healthScore', 'Health score'), 96.2, '%', {
            polarity: 'higher_better',
            compare: makeCompare('target', 95, 1.2, '%', 'ok'),
          }),
        ],
      };
    case 'daily-health-brief:checklist':
    case 'scheduled-inspection:checklist':
      return {
        items: [
          { text: tr('templates.samples.items.checkPrimary', 'Primary store reachable'), result: 'pass' },
          { text: tr('templates.samples.items.checkLag', 'Replication lag under 50 ms'), result: 'pass' },
          { text: tr('templates.samples.items.checkBudget', 'Error budget check'), result: 'fail' },
        ],
      };
    case 'daily-health-brief:top_hosts':
      return {
        items: [
          { label: 'db-01 /data', value: 0.86, unit: 'ratio' },
          { label: 'api-node-01 /', value: 0.72, unit: 'ratio' },
          { label: 'cache-01 /var', value: 0.58, unit: 'ratio' },
        ],
      };
    case 'monthly-ops-review:metrics':
      return {
        items: [
          makeField(tr('pages.briefSlots.monthIncidents', 'Incidents'), 42, 'count', {
            polarity: 'lower_better',
            compare: makeCompare('previous', 48, -6, 'count', 'ok', 'down'),
          }),
          makeField(tr('pages.briefSlots.monthDetect', 'Mean time to detect'), 6.4, 'min', {
            polarity: 'lower_better',
            compare: makeCompare('previous', 8.2, -1.8, 'min', 'ok', 'down'),
          }),
          makeField(tr('pages.briefSlots.monthRecover', 'Mean time to recover'), 28.5, 'min', {
            polarity: 'lower_better',
            compare: makeCompare('previous', 34, -5.5, 'min', 'ok', 'down'),
          }),
          makeField(tr('pages.briefSlots.monthAdoption', 'AI diagnosis adoption'), 82, '%', {
            polarity: 'higher_better',
            compare: makeCompare('previous', 74, 8, '%', 'ok', 'up', 'pp'),
          }),
        ],
      };
    case 'monthly-ops-review:trend':
      return {
        kind: 'stacked_bar',
        orientation: 'vertical',
        unit: 'count',
        categories: buildMonthlyTrendCategories(),
      };
    case 'monthly-ops-review:services':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: 'count',
        categories: [
          { label: '订单服务', value: 11, unit: 'count' },
          { label: '支付服务', value: 9, unit: 'count' },
          { label: '网关服务', value: 7, unit: 'count' },
          { label: '用户服务', value: 6, unit: 'count' },
          { label: '通知服务', value: 4, unit: 'count' },
        ],
      };
    case 'monthly-ops-review:rules':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: 'count',
        categories: [
          { label: '接口 P99 延迟过高', value: 12, unit: 'count' },
          { label: '服务 5xx 错误率突增', value: 9, unit: 'count' },
          { label: '主机磁盘使用率超限', value: 7, unit: 'count' },
          { label: '容器内存逼近限额', value: 5, unit: 'count' },
          { label: '主库连接数过高', value: 4, unit: 'count' },
        ],
      };
    case 'monthly-ops-review:major':
      return {
        columns: [
          { key: 'title' },
          { key: 'severity' },
          { key: 'service' },
          { key: 'duration_minutes' },
          { key: 'root_cause' },
          { key: 'postmortem' },
        ],
        rows: [
          {
            title: '订单创建接口 P99 延迟突增',
            severity: 'P1',
            service: '订单服务',
            duration_minutes: 42,
            root_cause: '下游连接池耗尽导致请求排队',
            postmortem: 'confirmed',
          },
          {
            title: '支付回调 5xx 错误率超阈值',
            severity: 'P2',
            service: '支付服务',
            duration_minutes: 28,
            root_cause: '变更后超时配置过短触发重试风暴',
            postmortem: 'confirmed',
          },
          {
            title: '网关上游健康检查间歇超时',
            severity: 'P2',
            service: '网关服务',
            duration_minutes: 19,
            root_cause: '单节点满载未及时摘流',
            postmortem: 'draft',
          },
        ],
      };
    case 'monthly-ops-review:actions':
      return {
        columns: [
          { key: 'text' },
          { key: 'owner' },
          { key: 'status' },
          { key: 'incident' },
        ],
        rows: [
          {
            text: '为下游访问链路补充连接池上限告警与熔断降级',
            owner: '值班研发',
            status: 'done',
            incident: '订单创建接口 P99 延迟突增',
          },
          {
            text: '发布前自动校验上游与下游超时层级配置',
            owner: '平台运维',
            status: 'open',
            incident: '支付回调 5xx 错误率超阈值',
          },
          {
            text: '在网关层增加慢节点自动摘除与半开探测',
            owner: '基础设施组',
            status: 'open',
            incident: '网关上游健康检查间歇超时',
          },
        ],
      };
    case 'scheduled-inspection:summary':
      return {
        kind: 'pie',
        unit: '',
        slices: [
          { key: 'passed', label: tr('checklist.pass', 'Passed'), value: 42 },
          { key: 'warn', label: tr('evidence.state.warn', 'Warn'), value: 3 },
          { key: 'failed', label: tr('checklist.fail', 'Failed'), value: 1 },
        ],
      };
    case 'post-release-verify:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.004, 'ratio', {
            compare: makeCompare('previous', 0.018, -0.014, 'ratio', 'ok', 'down'),
          }),
          makeField(tr('templates.samples.metrics.p99Latency', 'P99 latency'), 185, 'ms', {
            compare: makeCompare('previous', 310, -125, 'ms', 'ok', 'down'),
          }),
          makeField(tr('templates.samples.metrics.requestRate', 'Request rate'), 1420, 'rps', {
            polarity: 'higher_better',
            compare: makeCompare('previous', 1380, 40, 'rps', 'ok', 'up'),
          }),
        ],
      };
    case 'post-release-verify:error_compare':
      return {
        items: [
          {
            label: tr('templates.samples.metrics.errorRate', 'Error rate'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.018, 'ratio'),
            after: makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.004, 'ratio'),
            delta: -0.014,
            tone: 'ok',
            state: 'ok',
          },
          {
            label: tr('templates.samples.metrics.p99Latency', 'P99 latency'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.p99Latency', 'P99 latency'), 310, 'ms'),
            after: makeField(tr('templates.samples.metrics.p99Latency', 'P99 latency'), 185, 'ms'),
            delta: -125,
            tone: 'ok',
            state: 'ok',
          },
        ],
      };
    case 'capacity-forecast:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.currentWaterline', 'Current waterline'), 0.78, 'ratio', {
            compare: makeCompare('threshold', 0.85, -0.07, 'ratio', 'ok', 'down'),
          }),
          makeField(tr('templates.samples.metrics.cpuUsage', 'CPU usage'), 0.62, 'ratio', {
            compare: makeCompare('baseline', 0.54, 0.08, 'ratio', 'bad', 'up'),
          }),
          makeField(tr('templates.samples.metrics.memoryUsage', 'Memory usage'), 0.74, 'ratio', {
            compare: makeCompare('baseline', 0.68, 0.06, 'ratio', 'bad', 'up'),
          }),
        ],
      };
    case 'capacity-forecast:trend':
      return {
        kind: 'line',
        unit: 'ratio',
        threshold: makeField(tr('kpiCompare.threshold', 'Threshold'), 0.85, 'ratio'),
        series: [
          {
            label: 'db-01 /data',
            unit: 'ratio',
            points: [
              [dayTsAt(0), 0.68],
              [dayTsAt(1), 0.71],
              [dayTsAt(2), 0.74],
              [dayTsAt(3), 0.76],
              [dayTsAt(4), 0.78],
            ],
          },
          {
            label: 'order-service (mem)',
            unit: 'ratio',
            points: [
              [dayTsAt(0), 0.52],
              [dayTsAt(1), 0.54],
              [dayTsAt(2), 0.58],
              [dayTsAt(3), 0.61],
              [dayTsAt(4), 0.64],
            ],
          },
        ],
      };
    case 'capacity-forecast:waterline':
      return {
        kind: 'gauge',
        unit: 'ratio',
        field: makeField(tr('templates.samples.metrics.currentWaterline', 'Current waterline'), 0.78, 'ratio'),
        threshold: makeField(tr('kpiCompare.threshold', 'Threshold'), 0.85, 'ratio'),
      };
    case 'capacity-forecast:ranking':
      return {
        items: [
          { label: 'db-01 /data', value: 0.86, unit: 'ratio' },
          { label: 'worker-02 /var', value: 0.72, unit: 'ratio' },
          { label: 'api-01 /', value: 0.54, unit: 'ratio' },
        ],
      };
    case 'security-posture:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.healthScore', 'Health score'), 89.5, '%', {
            polarity: 'higher_better',
            compare: makeCompare('target', 90, -0.5, '%', 'bad', 'down'),
          }),
          makeField(tr('templates.samples.metrics.warnCount', 'Warnings'), 3, undefined, {
            compare: makeCompare('target', 0, 3, undefined, 'bad', 'up'),
          }),
          makeField(tr('templates.samples.metrics.totalChecks', 'Total checks'), 148, undefined, {
            polarity: 'higher_better',
            compare: makeCompare('previous', 148, 0, undefined, 'info', 'flat'),
          }),
        ],
      };
    case 'security-posture:severity_pie':
      return {
        kind: 'pie',
        unit: '',
        slices: [
          { key: 'high', label: tr('evidence.state.abnormal', 'High'), value: 3 },
          { key: 'medium', label: tr('evidence.state.warn', 'Medium'), value: 11 },
          { key: 'low', label: tr('evidence.state.normal', 'Low'), value: 24 },
        ],
      };
    case 'security-posture:findings':
      return {
        items: [
          {
            text: `node-01 · ${tr('templates.samples.items.findingRootLogin', 'Privileged remote login enabled')}`,
            result: 'fail',
          },
          {
            text: `node-02 · ${tr('templates.samples.items.findingPrivEsc', 'Unrestricted privilege escalation rule')}`,
            result: 'fail',
          },
          {
            text: `node-01 · ${tr('templates.samples.items.findingWritable', 'World-writable directory permission')}`,
            result: 'unknown',
          },
        ],
      };
    case 'trend-comparison:chart':
      return {
        kind: 'line',
        unit: 'ms',
        series: [
          {
            label: 'gateway',
            unit: 'ms',
            points: [
              [tsAt(0), 22],
              [tsAt(5), 28],
              [tsAt(10), 48],
              [tsAt(15), 35],
              [tsAt(20), 26],
            ],
          },
          {
            label: 'order-service',
            unit: 'ms',
            points: [
              [tsAt(0), 44],
              [tsAt(5), 52],
              [tsAt(10), 118],
              [tsAt(15), 82],
              [tsAt(20), 50],
            ],
          },
        ],
      };
    case 'top-n-ranking:chart':
      return {
        kind: 'bar',
        unit: 'ratio',
        categories: [
          { label: 'datastore-01', value: 0.86, unit: 'ratio', semantic: 'error' },
          { label: 'order-service', value: 0.64, unit: 'ratio', semantic: 'warn' },
          { label: 'cache-01', value: 0.42, unit: 'ratio' },
          { label: 'gateway', value: 0.28, unit: 'ratio' },
        ],
      };
    case 'distribution-heatmap:chart':
      return {
        kind: 'heatmap',
        unit: '',
        points: [
          { x: tsAt(0), y: '10ms', value: 42 },
          { x: tsAt(0), y: '50ms', value: 28 },
          { x: tsAt(0), y: '200ms', value: 9 },
          { x: tsAt(5), y: '50ms', value: 36 },
          { x: tsAt(5), y: '200ms', value: 44 },
          { x: tsAt(5), y: '500ms', value: 18 },
          { x: tsAt(10), y: '200ms', value: 24 },
          { x: tsAt(10), y: '500ms', value: 52 },
          { x: tsAt(10), y: '1s', value: 19 },
        ],
      };
  }

  switch (blk.type) {
    case 'callout': {
      const title = blk.title_key ? tr(blk.title_key, blk.title || '') : (blk.title || tr('blocks.defaultTitle.callout', 'Conclusion'));
      return {
        tone: 'warn',
        points: [tr(`templates.summaries.${canonicalKey}`, title)],
      };
    }
    case 'text':
      return { body: tr(`templates.summaries.${canonicalKey}`, tr('blocks.defaultTitle.text', 'Notes')) };
    case 'stats':
      return {
        items: [
          makeField(tr('templates.samples.metrics.totalChecks', 'Total checks'), 128, undefined, {
            polarity: 'higher_better',
            compare: makeCompare('previous', 120, 8, undefined, 'ok'),
          }),
          makeField(tr('templates.samples.metrics.warnCount', 'Warnings'), 2, undefined, {
            compare: makeCompare('target', 0, 2, undefined, 'bad'),
          }),
          makeField(tr('templates.samples.metrics.healthScore', 'Health score'), 96, '%', {
            polarity: 'higher_better',
            compare: makeCompare('target', 95, 1, '%', 'ok'),
          }),
        ],
      };
    case 'chart': {
      const kind = blk.kind ?? 'line';
      if (kind === 'pie' || kind === 'donut') {
        return {
          kind,
          unit: '',
          slices: [
            { key: 'passed', label: tr('checklist.pass', 'Passed'), value: 38 },
            { key: 'warn', label: tr('evidence.state.warn', 'Warn'), value: 4 },
            { key: 'failed', label: tr('checklist.fail', 'Failed'), value: 1 },
          ],
        };
      }
      if (kind === 'bar' || kind === 'stacked_bar') {
        return {
          kind,
          unit: 'ratio',
          categories: [
            { label: 'api-01', value: 0.82, unit: 'ratio', semantic: 'warn' },
            { label: 'api-02', value: 0.64, unit: 'ratio' },
            { label: 'api-03', value: 0.41, unit: 'ratio' },
          ],
        };
      }
      if (kind === 'gauge' || kind === 'progress') {
        return {
          kind,
          unit: 'ratio',
          field: makeField(tr('templates.samples.metrics.currentWaterline', 'Current waterline'), 0.74, 'ratio'),
          threshold: makeField(tr('kpiCompare.threshold', 'Threshold'), 0.85, 'ratio'),
        };
      }
      if (kind === 'area') {
        return {
          kind: 'area',
          unit: 'ratio',
          threshold: makeField(tr('kpiCompare.threshold', 'Threshold'), 0.8, 'ratio'),
          series: [
            {
              label: tr('templates.samples.metrics.cpuUsage', 'CPU usage'),
              unit: 'ratio',
              points: [
                [tsAt(0), 0.32],
                [tsAt(5), 0.44],
                [tsAt(10), 0.68],
                [tsAt(15), 0.56],
                [tsAt(20), 0.42],
              ],
            },
          ],
        };
      }
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', 'Threshold'), 300, 'ms'),
        series: [
          {
            label: 'P99',
            unit: 'ms',
            points: [
              [tsAt(0), 120],
              [tsAt(5), 145],
              [tsAt(10), 380],
              [tsAt(15), 260],
              [tsAt(20), 180],
            ],
          },
        ],
      };
    }
    case 'ranking':
      return {
        items: [
          { label: 'gateway', value: 84, unit: '%' },
          { label: 'order-service', value: 62, unit: '%' },
          { label: 'datastore-01', value: 41, unit: '%' },
        ],
      };
    case 'timeline':
      return {
        events: [
          { at: tsAt(0), label: 'P99 latency breach', kind: 'alert' },
          { at: tsAt(6), label: 'Traffic shifted to backup pool', kind: 'change' },
          { at: tsAt(12), label: 'Metrics recovered below threshold', kind: 'normal' },
        ],
      };
    case 'topology':
      return {
        nodes: [
          { id: 'gw', name: 'gateway', status: 'ok' },
          { id: 'ord', name: 'order-service', status: 'warn' },
          { id: 'ds', name: 'datastore-01', status: 'bad' },
        ],
        edges: [
          { from: 'gw', to: 'ord' },
          { from: 'ord', to: 'ds' },
        ],
      };
    case 'table':
      return {
        columns: [
          { key: 'object', label: tr('blocks.defaultTitle.kv', 'Object') },
          { key: 'value', label: tr('templates.samples.metrics.errorRate', 'Error rate') },
          { key: 'status', label: tr('evidence.state.warn', 'Status') },
        ],
        rows: [
          { object: 'order-service', value: 0.048, status: tr('evidence.state.abnormal', 'Abnormal') },
          { object: 'gateway', value: 0.003, status: tr('evidence.state.normal', 'Normal') },
        ],
      };
    case 'kv':
      return {
        pairs: [
          { key: 'order-service', text: 'v2.4.1' },
          {
            key: tr('templates.samples.metrics.errorRate', 'Error rate'),
            field: makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.048, 'ratio'),
          },
        ],
      };
    case 'evidence':
      return {
        rows: [
          { ref: 'e1', tool: 'query_promql', state: 'ok', summary: 'P99 = 1480 ms (> 500 ms)' },
          { ref: 'e2', tool: 'query_logql', state: 'abnormal', summary: 'timeout x 184' },
        ],
      };
    case 'checklist':
      return {
        items: [
          { text: tr('templates.samples.items.checkPrimary', 'Primary store reachable'), result: 'pass' },
          { text: tr('templates.samples.items.checkLag', 'Replication lag under 50 ms'), result: 'pass' },
        ],
      };
    case 'scorecard':
      return {
        score: 94.5,
        dimensions: [
          { key: 'hosts', passed: 24, judged: 25, unknown: 0, score: 96 },
          { key: 'services', passed: 12, judged: 13, unknown: 0, score: 92 },
          { key: 'security', passed: 19, judged: 20, unknown: 0, score: 95 },
        ],
      };
    case 'comparison':
      return {
        items: [
          {
            label: tr('templates.samples.metrics.errorRate', 'Error rate'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.042, 'ratio'),
            after: makeField(tr('templates.samples.metrics.errorRate', 'Error rate'), 0.008, 'ratio'),
            delta: -0.034,
            tone: 'ok',
            state: 'ok',
          },
          {
            label: tr('templates.samples.metrics.p99Latency', 'P99 latency'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.p99Latency', 'P99 latency'), 1240, 'ms'),
            after: makeField(tr('templates.samples.metrics.p99Latency', 'P99 latency'), 185, 'ms'),
            delta: -1055,
            tone: 'ok',
            state: 'ok',
          },
        ],
      };
    case 'action_list':
      return {
        items: [
          { title: tr('templates.samples.items.actionInspect', 'Inspect connection pool saturation'), kind: 'read_only' },
        ],
      };
    case 'waterfall':
      return {
        duration_ms: 1480,
        rows: [
          { service: 'gateway', operation: 'HTTP POST', offset_ms: 0, duration_ms: 1480, status: 'ok' },
          { service: 'order-service', operation: 'writeOrder', offset_ms: 12, duration_ms: 1410, status: 'error' },
          { service: 'datastore-01', operation: 'INSERT', offset_ms: 24, duration_ms: 1360, status: 'error' },
        ],
      };
    case 'log_excerpt':
      return {
        lines: [
          { index: 1, at: tsAt(10), level: 'ERROR', line: tr('templates.samples.items.logTimeout', 'Connection timeout (5432)') },
          { index: 2, at: tsAt(11), level: 'WARN', line: tr('templates.samples.items.logRetry', 'Retry backoff 200 ms (#2)') },
        ],
      };
    default:
      return null;
  }
}

export function templateDisplayTitle(
  templateKey: string | undefined,
  presets: PageTemplate[],
  personals: PersonalTemplate[],
  t: TFunction<'reports'>,
  fallbackTitle?: string,
): string {
  if (!templateKey) return fallbackTitle ?? '';
  const canonicalKey = canonicalTemplateKey(templateKey);
  const preset = presets.find(p => p.key === templateKey) ?? presets.find(p => p.key === canonicalKey);
  const personal = personals.find(p => p.key === templateKey);
  if (personal?.name) return personal.name;
  const fallback = preset?.title || fallbackTitle || templateKey;
  return t(`templates.titles.${templateKey}`, {
    defaultValue: t(`templates.titles.${canonicalKey}`, { defaultValue: fallback }),
  });
}

export function buildTemplateSnapshot(
  tpl: PageTemplate,
  showExample: boolean,
  t: TFunction<'reports'>,
  options?: { title?: string; summary?: string; sampleKey?: string },
): PageSnapshot {
  const sampleKey = options?.sampleKey ?? tpl.key;
  const canonicalKey = canonicalTemplateKey(sampleKey);
  const title = options?.title ?? t(`templates.titles.${sampleKey}`, {
    defaultValue: t(`templates.titles.${canonicalKey}`, { defaultValue: tpl.title }),
  });
  const summary = options?.summary ?? t(`templates.summaries.${sampleKey}`, {
    defaultValue: t(`templates.summaries.${canonicalKey}`, { defaultValue: tpl.purpose || title }),
  });
  const coverSet = new Set(tpl.cover ?? []);
  const blocks: ResolvedBlock[] = (tpl.blocks ?? []).map(blk => ({
    key: blk.key,
    type: blk.type,
    title: blk.title_key ? t(blk.title_key, { defaultValue: blk.title }) : blk.title,
    title_key: blk.title_key,
    width: blk.width,
    fold: blk.fold,
    cover: coverSet.has(blk.key),
    data: showExample ? sampleDataForBlock(sampleKey, blk, t) : undefined,
    state: showExample ? 'ok' : 'missing',
  }));

  return {
    header: {
      title,
      summary,
    },
    blocks,
    sources: [],
  };
}

/** Projects a saved personal template onto its base PageTemplate, narrowing slots with fixed bindings. */
export function resolvePersonalTemplate(
  personal: PersonalTemplate,
  presets: PageTemplate[],
): PageTemplate | null {
  const canonicalKey = canonicalTemplateKey(personal.template_key);
  const base =
    presets.find(item => item.key === personal.template_key) ??
    presets.find(item => item.key === canonicalKey);
  if (!base) return null;
  const bindings = personal.bindings ?? {};
  const nextSlots: TemplateSlot[] = (base.slots ?? []).map(slot => {
    const bound = bindings[slot.key];
    if (!bound) return slot;
    return {
      ...slot,
      sources: [bound],
    };
  });
  return {
    ...base,
    title: personal.name || base.title,
    slots: nextSlots,
  };
}
