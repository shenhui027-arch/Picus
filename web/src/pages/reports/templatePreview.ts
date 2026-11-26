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

  // Legacy dual-axis artifact alias keeps dual-axis payload for backward-compatible preview tests.
  if (blk.type === 'chart' && tplKey === 'error-latency-dual-axis') {
    return {
      kind: 'line',
      palette: 'signals',
      axis_units: ['ratio', 'ms'],
      series: [
        {
          label: `${tr('templates.samples.objects.orderCore', '下单服务')} (%)`,
          unit: 'ratio',
          axis: 0,
          semantic: 'error',
          points: [
            [tsAt(0), 0.002],
            [tsAt(5), 0.004],
            [tsAt(10), 0.056],
            [tsAt(15), 0.038],
            [tsAt(20), 0.009],
          ],
        },
        {
          label: `${tr('templates.samples.objects.orderCore', '下单服务')} (ms)`,
          unit: 'ms',
          axis: 1,
          points: [
            [tsAt(0), 95],
            [tsAt(5), 140],
            [tsAt(10), 890],
            [tsAt(15), 540],
            [tsAt(20), 175],
          ],
        },
      ],
    };
  }

  const canonicalKey = canonicalTemplateKey(tplKey);
  const k = `${canonicalKey}:${blk.key}`;

  switch (k) {
    /* ---------- 1. Incident templates ---------- */
    case 'incident-postmortem:summary':
      return {
        tone: 'info',
        points: [
          tr('templates.samples.items.rcaPoint1', '账务主库连接池耗尽，引发结算核心超时并拖慢交易网关（P99 升至 3.42 s）。'),
        ],
      };
    case 'incident-postmortem:metrics':
      return {
        items: [
          {
            label: tr('pages.postmortem.duration', '持续时长'),
            label_key: 'pages.postmortem.duration',
            ref: 'postmortem:sample',
            pick: 'duration_seconds',
            value: 840,
            unit: 's',
            state: 'ok',
          },
          {
            label: tr('pages.postmortem.peak', '峰值'),
            label_key: 'pages.postmortem.peak',
            ref: 'postmortem:sample',
            pick: 'metric_peak',
            value: 3.42,
            unit: 's',
            polarity: 'lower_better',
            compare: makeCompare('threshold', 0.5, 2.92, 's', 'bad'),
            state: 'ok',
          },
          {
            label: tr('pages.postmortem.detect', '发现用时'),
            label_key: 'pages.postmortem.detect',
            ref: 'postmortem:sample',
            pick: 'detect_seconds',
            value: 240,
            unit: 's',
            state: 'ok',
          },
          {
            label: tr('pages.postmortem.recover', '恢复用时'),
            label_key: 'pages.postmortem.recover',
            ref: 'postmortem:sample',
            pick: 'recover_seconds',
            value: 600,
            unit: 's',
            state: 'ok',
          },
        ],
      };
    case 'incident-postmortem:metric-1':
    case 'incident-postmortem:metric-2':
    case 'incident-postmortem:metric-3':
      return {
        kind: 'line',
        unit: k.endsWith('2') ? 'ratio' : 'ms',
        threshold: k.endsWith('2')
          ? makeField(tr('kpiCompare.threshold', '阈值'), 0.01, 'ratio')
          : makeField(tr('kpiCompare.threshold', '阈值'), 500, 'ms'),
        series: [
          {
            label: tr('templates.samples.objects.tradeGw', '交易网关'),
            unit: k.endsWith('2') ? 'ratio' : 'ms',
            points: k.endsWith('2')
              ? [
                  [tsAt(0), 0.002],
                  [tsAt(4), 0.068],
                  [tsAt(9), 0.018],
                  [tsAt(14), 0.003],
                ]
              : [
                  [tsAt(0), 140],
                  [tsAt(4), 3420],
                  [tsAt(9), 620],
                  [tsAt(14), 165],
                ],
          },
        ],
      };
    case 'incident-postmortem:impact':
      return {
        pairs: [
          { label_key: 'pages.postmortem.object', text: tr('templates.samples.objects.tradeGw', '交易网关') },
          { label_key: 'pages.postmortem.severity', text: 'P1' },
          {
            label_key: 'pages.postmortem.services',
            text: `${tr('templates.samples.objects.tradeGw', '交易网关')}、${tr('templates.samples.objects.settleCore', '结算核心')}、${tr('templates.samples.objects.ledgerDb', '账务主库')}`,
          },
          { label_key: 'pages.postmortem.serviceCount', field: makeField(tr('pages.postmortem.serviceCount', '受影响服务数'), 3, 'count') },
        ],
      };
    case 'incident-postmortem:timeline':
      return {
        events: [
          { at: tsAt(0), kind: 'onset', phase: 'onset', source: 'alert', label: tr('templates.samples.items.rcaOnset', '账务主库慢查占比跃升') },
          { at: tsAt(4), kind: 'alert', phase: 'detect', source: 'alert', label: tr('templates.samples.items.rcaAlert', '交易网关 5xx 告警触发') },
          { at: tsAt(6), kind: 'diagnose', phase: 'diagnose', source: 'investigation', label: tr('templates.samples.postmortem.evDiagnose', '定位到账务主库连接池阻塞') },
          { at: tsAt(9), kind: 'mitigate', phase: 'mitigate', source: 'approval', label: tr('templates.samples.items.rcaMitigate', '限流降级生效，连接释放') },
          { at: tsAt(12), kind: 'note', phase: 'mitigate', source: '', label: tr('templates.samples.postmortem.evManual', '值班人工核对下游队列清空') },
          { at: tsAt(14), kind: 'recovery', phase: 'recover', source: 'system', label: tr('templates.samples.items.rcaResolved', 'P99 回落至 180 ms 以内') },
        ],
      };
    case 'incident-postmortem:root_cause':
      return {
        body: tr('templates.samples.items.rcaContext', '故障发生前 12 分钟完成一轮批量对账任务调度，并发查询占用大量长连接，叠加定时清理未释放触发排队。'),
      };
    case 'incident-postmortem:topology':
      return {
        center: tr('templates.samples.objects.settleCore', '结算核心'),
        nodes: [
          { id: 'gw', name: tr('templates.samples.objects.tradeGw', '交易网关'), kind: 'service', status: 'warn' },
          { id: 'settle', name: tr('templates.samples.objects.settleCore', '结算核心'), kind: 'service', status: 'bad', highlight: true },
          { id: 'db', name: tr('templates.samples.objects.ledgerDb', '账务主库'), kind: 'datastore', status: 'bad' },
          { id: 'cache', name: tr('templates.samples.objects.reconCache', '对账缓存'), kind: 'cache', status: 'ok' },
        ],
        edges: [
          { from: 'gw', to: 'settle', state: 'bad' },
          { from: 'settle', to: 'db', state: 'bad' },
          { from: 'settle', to: 'cache', state: 'ok' },
        ],
      };
    case 'incident-postmortem:evidence':
      return {
        rows: [
          { ref: 'E1', tool: 'query_promql', state: 'abnormal', finding: tr('templates.samples.items.rcaEvid1', '连接池活跃数 200/200，等待 68') },
          { ref: 'E2', tool: 'get_trace', state: 'abnormal', finding: tr('templates.samples.items.rcaEvid2', '账务写入阶段耗时 3.12 s') },
          { ref: 'E3', tool: 'query_logql', state: 'normal', finding: tr('templates.samples.items.rcaEvid3', '缓存节点无异常错误日志') },
        ],
      };
    case 'incident-postmortem:candidates':
      return {
        items: [
          {
            object: `${tr('templates.samples.objects.ledgerDb', '账务主库')} · ${tr('templates.samples.items.connPool', '连接池')}`,
            kind: 'datastore',
            bar: 0.91,
            status: 'adopted',
            reason: tr('templates.samples.items.reasonLockWait', '锁等待队列积压'),
          },
          {
            object: `${tr('templates.samples.objects.reconCache', '对账缓存')} · ${tr('templates.samples.items.clusterLabel', '集群')}`,
            kind: 'cache',
            bar: 0.14,
            status: 'excluded',
            reason: tr('templates.samples.items.reasonCacheNormal', '命中率与延迟平稳'),
          },
        ],
      };
    case 'incident-postmortem:verification':
      return {
        items: [
          { text: tr('templates.samples.items.verifyCpu', '主库所在宿主机 CPU 与磁盘 I/O 低于 45%'), result: 'pass' },
          { text: tr('templates.samples.items.verifyCache', '对账缓存命中率维持 99.1%'), result: 'pass' },
        ],
      };
    case 'incident-postmortem:disposal':
      return {
        columns: [
          { key: 'at' },
          { key: 'kind' },
          { key: 'title' },
          { key: 'object' },
          { key: 'status' },
          { key: 'finished_at' },
        ],
        rows: [
          {
            at: tsAt(8),
            kind: 'approval',
            title: tr('templates.samples.postmortem.disposalLimitPool', '下调批量对账并发度并释放空闲连接'),
            object: tr('templates.samples.objects.ledgerDb', '账务主库'),
            status: 'succeeded',
            finished_at: tsAt(10),
          },
          {
            at: tsAt(11),
            kind: 'workflow',
            title: tr('templates.samples.postmortem.disposalVerifyWorkflow', '核心链路拨测复检工作流'),
            object: tr('templates.samples.objects.tradeGw', '交易网关'),
            status: 'succeeded',
            finished_at: tsAt(13),
          },
        ],
      };
    case 'incident-postmortem:action_items':
      return {
        columns: [
          { key: 'text' },
          { key: 'type' },
          { key: 'owner' },
          { key: 'due' },
          { key: 'status' },
        ],
        rows: [
          {
            text: tr('templates.samples.monthly.act1Text', '为下游访问链路补充连接池上限告警与熔断降级'),
            type: 'prevent',
            owner: tr('templates.samples.monthly.act1Owner', '值班研发'),
            due: '2026-11-10',
            status: 'open',
          },
          {
            text: tr('templates.samples.postmortem.actionDetect', '增加慢查询占比与连接池等待时长阈值告警'),
            type: 'detect',
            owner: tr('templates.samples.monthly.act2Owner', '平台运维'),
            due: '2027-01-15',
            status: 'open',
          },
          {
            text: tr('templates.samples.postmortem.actionDone', '梳理批处理作业与在线交易隔离规范'),
            type: '',
            owner: tr('templates.samples.monthly.act3Owner', '基础设施组'),
            due: '2026-11-20',
            status: 'done',
          },
        ],
      };
    case 'incident-postmortem:lessons':
      return {
        body: tr('templates.samples.postmortem.lessonsBody', '离线批处理与在线核心库应物理或连接池隔离；跨服务降级开关需定期在低峰期演练。'),
      };
    case 'incident-postmortem:gaps':
      return {
        items: [
          { text: tr('templates.samples.items.rcaGap1', '下游外部回调通道缺少独立延迟采样'), result: 'unknown' },
        ],
      };
    case 'incident-postmortem:process':
      return {
        items: [
          makeField(tr('pages.stats.evidence', '依据'), 16, 'count', { polarity: 'neutral' }),
          makeField(tr('pages.stats.gaps', '缺口'), 1, 'count', { polarity: 'lower_better' }),
          makeField(tr('pages.stats.checks', '核验'), 2, 'count', { polarity: 'higher_better' }),
          makeField(tr('pages.stats.duration', '用时'), 98, 's', { polarity: 'lower_better' }),
        ],
      };

    case 'rca-investigation:conclusion':
      return {
        tone: 'bad',
        points: [
          tr('templates.samples.items.rcaPoint1', '账务主库连接池耗尽，引发结算核心超时并拖慢交易网关（P99 升至 3.42 s）。'),
          tr('templates.samples.items.rcaPoint2', '对账缓存命中率保持 99.1%，已排除缓存穿透。'),
        ],
      };
    case 'rca-investigation:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.incidentDuration', '事件时长'), 14, 'min', {
            compare: makeCompare('previous', 8, 6, 'min', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p99Peak', 'P99 峰值'), 3420, 'ms', {
            compare: makeCompare('threshold', 500, 2920, 'ms', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.068, 'ratio', {
            compare: makeCompare('threshold', 0.01, 0.058, 'ratio', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.affectedServices', '受影响服务'), 3, undefined, {
            compare: makeCompare('baseline', 1, 2, undefined, 'bad'),
          }),
        ],
      };
    case 'rca-investigation:candidates':
      return {
        items: [
          {
            object: `${tr('templates.samples.objects.ledgerDb', '账务主库')} · ${tr('templates.samples.items.connPool', '连接池')}`,
            kind: 'datastore',
            bar: 0.91,
            status: 'adopted',
            reason: tr('templates.samples.items.reasonLockWait', '锁等待队列积压'),
          },
          {
            object: `${tr('templates.samples.objects.settleCore', '结算核心')} · ${tr('templates.samples.items.workerThread', '工作线程')}`,
            kind: 'service',
            bar: 0.47,
            status: 'undecided',
            reason: tr('templates.samples.items.reasonRetryStorm', '上游重试放大'),
          },
          {
            object: `${tr('templates.samples.objects.reconCache', '对账缓存')} · ${tr('templates.samples.items.clusterLabel', '集群')}`,
            kind: 'cache',
            bar: 0.14,
            status: 'excluded',
            reason: tr('templates.samples.items.reasonCacheNormal', '命中率与延迟平稳'),
          },
        ],
      };
    case 'rca-investigation:timeline':
      return {
        events: [
          { at: tsAt(0), label: tr('templates.samples.items.rcaOnset', '账务主库慢查占比跃升'), kind: 'onset' },
          { at: tsAt(4), label: tr('templates.samples.items.rcaAlert', '交易网关 5xx 告警触发'), kind: 'first_alert' },
          { at: tsAt(9), label: tr('templates.samples.items.rcaMitigate', '限流降级生效，连接释放'), kind: 'recovery' },
          { at: tsAt(14), label: tr('templates.samples.items.rcaResolved', 'P99 回落至 180 ms 以内'), kind: 'resolved' },
        ],
      };
    case 'rca-investigation:topology':
      return {
        center: tr('templates.samples.objects.settleCore', '结算核心'),
        nodes: [
          { id: 'gw', name: tr('templates.samples.objects.tradeGw', '交易网关'), kind: 'service', status: 'warn' },
          { id: 'settle', name: tr('templates.samples.objects.settleCore', '结算核心'), kind: 'service', status: 'bad', highlight: true },
          { id: 'db', name: tr('templates.samples.objects.ledgerDb', '账务主库'), kind: 'datastore', status: 'bad' },
          { id: 'cache', name: tr('templates.samples.objects.reconCache', '对账缓存'), kind: 'cache', status: 'ok' },
        ],
        edges: [
          { from: 'gw', to: 'settle', state: 'bad' },
          { from: 'settle', to: 'db', state: 'bad' },
          { from: 'settle', to: 'cache', state: 'ok' },
        ],
      };
    case 'rca-investigation:impact':
      return {
        pairs: [
          { key: tr('doc.cover.object', '对象'), text: tr('templates.samples.objects.tradeGw', '交易网关') },
          { key: tr('pages.impact.agreement', '算法一致性'), text: tr('agreement.top', '与算法首选一致') },
        ],
      };
    case 'rca-investigation:verification':
      return {
        items: [
          { text: tr('templates.samples.items.verifyCpu', '主库所在宿主机 CPU 与磁盘 I/O 低于 45%'), result: 'pass' },
          { text: tr('templates.samples.items.verifyCache', '对账缓存命中率维持 99.1%'), result: 'pass' },
          { text: tr('templates.samples.items.verifyPool', '连接池等待线程数达上限 200'), result: 'fail' },
        ],
      };
    case 'rca-investigation:evidence':
      return {
        rows: [
          { ref: 'E1', tool: 'query_promql', state: 'abnormal', finding: tr('templates.samples.items.rcaEvid1', '连接池活跃数 200/200，等待 68') },
          { ref: 'E2', tool: 'get_trace', state: 'abnormal', finding: tr('templates.samples.items.rcaEvid2', '账务写入阶段耗时 3.12 s') },
          { ref: 'E3', tool: 'query_logql', state: 'normal', finding: tr('templates.samples.items.rcaEvid3', '缓存节点无异常错误日志') },
        ],
      };
    case 'rca-investigation:context':
      return {
        body: tr('templates.samples.items.rcaContext', '故障发生前 12 分钟完成一轮批量对账任务调度，并发查询占用大量长连接，叠加定时清理未释放触发排队。'),
      };
    case 'rca-investigation:gaps':
      return {
        items: [
          { text: tr('templates.samples.items.rcaGap1', '下游外部回调通道缺少独立延迟采样'), result: 'unknown' },
        ],
      };
    case 'rca-investigation:actions':
      return {
        items: [
          { title: tr('templates.samples.items.rcaAction1', '限制批量对账并发度并设置连接超时'), kind: 'approval' },
          { title: tr('templates.samples.items.actionInspect', '检查连接池占用与活跃会话'), kind: 'read_only' },
        ],
      };
    case 'rca-investigation:process':
      return {
        items: [
          makeField(tr('pages.stats.evidence', '依据'), 16, 'count', { polarity: 'neutral' }),
          makeField(tr('pages.stats.gaps', '缺口'), 1, 'count', { polarity: 'lower_better' }),
          makeField(tr('pages.stats.checks', '核验'), 3, 'count', { polarity: 'higher_better' }),
          makeField(tr('pages.stats.duration', '用时'), 98, 's', { polarity: 'lower_better' }),
        ],
      };

    /* ---------- 2. Service health & merged analysis templates ---------- */
    case 'service-health:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.requestRate', '请求速率'), 1920, 'rps', {
            polarity: 'higher_better',
            compare: makeCompare('baseline', 1480, 440, 'rps', 'ok'),
          }),
          makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.056, 'ratio', {
            compare: makeCompare('threshold', 0.02, 0.036, 'ratio', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p95Latency', 'P95 延迟'), 385, 'ms', {
            compare: makeCompare('baseline', 165, 220, 'ms', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 890, 'ms', {
            compare: makeCompare('threshold', 500, 390, 'ms', 'bad'),
          }),
        ],
      };
    case 'service-health:quantiles':
      return {
        items: [
          makeField(tr('templates.samples.metrics.p50Latency', 'P50 延迟'), 36, 'ms', {
            compare: makeCompare('baseline', 32, 4, 'ms', 'info'),
          }),
          makeField(tr('templates.samples.metrics.p95Latency', 'P95 延迟'), 385, 'ms', {
            compare: makeCompare('threshold', 300, 85, 'ms', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 890, 'ms', {
            compare: makeCompare('threshold', 500, 390, 'ms', 'bad'),
          }),
        ],
      };
    case 'service-health:signals':
      return {
        kind: 'line',
        palette: 'signals',
        axis_units: ['ratio', 'ms'],
        series: [
          {
            label: `${tr('templates.samples.objects.orderCore', '下单服务')} (%)`,
            unit: 'ratio',
            axis: 0,
            semantic: 'error',
            points: [
              [tsAt(0), 0.002],
              [tsAt(4), 0.003],
              [tsAt(8), 0.018],
              [tsAt(12), 0.056],
              [tsAt(16), 0.041],
              [tsAt(20), 0.014],
              [tsAt(24), 0.004],
            ],
          },
          {
            label: `${tr('templates.samples.objects.orderCore', '下单服务')} (ms)`,
            unit: 'ms',
            axis: 1,
            points: [
              [tsAt(0), 95],
              [tsAt(4), 118],
              [tsAt(8), 360],
              [tsAt(12), 890],
              [tsAt(16), 620],
              [tsAt(20), 240],
              [tsAt(24), 130],
            ],
          },
        ],
      };
    case 'service-health:error_rate':
      return {
        kind: 'line',
        unit: 'ratio',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 0.02, 'ratio'),
        series: [
          {
            label: tr('templates.samples.metrics.errorRate', '错误率'),
            unit: 'ratio',
            semantic: 'error',
            points: [
              [tsAt(0), 0.002],
              [tsAt(4), 0.003],
              [tsAt(8), 0.018],
              [tsAt(12), 0.056],
              [tsAt(16), 0.041],
              [tsAt(20), 0.014],
              [tsAt(24), 0.004],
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
            label: tr('templates.samples.metrics.requestRate', '请求速率'),
            unit: 'rps',
            points: [
              [tsAt(0), 860],
              [tsAt(4), 910],
              [tsAt(8), 1480],
              [tsAt(12), 1920],
              [tsAt(16), 1650],
              [tsAt(20), 1310],
              [tsAt(24), 1180],
            ],
          },
        ],
      };
    case 'service-health:error_groups':
      return {
        kind: 'bar',
        unit: 'count',
        categories: [
          { label: '504 Gateway Timeout', value: 218, unit: 'count', semantic: 'error' },
          { label: '503 Service Unavailable', value: 94, unit: 'count', semantic: 'warn' },
          { label: '500 Internal Error', value: 38, unit: 'count' },
          { label: '429 Rate Limited', value: 14, unit: 'count' },
        ],
      };
    case 'service-health:hotspots':
      return {
        items: [
          { label: 'POST /orders/submit', value: 890, unit: 'ms' },
          { label: 'POST /inventory/lock', value: 520, unit: 'ms' },
          { label: 'GET /orders/detail', value: 96, unit: 'ms' },
        ],
      };
    case 'service-health:topology':
      return {
        center: tr('templates.samples.objects.orderCore', '下单服务'),
        nodes: [
          { id: 'edge', name: tr('templates.samples.objects.routeEntry', '路由入口'), status: 'ok' },
          { id: 'order', name: tr('templates.samples.objects.orderCore', '下单服务'), status: 'warn' },
          { id: 'stock', name: tr('templates.samples.objects.stockSvc', '库存服务'), status: 'bad' },
        ],
        edges: [
          { from: 'edge', to: 'order', state: 'ok' },
          { from: 'order', to: 'stock', state: 'bad' },
        ],
      };
    case 'service-health:trace':
      return {
        duration_ms: 890,
        rows: [
          { service: tr('templates.samples.objects.routeEntry', '路由入口'), operation: 'POST /orders/submit', offset_ms: 0, duration_ms: 890, status: 'ok' },
          { service: tr('templates.samples.objects.orderCore', '下单服务'), operation: 'createOrder', offset_ms: 14, duration_ms: 842, status: 'error' },
          { service: tr('templates.samples.objects.stockSvc', '库存服务'), operation: 'reserveStock', offset_ms: 32, duration_ms: 785, status: 'error' },
        ],
      };
    case 'service-health:distribution':
      return {
        kind: 'heatmap',
        unit: 'count',
        points: [
          { x: tsAt(0), y: '20ms', value: 64 },
          { x: tsAt(0), y: '100ms', value: 22 },
          { x: tsAt(0), y: '500ms', value: 4 },
          { x: tsAt(8), y: '100ms', value: 38 },
          { x: tsAt(8), y: '500ms', value: 51 },
          { x: tsAt(8), y: '1s', value: 27 },
          { x: tsAt(16), y: '20ms', value: 52 },
          { x: tsAt(16), y: '100ms', value: 29 },
          { x: tsAt(16), y: '500ms', value: 9 },
        ],
      };
    case 'service-health:logs':
      return {
        lines: [
          { index: 1, at: tsAt(12), level: 'ERROR', line: tr('templates.samples.items.svcLog1', '下游库存扣减请求超时（800 ms）') },
          { index: 2, at: tsAt(13), level: 'WARN', line: tr('templates.samples.items.svcLog2', '触发熔断半开探测，失败率 5.6%') },
        ],
      };
    case 'service-health:actions':
      return {
        items: [
          { title: tr('templates.samples.items.svcAction1', '核查库存服务锁竞争与下游超时配置'), kind: 'read_only' },
        ],
      };

    /* ---------- 3. Pod OOM & restart review (sawtooth climb & drop) ---------- */
    case 'pod-oom-restart:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.memoryPeak', '内存峰值'), 1022, 'MiB', {
            compare: makeCompare('threshold', 1024, -2, 'MiB', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.restarts', '重启次数'), 4, 'count', {
            compare: makeCompare('threshold', 0, 4, 'count', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.oomKills', 'OOM 次数'), 3, 'count', {
            compare: makeCompare('previous', 0, 3, 'count', 'bad'),
          }),
        ],
      };
    case 'pod-oom-restart:memory':
      // Sawtooth climb-to-limit & sudden drop on each OOM kill restart.
      return {
        kind: 'line',
        unit: 'MiB',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 1024, 'MiB'),
        series: [
          {
            label: tr('templates.samples.objects.transcodePod', '转码工作负载'),
            unit: 'MiB',
            points: [
              [tsAt(0), 410],
              [tsAt(3), 620],
              [tsAt(6), 845],
              [tsAt(9), 1018],
              [tsAt(10), 290],
              [tsAt(13), 560],
              [tsAt(16), 830],
              [tsAt(19), 1022],
              [tsAt(20), 310],
              [tsAt(23), 690],
              [tsAt(26), 948],
            ],
          },
        ],
      };
    case 'pod-oom-restart:timeline':
      return {
        events: [
          { at: tsAt(9), label: tr('templates.samples.items.oomEvent1', '内存超限触发重启（退出码 137）'), kind: 'restart' },
          { at: tsAt(19), label: tr('templates.samples.items.oomEvent2', '二次 OOM 被内核终止（退出码 137）'), kind: 'restart' },
          { at: tsAt(26), label: tr('templates.samples.items.oomEvent3', '当前常驻内存升至 948 MiB，逼近限额'), kind: 'alert' },
        ],
      };
    case 'pod-oom-restart:identity':
      return {
        pairs: [
          { key: tr('templates.samples.items.workloadLabel', '工作负载'), text: tr('templates.samples.objects.transcodePod', '转码工作负载') },
          { key: tr('table.columns.host', '主机'), text: tr('templates.samples.objects.computeNode07', '计算宿主机-07') },
          { key: tr('pages.slots.memory_limit', '内存限额'), field: makeField(tr('pages.slots.memory_limit', '内存限额'), 1024, 'MiB') },
        ],
      };
    case 'pod-oom-restart:actions':
      return {
        items: [
          { title: tr('templates.samples.items.oomAction1', '将容器内存限额由 1 GiB 调整至 2 GiB 并限制批处理缓存'), kind: 'approval' },
        ],
      };

    /* ---------- 4. Log surge analysis (sharp sudden spike in stacked bars) ---------- */
    case 'log-surge-analysis:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.errorLogRate', '错误日志速率'), 610, '/min', {
            compare: makeCompare('baseline', 34, 576, '/min', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.errorShare', '异常日志占比'), 0.314, 'ratio', {
            compare: makeCompare('threshold', 0.05, 0.264, 'ratio', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.newPatterns', '新增异常模式'), 5, 'count', {
            compare: makeCompare('previous', 0, 5, 'count', 'bad'),
          }),
        ],
      };
    case 'log-surge-analysis:levels':
      // Calm baseline followed by a sudden 18x error surge, then gradual decay after rollback.
      return {
        kind: 'stacked_bar',
        orientation: 'vertical',
        unit: 'count',
        categories: [
          { label: '14:00', series: 'INFO', value: 180, unit: 'count' },
          { label: '14:00', series: 'WARN', value: 24, unit: 'count', semantic: 'warn' },
          { label: '14:00', series: 'ERROR', value: 8, unit: 'count', semantic: 'error' },
          { label: '14:05', series: 'INFO', value: 195, unit: 'count' },
          { label: '14:05', series: 'WARN', value: 28, unit: 'count', semantic: 'warn' },
          { label: '14:05', series: 'ERROR', value: 11, unit: 'count', semantic: 'error' },
          { label: '14:10', series: 'INFO', value: 188, unit: 'count' },
          { label: '14:10', series: 'WARN', value: 26, unit: 'count', semantic: 'warn' },
          { label: '14:10', series: 'ERROR', value: 9, unit: 'count', semantic: 'error' },
          { label: '14:15', series: 'INFO', value: 210, unit: 'count' },
          { label: '14:15', series: 'WARN', value: 110, unit: 'count', semantic: 'warn' },
          { label: '14:15', series: 'ERROR', value: 420, unit: 'count', semantic: 'error' },
          { label: '14:20', series: 'INFO', value: 205, unit: 'count' },
          { label: '14:20', series: 'WARN', value: 145, unit: 'count', semantic: 'warn' },
          { label: '14:20', series: 'ERROR', value: 610, unit: 'count', semantic: 'error' },
          { label: '14:25', series: 'INFO', value: 198, unit: 'count' },
          { label: '14:25', series: 'WARN', value: 118, unit: 'count', semantic: 'warn' },
          { label: '14:25', series: 'ERROR', value: 540, unit: 'count', semantic: 'error' },
          { label: '14:30', series: 'INFO', value: 192, unit: 'count' },
          { label: '14:30', series: 'WARN', value: 64, unit: 'count', semantic: 'warn' },
          { label: '14:30', series: 'ERROR', value: 290, unit: 'count', semantic: 'error' },
          { label: '14:35', series: 'INFO', value: 186, unit: 'count' },
          { label: '14:35', series: 'WARN', value: 32, unit: 'count', semantic: 'warn' },
          { label: '14:35', series: 'ERROR', value: 95, unit: 'count', semantic: 'error' },
        ],
      };
    case 'log-surge-analysis:patterns':
      return {
        items: [
          { label: tr('templates.samples.items.logPat1', '规则引擎字典加载空指针异常'), value: 1420, unit: 'count' },
          { label: tr('templates.samples.items.logPat2', '下游超时后熔断拒绝请求'), value: 486, unit: 'count' },
          { label: tr('templates.samples.items.logPat3', '配置版本号解析校验失败'), value: 173, unit: 'count' },
        ],
      };
    case 'log-surge-analysis:samples':
      return {
        lines: [
          { index: 1, at: tsAt(15), level: 'ERROR', service: tr('templates.samples.objects.riskSvc', '风控校验服务'), line: tr('templates.samples.items.logSample1', '规则快照校验异常：缺少必填字段 rule_epoch') },
          { index: 2, at: tsAt(16), level: 'WARN', service: tr('templates.samples.objects.riskSvc', '风控校验服务'), line: tr('templates.samples.items.logSample2', '降级使用本地上一份可用规则集（版本 41）') },
        ],
      };
    case 'log-surge-analysis:changes':
      return {
        events: [
          { at: tsAt(14), label: tr('templates.samples.items.logChange1', '下发风控规则包 v42'), kind: 'change' },
          { at: tsAt(15), label: tr('templates.samples.items.logChange2', 'ERROR 日志量跃升至基线 18 倍'), kind: 'alert' },
          { at: tsAt(27), label: tr('templates.samples.items.logChange3', '回退规则包至 v41'), kind: 'recovery' },
        ],
      };

    /* ---------- 5. Post-release verification (step-down improvement) ---------- */
    case 'post-release-verify:conclusion':
      return {
        tone: 'ok',
        points: [
          tr('templates.samples.items.releaseVerdict', '建议放行：检索推荐服务变更后错误率由 2.45% 降至 0.35%，P99 延迟由 352 ms 降至 152 ms。'),
        ],
      };
    case 'post-release-verify:comparison':
      return {
        items: [
          {
            label: tr('templates.samples.metrics.errorRate', '错误率'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.0245, 'ratio'),
            after: makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.0035, 'ratio'),
            delta: -0.021,
            tone: 'ok',
            state: 'ok',
          },
          {
            label: tr('templates.samples.metrics.p99Latency', 'P99 延迟'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 352, 'ms'),
            after: makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 152, 'ms'),
            delta: -200,
            tone: 'ok',
            state: 'ok',
          },
          {
            label: tr('templates.samples.metrics.requestRate', '请求速率'),
            direction: 'higher_better',
            before: makeField(tr('templates.samples.metrics.requestRate', '请求速率'), 2140, 'rps'),
            after: makeField(tr('templates.samples.metrics.requestRate', '请求速率'), 2290, 'rps'),
            delta: 150,
            tone: 'ok',
            state: 'ok',
          },
        ],
      };
    case 'post-release-verify:error_rate':
      // Step-down transition after deployment.
      return {
        kind: 'line',
        unit: 'ratio',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 0.01, 'ratio'),
        series: [
          {
            label: `${tr('templates.samples.objects.searchSvc', '检索推荐服务')} · ${tr('templates.samples.metrics.errorRate', '错误率')}`,
            unit: 'ratio',
            points: [
              [tsAt(0), 0.024],
              [tsAt(3), 0.026],
              [tsAt(6), 0.023],
              [tsAt(9), 0.025],
              [tsAt(12), 0.005],
              [tsAt(15), 0.004],
              [tsAt(18), 0.003],
              [tsAt(21), 0.003],
            ],
          },
        ],
      };
    case 'post-release-verify:p99':
      // Step-down latency drop after release.
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 250, 'ms'),
        series: [
          {
            label: `${tr('templates.samples.objects.searchSvc', '检索推荐服务')} · P99`,
            unit: 'ms',
            points: [
              [tsAt(0), 340],
              [tsAt(3), 355],
              [tsAt(6), 348],
              [tsAt(9), 362],
              [tsAt(12), 168],
              [tsAt(15), 155],
              [tsAt(18), 149],
              [tsAt(21), 152],
            ],
          },
        ],
      };
    case 'post-release-verify:errors':
      return {
        lines: [
          { index: 1, at: tsAt(15), level: 'INFO', line: tr('templates.samples.items.releaseLogOk', '变更窗口后未再捕获新的异常堆栈') },
        ],
      };
    case 'post-release-verify:probes':
      return {
        items: [
          { text: tr('templates.samples.items.probeReady', '健康探针连续 15 分钟全绿'), result: 'pass' },
          { text: tr('templates.samples.items.probeCanary', '灰度流量切换后错误率为 0.35%'), result: 'pass' },
          { text: tr('templates.samples.items.probeRollback', '上一稳定版本镜像与配置已保留'), result: 'pass' },
        ],
      };
    case 'post-release-verify:evidence':
      return {
        rows: [
          { ref: 'E1', tool: 'query_promql', state: 'ok', finding: tr('templates.samples.items.releaseEvid1', '变更前 30 分钟错误率 2.45%，P99 352 ms') },
          { ref: 'E2', tool: 'query_promql', state: 'normal', finding: tr('templates.samples.items.releaseEvid2', '变更后 30 分钟错误率 0.35%，P99 152 ms') },
        ],
      };

    /* ---------- 6. General analysis (smooth diurnal/traffic wave) ---------- */
    case 'general-analysis:conclusion':
      return {
        tone: 'ok',
        points: [
          tr('templates.samples.items.genConclusion', '消息推送服务在高峰时段延迟平滑抬升至 312 ms，始终低于 350 ms 阈值，投递成功率维持 99.94%。'),
        ],
      };
    case 'general-analysis:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.p95Latency', 'P95 延迟'), 238, 'ms', {
            compare: makeCompare('threshold', 350, -112, 'ms', 'ok', 'down'),
          }),
          makeField(tr('templates.samples.metrics.deliverySuccess', '投递成功率'), 99.94, '%', {
            polarity: 'higher_better',
            compare: makeCompare('target', 99.9, 0.04, '%', 'ok', 'up', 'pp'),
          }),
          makeField(tr('templates.samples.metrics.queueBacklog', '队列积压'), 120, 'count', {
            compare: makeCompare('baseline', 145, -25, 'count', 'ok', 'down'),
          }),
        ],
      };
    case 'general-analysis:main':
      // Smooth periodic traffic-driven latency wave staying below threshold.
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 350, 'ms'),
        series: [
          {
            label: tr('templates.samples.objects.pushSvc', '消息推送服务'),
            unit: 'ms',
            points: [
              [tsAt(0), 142],
              [tsAt(3), 168],
              [tsAt(6), 224],
              [tsAt(9), 312],
              [tsAt(12), 295],
              [tsAt(15), 238],
              [tsAt(18), 184],
              [tsAt(21), 156],
            ],
          },
        ],
      };
    case 'general-analysis:evidence':
      return {
        rows: [
          { ref: 'E1', tool: 'query_promql', state: 'ok', finding: tr('templates.samples.items.genEvid1', '投递延迟峰值 312 ms（阈值 350 ms）') },
          { ref: 'E2', tool: 'query_logql', state: 'normal', finding: tr('templates.samples.items.genEvid2', '近 1 小时死信队列新增为 0') },
        ],
      };

    /* ---------- 7. Daily health brief ---------- */
    case 'daily-health-brief:metrics':
      return {
        items: [
          makeField(tr('pages.briefSlots.alerts', '活跃告警'), 3, 'count', {
            compare: makeCompare('previous', 6, -3, 'count', 'ok', 'down'),
          }),
          makeField(tr('pages.briefSlots.activeIncidents', '未解决事件'), 1, 'count', {
            compare: makeCompare('target', 0, 1, 'count', 'bad', 'up'),
          }),
          makeField(tr('pages.briefSlots.approvals', '待审批'), 4, 'count', {
            compare: makeCompare('previous', 2, 2, 'count', 'bad', 'up'),
          }),
        ],
      };
    case 'daily-health-brief:incidents':
      return {
        kind: 'bar',
        unit: 'count',
        categories: [
          { label: '11-19', value: 2, unit: 'count' },
          { label: '11-20', value: 5, unit: 'count', semantic: 'warn' },
          { label: '11-21', value: 3, unit: 'count' },
          { label: '11-22', value: 1, unit: 'count' },
          { label: '11-23', value: 4, unit: 'count' },
          { label: '11-24', value: 2, unit: 'count' },
          { label: '11-25', value: 1, unit: 'count' },
        ],
      };
    case 'daily-health-brief:waterline':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: '%',
        categories: [
          { label: `${tr('templates.samples.objects.eastStorage01', '华东存储节点-01')} /data`, value: 84.6, unit: '%', semantic: 'warn' },
          { label: `${tr('templates.samples.objects.northCompute04', '华北计算节点-04')} /var`, value: 76.2, unit: '%' },
          { label: `${tr('templates.samples.objects.backupNode02', '备份归档节点-02')} /archive`, value: 63.5, unit: '%' },
          { label: `${tr('templates.samples.objects.appNode08', '应用节点-08')} /`, value: 51.8, unit: '%' },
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
          {
            name: tr('templates.samples.objects.coreTradeSvc', '核心交易服务'),
            namespace: 'prod-core',
            environment: 'prod',
            status: 'healthy',
            error_rate: 0.001,
            p99_seconds: 0.14,
          },
          {
            name: tr('templates.samples.objects.billSyncSvc', '账单同步服务'),
            namespace: 'prod-fin',
            environment: 'prod',
            status: 'degraded',
            error_rate: 0.024,
            p99_seconds: 0.68,
          },
          {
            name: tr('templates.samples.objects.userAuthSvc', '用户认证服务'),
            namespace: 'prod-auth',
            environment: 'prod',
            status: 'healthy',
            error_rate: 0.0005,
            p99_seconds: 0.09,
          },
        ],
      };

    /* ---------- 8. Scheduled inspection ---------- */
    case 'scheduled-inspection:score':
      return {
        score: 93.4,
        dimensions: [
          { key: 'hosts', passed: 27, judged: 29, unknown: 0, score: 93.1 },
          { key: 'services', passed: 16, judged: 16, unknown: 0, score: 100 },
          { key: 'security', passed: 11, judged: 15, unknown: 1, score: 86.7 },
        ],
      };
    case 'scheduled-inspection:counts':
      return {
        items: [
          makeField(tr('pages.inspection.pass', '通过'), 54, 'count', {
            polarity: 'higher_better',
            compare: makeCompare('previous', 51, 3, 'count', 'ok', 'up'),
          }),
          makeField(tr('pages.inspection.warn', '警告'), 4, 'count', {
            compare: makeCompare('previous', 5, -1, 'count', 'ok', 'down'),
          }),
          makeField(tr('pages.inspection.fail', '失败'), 2, 'count', {
            compare: makeCompare('previous', 1, 1, 'count', 'bad', 'up'),
          }),
        ],
      };
    case 'scheduled-inspection:distribution':
      return {
        kind: 'donut',
        unit: 'count',
        slices: [
          { key: 'pass', label: tr('pages.inspection.pass', '通过'), value: 54 },
          { key: 'warn', label: tr('pages.inspection.warn', '警告'), value: 4 },
          { key: 'fail', label: tr('pages.inspection.fail', '失败'), value: 2 },
          { key: 'nodata', label: tr('pages.inspection.nodata', '无数据'), value: 1 },
        ],
      };
    case 'scheduled-inspection:changes':
      return {
        columns: [
          { key: 'device_name' },
          { key: 'check_id' },
          { key: 'value' },
          { key: 'status' },
          { key: 'change' },
        ],
        rows: [
          { device_name: tr('templates.samples.objects.prodNode11', '生产节点-11'), check_id: 'disk', value: '94.2%', status: 'fail', change: 'new' },
          { device_name: tr('templates.samples.objects.prodNode14', '生产节点-14'), check_id: 'memory', value: '86.5%', status: 'warn', change: 'worse' },
          { device_name: tr('templates.samples.objects.coreStore02', '核心存储-02'), check_id: 'time', value: '3 ms', status: 'pass', change: 'recovered' },
        ],
      };
    case 'scheduled-inspection:checks':
      return {
        items: [
          { text: tr('templates.samples.items.checkPrimary', '主库连接可用性正常'), result: 'pass' },
          { text: tr('templates.samples.items.checkLag', '主从复制延迟低于 50 ms'), result: 'pass' },
          { text: tr('templates.samples.items.checkDiskCap', '生产节点-11 /var/log 分区容量低于 90%'), result: 'fail' },
        ],
      };

    /* ---------- 9. Capacity forecast (steady climb crossing threshold) ---------- */
    case 'capacity-forecast:hosts':
      // Steady monotonic climb crossing the 85% warning line over 7 days.
      return {
        kind: 'line',
        unit: '%',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 85, '%'),
        series: [
          {
            label: tr('templates.samples.objects.primaryVolA', '主库存储卷-甲'),
            unit: '%',
            points: [
              [dayTsAt(0), 74.2],
              [dayTsAt(1), 76.5],
              [dayTsAt(2), 78.9],
              [dayTsAt(3), 81.1],
              [dayTsAt(4), 83.4],
              [dayTsAt(5), 85.8],
              [dayTsAt(6), 88.1],
            ],
          },
          {
            label: tr('templates.samples.objects.archiveVolB', '日志归档卷-乙'),
            unit: '%',
            points: [
              [dayTsAt(0), 58.0],
              [dayTsAt(1), 59.6],
              [dayTsAt(2), 61.2],
              [dayTsAt(3), 62.5],
              [dayTsAt(4), 64.1],
              [dayTsAt(5), 65.8],
              [dayTsAt(6), 67.3],
            ],
          },
        ],
      };
    case 'capacity-forecast:services':
      return {
        kind: 'line',
        unit: '%',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 80, '%'),
        series: [
          {
            label: tr('templates.samples.objects.reportComputeSvc', '报表计算服务'),
            unit: '%',
            points: [
              [dayTsAt(0), 61.4],
              [dayTsAt(1), 63.8],
              [dayTsAt(2), 66.2],
              [dayTsAt(3), 68.5],
              [dayTsAt(4), 70.9],
              [dayTsAt(5), 73.1],
              [dayTsAt(6), 75.4],
            ],
          },
          {
            label: tr('templates.samples.objects.streamAggSvc', '流式聚合服务'),
            unit: '%',
            points: [
              [dayTsAt(0), 48.2],
              [dayTsAt(1), 49.5],
              [dayTsAt(2), 51.0],
              [dayTsAt(3), 52.8],
              [dayTsAt(4), 54.3],
              [dayTsAt(5), 55.9],
              [dayTsAt(6), 57.6],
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
          { label: tr('templates.samples.objects.primaryVolA', '主库存储卷-甲'), value: 88.1, unit: '%', semantic: 'error' },
          { label: tr('templates.samples.objects.reportComputeSvc', '报表计算服务'), value: 79.4, unit: '%', semantic: 'warn' },
          { label: tr('templates.samples.objects.archiveVolB', '日志归档卷-乙'), value: 67.3, unit: '%' },
          { label: tr('templates.samples.objects.streamAggSvc', '流式聚合服务'), value: 54.8, unit: '%' },
        ],
      };
    case 'capacity-forecast:forecast':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: '%',
        categories: [
          { label: tr('templates.samples.objects.primaryVolA', '主库存储卷-甲'), value: 97.6, unit: '%', semantic: 'error' },
          { label: tr('templates.samples.objects.reportComputeSvc', '报表计算服务'), value: 89.2, unit: '%', semantic: 'warn' },
          { label: tr('templates.samples.objects.archiveVolB', '日志归档卷-乙'), value: 78.5, unit: '%' },
          { label: tr('templates.samples.objects.streamAggSvc', '流式聚合服务'), value: 62.1, unit: '%' },
        ],
      };
    case 'capacity-forecast:waterline':
      return {
        kind: 'gauge',
        unit: '%',
        field: makeField(tr('templates.samples.metrics.currentWaterline', '当前水位'), 88.1, '%'),
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 85, '%'),
      };
    case 'capacity-forecast:trend':
      return {
        kind: 'area',
        unit: '%',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 85, '%'),
        series: [
          {
            label: tr('templates.samples.objects.primaryVolA', '主库存储卷-甲'),
            unit: '%',
            points: [
              [dayTsAt(0), 71.5],
              [dayTsAt(2), 75.2],
              [dayTsAt(4), 79.4],
              [dayTsAt(6), 83.8],
              [dayTsAt(8), 88.1],
            ],
          },
        ],
      };

    /* ---------- 10. Security posture (findings & remediation) ---------- */
    case 'security-posture:severity':
      return {
        items: [
          makeField(tr('pages.slots.critical', '严重告警'), 2, 'count', {
            compare: makeCompare('previous', 4, -2, 'count', 'ok', 'down'),
          }),
          makeField(tr('pages.slots.high', '高危基线'), 7, 'count', {
            compare: makeCompare('previous', 12, -5, 'count', 'ok', 'down'),
          }),
          makeField(tr('pages.slots.fixed', '近 7 天已修复'), 19, 'count', {
            polarity: 'higher_better',
            compare: makeCompare('previous', 11, 8, 'count', 'ok', 'up'),
          }),
          makeField(tr('pages.slots.scanned', '已扫描主机'), 36, 'count', {
            polarity: 'higher_better',
            compare: makeCompare('previous', 36, 0, 'count', 'info', 'flat'),
          }),
        ],
      };
    case 'security-posture:progress':
      return {
        kind: 'donut',
        unit: 'count',
        slices: [
          { key: 'fixed', label: tr('table.values.fixed', '已修复'), value: 19 },
          { key: 'open', label: tr('table.values.open', '未处置'), value: 9 },
          { key: 'accepted', label: tr('table.values.accepted', '已接受'), value: 4 },
          { key: 'ignored', label: tr('table.values.ignored', '已忽略'), value: 2 },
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
          {
            host: tr('templates.samples.objects.edgeAccess03', '边缘接入机-03'),
            rule: 'SEC-SSH-001',
            severity: 'critical',
            status: 'open',
            title: tr('templates.samples.items.findingRootLogin', '服务配置允许高权限远程登录'),
          },
          {
            host: tr('templates.samples.objects.bastion01', '运维跳板机-01'),
            rule: 'SEC-PERM-004',
            severity: 'high',
            status: 'open',
            title: tr('templates.samples.items.findingPrivEsc', '存在未受限的提权规则'),
          },
          {
            host: tr('templates.samples.objects.dataAgg05', '数据汇聚机-05'),
            rule: 'SEC-FS-012',
            severity: 'high',
            status: 'fixed',
            title: tr('templates.samples.items.findingWritable', '服务单元目录存在全局可写权限'),
          },
        ],
      };

    /* ---------- 11. Monthly ops review ---------- */
    case 'monthly-ops-review:metrics':
      return {
        items: [
          makeField(tr('pages.briefSlots.monthIncidents', '事件数'), 42, 'count', {
            polarity: 'lower_better',
            compare: makeCompare('previous', 48, -6, 'count', 'ok', 'down'),
          }),
          makeField(tr('pages.briefSlots.monthDetect', '平均发现用时'), 6.4, 'min', {
            polarity: 'lower_better',
            compare: makeCompare('previous', 8.2, -1.8, 'min', 'ok', 'down'),
          }),
          makeField(tr('pages.briefSlots.monthRecover', '平均恢复用时'), 28.5, 'min', {
            polarity: 'lower_better',
            compare: makeCompare('previous', 34, -5.5, 'min', 'ok', 'down'),
          }),
          makeField(tr('pages.briefSlots.monthAdoption', 'AI 定位采纳率'), 82, '%', {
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
          { label: tr('templates.samples.objects.orderCore', '订单服务'), value: 11, unit: 'count' },
          { label: tr('templates.samples.objects.paySvc', '支付服务'), value: 9, unit: 'count' },
          { label: tr('templates.samples.objects.gwSvc', '网关服务'), value: 7, unit: 'count' },
          { label: tr('templates.samples.objects.userAuthSvc', '用户服务'), value: 6, unit: 'count' },
          { label: tr('templates.samples.objects.notifySvc', '通知服务'), value: 4, unit: 'count' },
        ],
      };
    case 'monthly-ops-review:rules':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: 'count',
        categories: [
          { label: tr('templates.samples.monthly.rule1', '接口 P99 延迟过高'), value: 12, unit: 'count' },
          { label: tr('templates.samples.monthly.rule2', '服务 5xx 错误率突增'), value: 9, unit: 'count' },
          { label: tr('templates.samples.monthly.rule3', '主机磁盘使用率超限'), value: 7, unit: 'count' },
          { label: tr('templates.samples.monthly.rule4', '容器内存逼近限额'), value: 5, unit: 'count' },
          { label: tr('templates.samples.monthly.rule5', '主库连接数过高'), value: 4, unit: 'count' },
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
            title: tr('templates.samples.monthly.major1Title', '订单创建接口 P99 延迟突增'),
            severity: 'P1',
            service: tr('templates.samples.objects.orderCore', '订单服务'),
            duration_minutes: 42,
            root_cause: tr('templates.samples.monthly.major1Cause', '下游连接池耗尽导致请求排队'),
            postmortem: 'confirmed',
          },
          {
            title: tr('templates.samples.monthly.major2Title', '支付回调 5xx 错误率超阈值'),
            severity: 'P2',
            service: tr('templates.samples.objects.paySvc', '支付服务'),
            duration_minutes: 28,
            root_cause: tr('templates.samples.monthly.major2Cause', '变更后超时配置过短触发重试风暴'),
            postmortem: 'confirmed',
          },
          {
            title: tr('templates.samples.monthly.major3Title', '网关上游健康检查间歇超时'),
            severity: 'P2',
            service: tr('templates.samples.objects.gwSvc', '网关服务'),
            duration_minutes: 19,
            root_cause: tr('templates.samples.monthly.major3Cause', '单节点满载未及时摘流'),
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
            text: tr('templates.samples.monthly.act1Text', '为下游访问链路补充连接池上限告警与熔断降级'),
            owner: tr('templates.samples.monthly.act1Owner', '值班研发'),
            status: 'done',
            incident: tr('templates.samples.monthly.major1Title', '订单创建接口 P99 延迟突增'),
          },
          {
            text: tr('templates.samples.monthly.act2Text', '发布前自动校验上游与下游超时层级配置'),
            owner: tr('templates.samples.monthly.act2Owner', '平台运维'),
            status: 'open',
            incident: tr('templates.samples.monthly.major2Title', '支付回调 5xx 错误率超阈值'),
          },
          {
            text: tr('templates.samples.monthly.act3Text', '在网关层增加慢节点自动摘除与半开探测'),
            owner: tr('templates.samples.monthly.act3Owner', '基础设施组'),
            status: 'open',
            incident: tr('templates.samples.monthly.major3Title', '网关上游健康检查间歇超时'),
          },
        ],
      };

    /* ---------- 12. Chart card templates (diverging curves, throughput ranking, heatmap) ---------- */
    case 'trend-comparison:trend':
    case 'trend-comparison:chart':
      // Two regional clusters diverging during a transient spike.
      return {
        kind: 'line',
        unit: 'ms',
        series: [
          {
            label: tr('templates.samples.objects.eastAz', '华东可用区'),
            unit: 'ms',
            points: [
              [tsAt(0), 32],
              [tsAt(4), 36],
              [tsAt(8), 41],
              [tsAt(12), 78],
              [tsAt(16), 96],
              [tsAt(20), 84],
              [tsAt(24), 62],
            ],
          },
          {
            label: tr('templates.samples.objects.southAz', '华南可用区'),
            unit: 'ms',
            points: [
              [tsAt(0), 29],
              [tsAt(4), 31],
              [tsAt(8), 33],
              [tsAt(12), 35],
              [tsAt(16), 38],
              [tsAt(20), 36],
              [tsAt(24), 34],
            ],
          },
        ],
      };
    case 'top-n-ranking:ranking':
    case 'top-n-ranking:chart':
      // Distinct unit (MiB/s) and distinct node names.
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: 'MiB/s',
        categories: [
          { label: tr('templates.samples.objects.cdnNode', '内容分发节点'), value: 486, unit: 'MiB/s', semantic: 'error' },
          { label: tr('templates.samples.objects.mediaNode', '媒体处理节点'), value: 342, unit: 'MiB/s', semantic: 'warn' },
          { label: tr('templates.samples.objects.syncNode', '数据同步节点'), value: 218, unit: 'MiB/s' },
          { label: tr('templates.samples.objects.searchNode', '搜索索引节点'), value: 129, unit: 'MiB/s' },
          { label: tr('templates.samples.objects.backupXferNode', '备份传输节点'), value: 74, unit: 'MiB/s' },
        ],
      };
    case 'distribution-heatmap:heatmap':
    case 'distribution-heatmap:chart':
      return {
        kind: 'heatmap',
        unit: 'count',
        points: [
          { x: tsAt(0), y: '20ms', value: 84 },
          { x: tsAt(0), y: '80ms', value: 31 },
          { x: tsAt(0), y: '250ms', value: 7 },
          { x: tsAt(0), y: '800ms', value: 1 },
          { x: tsAt(5), y: '20ms', value: 46 },
          { x: tsAt(5), y: '80ms', value: 58 },
          { x: tsAt(5), y: '250ms', value: 39 },
          { x: tsAt(5), y: '800ms', value: 14 },
          { x: tsAt(10), y: '20ms', value: 19 },
          { x: tsAt(10), y: '80ms', value: 44 },
          { x: tsAt(10), y: '250ms', value: 68 },
          { x: tsAt(10), y: '800ms', value: 33 },
          { x: tsAt(15), y: '20ms', value: 54 },
          { x: tsAt(15), y: '80ms', value: 49 },
          { x: tsAt(15), y: '250ms', value: 22 },
          { x: tsAt(15), y: '800ms', value: 5 },
        ],
      };

    /* ---------- 13. Hidden templates (kept coherent if previewed directly) ---------- */
    case 'k8s-cluster-audit:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.cpuAlloc', 'CPU 分配率'), 68.5, '%', {
            compare: makeCompare('threshold', 80, -11.5, '%', 'ok', 'down', 'pp'),
          }),
          makeField(tr('templates.samples.metrics.memAlloc', '内存分配率'), 74.2, '%', {
            compare: makeCompare('threshold', 85, -10.8, '%', 'ok', 'down', 'pp'),
          }),
          makeField(tr('templates.samples.metrics.restarts', '重启次数'), 2, 'count', {
            compare: makeCompare('previous', 5, -3, 'count', 'ok', 'down'),
          }),
        ],
      };
    case 'k8s-cluster-audit:nodes':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: '%',
        categories: [
          { label: tr('templates.samples.objects.clusterNode01', '计算节点-01'), value: 78.4, unit: '%' },
          { label: tr('templates.samples.objects.clusterNode02', '计算节点-02'), value: 64.1, unit: '%' },
          { label: tr('templates.samples.objects.clusterNode03', '计算节点-03'), value: 52.7, unit: '%' },
        ],
      };
    case 'k8s-cluster-audit:workloads':
      return {
        columns: [{ key: 'name' }, { key: 'ready' }, { key: 'restarts' }],
        rows: [
          { name: tr('templates.samples.objects.workerGroupA', '计算工作组-A'), ready: '6/6', restarts: 0 },
          { name: tr('templates.samples.objects.workerGroupB', '异步消费组-B'), ready: '3/4', restarts: 2 },
        ],
      };
    case 'k8s-cluster-audit:events':
      return {
        columns: [{ key: 'at' }, { key: 'object' }, { key: 'title' }],
        rows: [
          { at: '10:12', object: tr('templates.samples.objects.workerGroupB', '异步消费组-B'), title: tr('templates.samples.items.clusterWarnEvent', '调度等待可用内存资源') },
        ],
      };
    case 'middleware-health:instance':
      return {
        pairs: [
          { key: tr('pages.slots.instance', '实例'), text: tr('templates.samples.objects.coreStorePool', '核心存储实例-01') },
          { key: tr('table.columns.status', '状态'), text: tr('table.values.healthy', '健康') },
        ],
      };
    case 'middleware-health:metrics':
      return {
        items: [
          makeField(tr('pages.slots.connections', '连接数'), 64.2, '%', {
            compare: makeCompare('threshold', 80, -15.8, '%', 'ok', 'down', 'pp'),
          }),
          makeField(tr('pages.slots.throughput', '吞吐量'), 3420, 'rps', {
            polarity: 'higher_better',
            compare: makeCompare('baseline', 3100, 320, 'rps', 'ok', 'up'),
          }),
          makeField(tr('pages.slots.latency', '延迟'), 4.6, 'ms', {
            compare: makeCompare('threshold', 10, -5.4, 'ms', 'ok', 'down'),
          }),
        ],
      };
    case 'middleware-health:connections':
      return {
        kind: 'gauge',
        unit: '%',
        field: makeField(tr('pages.slots.connections', '连接数'), 64.2, '%'),
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 80, '%'),
      };
    case 'middleware-health:series':
      return {
        kind: 'line',
        unit: 'ms',
        series: [
          {
            label: tr('templates.samples.objects.coreStorePool', '核心存储实例-01'),
            unit: 'ms',
            points: [
              [tsAt(0), 4.1],
              [tsAt(5), 4.4],
              [tsAt(10), 4.9],
              [tsAt(15), 4.5],
              [tsAt(20), 4.6],
            ],
          },
        ],
      };
    case 'cert-and-dep-expiry:counts':
      return {
        items: [
          makeField(tr('templates.samples.metrics.expiring14d', '14 日内到期'), 1, 'count', {
            compare: makeCompare('target', 0, 1, 'count', 'bad', 'up'),
          }),
          makeField(tr('templates.samples.metrics.expiring30d', '30 日内到期'), 3, 'count', {
            compare: makeCompare('previous', 2, 1, 'count', 'bad', 'up'),
          }),
        ],
      };
    case 'cert-and-dep-expiry:expiry':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: 'd',
        categories: [
          { label: tr('templates.samples.objects.authGatewayEndpoint', '认证网关入口'), value: 9, unit: 'd', semantic: 'error' },
          { label: tr('templates.samples.objects.extCallbackEndpoint', '外部回调端点'), value: 21, unit: 'd', semantic: 'warn' },
          { label: tr('templates.samples.objects.portalEndpoint', '控制台入口'), value: 58, unit: 'd' },
        ],
      };
    case 'cert-and-dep-expiry:dependencies':
      return {
        columns: [{ key: 'object' }, { key: 'days_remaining' }, { key: 'status' }],
        rows: [
          { object: tr('templates.samples.objects.authGatewayEndpoint', '认证网关入口'), days_remaining: 9, status: 'warn' },
          { object: tr('templates.samples.objects.extCallbackEndpoint', '外部回调端点'), days_remaining: 21, status: 'ok' },
        ],
      };
  }

  /* ---------- Generic fallback per block type ---------- */
  switch (blk.type) {
    case 'callout': {
      const title = blk.title_key ? tr(blk.title_key, blk.title || '') : (blk.title || tr('blocks.defaultTitle.callout', '结论'));
      return {
        tone: 'warn',
        points: [tr(`templates.summaries.${canonicalKey}`, title)],
      };
    }
    case 'text':
      return { body: tr(`templates.summaries.${canonicalKey}`, tr('blocks.defaultTitle.text', '补充说明')) };
    case 'stats':
      return {
        items: [
          makeField(tr('templates.samples.metrics.totalChecks', '检查总数'), 128, 'count', {
            polarity: 'higher_better',
            compare: makeCompare('previous', 120, 8, 'count', 'ok'),
          }),
          makeField(tr('templates.samples.metrics.warnCount', '告警项数'), 2, 'count', {
            compare: makeCompare('target', 0, 2, 'count', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.healthScore', '健康评分'), 96, '%', {
            polarity: 'higher_better',
            compare: makeCompare('target', 95, 1, '%', 'ok', 'up', 'pp'),
          }),
        ],
      };
    case 'sparkline':
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 300, 'ms'),
        series: [
          {
            label: tr('templates.samples.objects.coreService', '核心服务'),
            unit: 'ms',
            points: [
              [tsAt(0), 115],
              [tsAt(5), 142],
              [tsAt(10), 268],
              [tsAt(15), 210],
              [tsAt(20), 148],
            ],
          },
        ],
      };
    case 'chart': {
      const kind = blk.kind ?? 'line';
      if (kind === 'pie' || kind === 'donut') {
        return {
          kind,
          unit: 'count',
          slices: [
            { key: 'passed', label: tr('checklist.pass', '通过'), value: 38 },
            { key: 'warn', label: tr('evidence.state.warn', '告警'), value: 4 },
            { key: 'failed', label: tr('checklist.fail', '未通过'), value: 1 },
          ],
        };
      }
      if (kind === 'bar' || kind === 'stacked_bar') {
        return {
          kind,
          unit: '%',
          categories: [
            { label: tr('templates.samples.objects.eastStorage01', '华东存储节点-01'), value: 82.4, unit: '%', semantic: 'warn' },
            { label: tr('templates.samples.objects.northCompute04', '华北计算节点-04'), value: 64.1, unit: '%' },
            { label: tr('templates.samples.objects.appNode08', '应用节点-08'), value: 41.8, unit: '%' },
          ],
        };
      }
      if (kind === 'gauge' || kind === 'progress') {
        return {
          kind,
          unit: '%',
          field: makeField(tr('templates.samples.metrics.currentWaterline', '当前水位'), 74.5, '%'),
          threshold: makeField(tr('kpiCompare.threshold', '阈值'), 85, '%'),
        };
      }
      if (kind === 'area') {
        return {
          kind: 'area',
          unit: '%',
          threshold: makeField(tr('kpiCompare.threshold', '阈值'), 80, '%'),
          series: [
            {
              label: tr('templates.samples.metrics.cpuUsage', 'CPU 使用率'),
              unit: '%',
              points: [
                [tsAt(0), 32],
                [tsAt(5), 44],
                [tsAt(10), 68],
                [tsAt(15), 56],
                [tsAt(20), 42],
              ],
            },
          ],
        };
      }
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 300, 'ms'),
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
          { label: tr('templates.samples.objects.gwSvc', '网关服务'), value: 84, unit: '%' },
          { label: tr('templates.samples.objects.orderCore', '订单服务'), value: 62, unit: '%' },
          { label: tr('templates.samples.objects.ledgerDb', '账务主库'), value: 41, unit: '%' },
        ],
      };
    case 'timeline':
      return {
        events: [
          { at: tsAt(0), label: tr('templates.samples.items.timelineAlert', 'P99 延迟超出阈值'), kind: 'alert' },
          { at: tsAt(6), label: tr('templates.samples.items.timelineShift', '流量切换至备用池'), kind: 'change' },
          { at: tsAt(12), label: tr('templates.samples.items.timelineRecover', '指标回落至正常区间'), kind: 'normal' },
        ],
      };
    case 'topology':
      return {
        nodes: [
          { id: 'gw', name: tr('templates.samples.objects.gwSvc', '网关服务'), status: 'ok' },
          { id: 'ord', name: tr('templates.samples.objects.orderCore', '订单服务'), status: 'warn' },
          { id: 'ds', name: tr('templates.samples.objects.ledgerDb', '账务主库'), status: 'bad' },
        ],
        edges: [
          { from: 'gw', to: 'ord' },
          { from: 'ord', to: 'ds' },
        ],
      };
    case 'table':
      return {
        columns: [
          { key: 'object', label: tr('table.columns.object', '对象') },
          { key: 'value', label: tr('templates.samples.metrics.errorRate', '错误率') },
          { key: 'status', label: tr('table.columns.status', '状态') },
        ],
        rows: [
          { object: tr('templates.samples.objects.orderCore', '订单服务'), value: 0.048, status: tr('evidence.state.abnormal', '异常') },
          { object: tr('templates.samples.objects.gwSvc', '网关服务'), value: 0.003, status: tr('evidence.state.normal', '正常') },
        ],
      };
    case 'kv':
      return {
        pairs: [
          { key: tr('templates.samples.objects.orderCore', '订单服务'), text: 'v2.4.1' },
          {
            key: tr('templates.samples.metrics.errorRate', '错误率'),
            field: makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.048, 'ratio'),
          },
        ],
      };
    case 'evidence':
      return {
        rows: [
          { ref: 'e1', tool: 'query_promql', state: 'ok', summary: 'P99 = 890 ms (> 500 ms)' },
          { ref: 'e2', tool: 'query_logql', state: 'abnormal', summary: tr('templates.samples.items.evidTimeoutCount', '连接超时 184 次') },
        ],
      };
    case 'checklist':
      return {
        items: [
          { text: tr('templates.samples.items.checkPrimary', '主库连接可用性正常'), result: 'pass' },
          { text: tr('templates.samples.items.checkLag', '主从复制延迟低于 50 ms'), result: 'pass' },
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
            label: tr('templates.samples.metrics.errorRate', '错误率'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.042, 'ratio'),
            after: makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.008, 'ratio'),
            delta: -0.034,
            tone: 'ok',
            state: 'ok',
          },
          {
            label: tr('templates.samples.metrics.p99Latency', 'P99 延迟'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 1240, 'ms'),
            after: makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 185, 'ms'),
            delta: -1055,
            tone: 'ok',
            state: 'ok',
          },
        ],
      };
    case 'action_list':
      return {
        items: [
          { title: tr('templates.samples.items.actionInspect', '检查连接池占用与活跃会话'), kind: 'read_only' },
        ],
      };
    case 'waterfall':
      return {
        duration_ms: 890,
        rows: [
          { service: tr('templates.samples.objects.gwSvc', '网关服务'), operation: 'HTTP POST', offset_ms: 0, duration_ms: 890, status: 'ok' },
          { service: tr('templates.samples.objects.orderCore', '订单服务'), operation: 'writeOrder', offset_ms: 12, duration_ms: 842, status: 'error' },
          { service: tr('templates.samples.objects.ledgerDb', '账务主库'), operation: 'INSERT', offset_ms: 24, duration_ms: 785, status: 'error' },
        ],
      };
    case 'log_excerpt':
      return {
        lines: [
          { index: 1, at: tsAt(10), level: 'ERROR', line: tr('templates.samples.items.logTimeout', '连接后端节点超时（5432）') },
          { index: 2, at: tsAt(11), level: 'WARN', line: tr('templates.samples.items.logRetry', '退避重试 200 ms（第 2 次）') },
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
