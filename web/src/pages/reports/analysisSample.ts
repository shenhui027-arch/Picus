import {
  tsAt,
  futureYmd,
  formatClockInTz,
  buildLatencyHeatmapPoints,
  makeField,
  makeCompare,
  type SampleTranslator,
} from './templateSampleUtils';

export function analysisSample(sampleKey: string, tr: SampleTranslator, timezone: string): unknown {
  switch (sampleKey) {
    /* ---------- 1. Incident templates ---------- */
    case 'incident-postmortem:summary':
      return {
        tone: 'bad',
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
            label: tr('templates.samples.metrics.p99Peak', 'P99 峰值'),
            label_key: 'templates.samples.metrics.p99Peak',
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
        unit: sampleKey.endsWith('2') ? 'ratio' : 'ms',
        threshold: sampleKey.endsWith('2')
          ? makeField(tr('kpiCompare.threshold', '阈值'), 0.01, 'ratio')
          : makeField(tr('kpiCompare.threshold', '阈值'), 500, 'ms'),
        series: [
          {
            label: tr('templates.samples.objects.tradeGw', '交易网关'),
            unit: sampleKey.endsWith('2') ? 'ratio' : 'ms',
            points: sampleKey.endsWith('2')
              ? [
                  [tsAt(0), 0.002],
                  [tsAt(1), 0.008],
                  [tsAt(2), 0.024],
                  [tsAt(3), 0.048],
                  [tsAt(4), 0.068],
                  [tsAt(5), 0.061],
                  [tsAt(6), 0.052],
                  [tsAt(7), 0.043],
                  [tsAt(8), 0.031],
                  [tsAt(9), 0.018],
                  [tsAt(10), 0.011],
                  [tsAt(11), 0.007],
                  [tsAt(12), 0.005],
                  [tsAt(13), 0.004],
                  [tsAt(14), 0.003],
                ]
              : [
                  [tsAt(0), 140],
                  [tsAt(1), 420],
                  [tsAt(2), 1180],
                  [tsAt(3), 2460],
                  [tsAt(4), 3420],
                  [tsAt(5), 3120],
                  [tsAt(6), 2680],
                  [tsAt(7), 1940],
                  [tsAt(8), 1120],
                  [tsAt(9), 620],
                  [tsAt(10), 390],
                  [tsAt(11), 280],
                  [tsAt(12), 215],
                  [tsAt(13), 178],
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
        center: 'settle',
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
            coverage: 5,
            ranks: { strength: 1, trace: 1, order: 1, change: 1, log: 2 },
            bar: 0.91,
            status: 'adopted',
            onset: { start: new Date(tsAt(0)).toISOString(), metric: 'db_pool_wait' },
            first_failure: {
              service: tr('templates.samples.objects.settleCore', '结算核心'),
              operation: 'writeLedger',
              peer: tr('templates.samples.objects.ledgerDb', '账务主库'),
            },
            supports: [
              { signal: 'strength', text: tr('templates.samples.items.rcaSup1', '连接池活跃数 200/200，等待队列 68') },
              { signal: 'trace', text: tr('templates.samples.items.rcaSup2', '调用链账务写入阶段耗时占总耗时 91%') },
            ],
            reason: tr('templates.samples.items.reasonLockWait', '锁等待队列积压'),
          },
          {
            object: `${tr('templates.samples.objects.reconCache', '对账缓存')} · ${tr('templates.samples.items.clusterLabel', '集群')}`,
            kind: 'cache',
            coverage: 4,
            ranks: { strength: 3, trace: 3, order: 3, log: 3 },
            bar: 0.14,
            status: 'excluded',
            against: [
              { signal: 'strength', text: tr('templates.samples.items.rcaAgainst2', '命中率维持 99.1%，延迟与吞吐平稳') },
            ],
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
            due: futureYmd(7),
            status: 'open',
          },
          {
            text: tr('templates.samples.postmortem.actionDetect', '增加慢查询占比与连接池等待时长阈值告警'),
            type: 'detect',
            owner: tr('templates.samples.monthly.act2Owner', '平台运维'),
            due: futureYmd(21),
            status: 'open',
          },
          {
            text: tr('templates.samples.postmortem.actionDone', '梳理批处理作业与在线交易隔离规范'),
            type: '',
            owner: tr('templates.samples.monthly.act3Owner', '基础设施组'),
            due: futureYmd(-3),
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
          makeField(tr('templates.samples.metrics.incidentDuration', '事件时长'), 14, 'min'),
          makeField(tr('templates.samples.metrics.p99Peak', 'P99 峰值'), 3420, 'ms', {
            compare: makeCompare('threshold', 500, 2920, 'ms', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.068, 'ratio', {
            compare: makeCompare('threshold', 0.01, 5.8, 'ratio', 'bad', 'up', 'pp'),
          }),
          makeField(tr('templates.samples.metrics.affectedServices', '受影响服务'), 3, undefined),
        ],
      };
    case 'rca-investigation:candidates':
      return {
        items: [
          {
            object: `${tr('templates.samples.objects.ledgerDb', '账务主库')} · ${tr('templates.samples.items.connPool', '连接池')}`,
            kind: 'datastore',
            coverage: 5,
            ranks: { strength: 1, trace: 1, order: 1, change: 1, log: 2 },
            bar: 0.91,
            status: 'adopted',
            onset: { start: new Date(tsAt(0)).toISOString(), metric: 'db_pool_wait' },
            first_failure: {
              service: tr('templates.samples.objects.settleCore', '结算核心'),
              operation: 'writeLedger',
              peer: tr('templates.samples.objects.ledgerDb', '账务主库'),
            },
            supports: [
              { signal: 'strength', text: tr('templates.samples.items.rcaSup1', '连接池活跃数 200/200，等待队列 68') },
              { signal: 'trace', text: tr('templates.samples.items.rcaSup2', '调用链账务写入阶段耗时占总耗时 91%') },
            ],
            reason: tr('templates.samples.items.reasonLockWait', '锁等待队列积压'),
          },
          {
            object: `${tr('templates.samples.objects.settleCore', '结算核心')} · ${tr('templates.samples.items.workerThread', '工作线程')}`,
            kind: 'service',
            coverage: 5,
            ranks: { strength: 2, trace: 2, order: 2, change: 2, log: 1 },
            bar: 0.47,
            status: 'undecided',
            onset: { start: new Date(tsAt(2)).toISOString(), metric: 'rpc_timeout_ratio' },
            supports: [
              { signal: 'log', text: tr('templates.samples.items.rcaSup3', '上游重试超时日志集中出现') },
            ],
            against: [
              { signal: 'order', text: tr('templates.samples.items.rcaAgainst1', '异常起点晚于账务主库慢查 2 分钟') },
            ],
            reason: tr('templates.samples.items.reasonRetryStorm', '上游重试放大'),
          },
          {
            object: `${tr('templates.samples.objects.reconCache', '对账缓存')} · ${tr('templates.samples.items.clusterLabel', '集群')}`,
            kind: 'cache',
            coverage: 4,
            ranks: { strength: 3, trace: 3, order: 3, log: 3 },
            bar: 0.14,
            status: 'excluded',
            against: [
              { signal: 'strength', text: tr('templates.samples.items.rcaAgainst2', '命中率维持 99.1%，延迟与吞吐平稳') },
            ],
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
        center: 'settle',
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
    case 'service-health:conclusion':
      return {
        tone: 'bad',
        points: [
          tr('templates.samples.items.svcConclusion', '下单服务错误率升至 5.6%，P99 890 ms；超时集中在库存服务的扣减接口。'),
        ],
      };
    case 'service-health:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.requestRate', '请求速率'), 1920, 'rps', {
            polarity: 'higher_better',
            compare: makeCompare('baseline', 1480, 440, 'rps', 'ok'),
          }),
          makeField(tr('templates.samples.metrics.errorRate', '错误率'), 0.056, 'ratio', {
            compare: makeCompare('threshold', 0.02, 3.6, 'ratio', 'bad', 'up', 'pp'),
          }),
          // Latency quantiles live in their own block; this one keeps the request and error side.
          makeField(tr('templates.samples.metrics.errorCount', '错误请求数'), 364, 'count', {
            polarity: 'lower_better',
            compare: makeCompare('baseline', 40, 324, 'count', 'bad', 'up'),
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
              [tsAt(2), 0.002],
              [tsAt(4), 0.003],
              [tsAt(6), 0.008],
              [tsAt(8), 0.018],
              [tsAt(10), 0.039],
              [tsAt(12), 0.056],
              [tsAt(14), 0.049],
              [tsAt(16), 0.041],
              [tsAt(18), 0.026],
              [tsAt(20), 0.014],
              [tsAt(22), 0.007],
              [tsAt(24), 0.004],
            ],
          },
          {
            label: `${tr('templates.samples.objects.orderCore', '下单服务')} (ms)`,
            unit: 'ms',
            axis: 1,
            points: [
              [tsAt(0), 95],
              [tsAt(2), 104],
              [tsAt(4), 118],
              [tsAt(6), 210],
              [tsAt(8), 360],
              [tsAt(10), 640],
              [tsAt(12), 890],
              [tsAt(14), 760],
              [tsAt(16), 620],
              [tsAt(18), 410],
              [tsAt(20), 240],
              [tsAt(22), 165],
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
              [tsAt(2), 0.002],
              [tsAt(4), 0.003],
              [tsAt(6), 0.008],
              [tsAt(8), 0.018],
              [tsAt(10), 0.039],
              [tsAt(12), 0.056],
              [tsAt(14), 0.049],
              [tsAt(16), 0.041],
              [tsAt(18), 0.026],
              [tsAt(20), 0.014],
              [tsAt(22), 0.007],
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
              [tsAt(2), 885],
              [tsAt(4), 910],
              [tsAt(6), 1140],
              [tsAt(8), 1480],
              [tsAt(10), 1740],
              [tsAt(12), 1920],
              [tsAt(14), 1810],
              [tsAt(16), 1650],
              [tsAt(18), 1460],
              [tsAt(20), 1310],
              [tsAt(22), 1230],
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
        center: 'order',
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
          { span_id: 'sp-1', service: tr('templates.samples.objects.routeEntry', '路由入口'), operation: 'POST /orders/submit', offset_ms: 0, duration_ms: 890, status: 'ok' },
          { span_id: 'sp-2', parent_id: 'sp-1', service: tr('templates.samples.objects.orderCore', '下单服务'), operation: 'createOrder', offset_ms: 14, duration_ms: 842, status: 'error' },
          { span_id: 'sp-3', parent_id: 'sp-2', service: tr('templates.samples.objects.stockSvc', '库存服务'), operation: 'reserveStock', offset_ms: 32, duration_ms: 785, status: 'error' },
        ],
      };
    case 'service-health:distribution':
      return {
        kind: 'heatmap',
        unit: 'count',
        time_x: true,
        points: buildLatencyHeatmapPoints('service'),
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
    case 'pod-oom-restart:conclusion':
      return {
        tone: 'bad',
        points: [
          tr(
            'templates.samples.items.oomConclusion',
            '转码工作负载在 30 分钟内触发 3 次 OOM 重启（退出码 137），内存峰值 1022 MiB，当前已回升至 948 MiB 逼近 1024 MiB 限额。',
          ),
        ],
      };
    case 'pod-oom-restart:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.memoryPeak', '内存峰值'), 1022, 'MiB', {
            compare: makeCompare('baseline', 680, 342, 'MiB', 'bad', 'up'),
          }),
          makeField(tr('templates.samples.metrics.restarts', '重启次数'), 3, 'count', {
            compare: makeCompare('threshold', 0, 3, 'count', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.oomKills', 'OOM 次数'), 3, 'count', {
            compare: makeCompare('previous', 0, 3, 'count', 'bad'),
          }),
        ],
      };
    case 'pod-oom-restart:memory':
      // Sawtooth climb-to-limit & sudden drop on each of the 3 OOM kill restarts.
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
              [tsAt(2), 620],
              [tsAt(4), 845],
              [tsAt(6), 1018],
              [tsAt(7), 290],
              [tsAt(9), 560],
              [tsAt(11), 810],
              [tsAt(13), 1020],
              [tsAt(14), 305],
              [tsAt(16), 540],
              [tsAt(18), 830],
              [tsAt(20), 1022],
              [tsAt(21), 310],
              [tsAt(24), 590],
              [tsAt(27), 785],
              [tsAt(30), 948],
            ],
          },
        ],
      };
    case 'pod-oom-restart:timeline':
      return {
        events: [
          { at: tsAt(6), label: tr('templates.samples.items.oomEvent1', '内存超限触发重启（退出码 137）'), kind: 'restart' },
          { at: tsAt(13), label: tr('templates.samples.items.oomEvent2', '二次 OOM 被内核终止（退出码 137）'), kind: 'restart' },
          { at: tsAt(20), label: tr('templates.samples.items.oomEvent3rd', '三次 OOM 触发重启（退出码 137）'), kind: 'restart' },
          { at: tsAt(30), label: tr('templates.samples.items.oomEvent3', '当前常驻内存升至 948 MiB，逼近限额'), kind: 'alert' },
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
    case 'log-surge-analysis:conclusion':
      return {
        tone: 'bad',
        points: [
          tr('templates.samples.items.logConclusion', '错误日志升至 610 条/分，是基线的 18 倍；最多的是规则引擎字典加载空指针异常。'),
        ],
      };
    case 'log-surge-analysis:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.errorLogRate', '错误日志速率'), 610, '/min', {
            compare: makeCompare('baseline', 34, 576, '/min', 'bad'),
          }),
          makeField(tr('templates.samples.metrics.errorShare', '异常日志占比'), 0.314, 'ratio', {
            compare: makeCompare('threshold', 0.05, 26.4, 'ratio', 'bad', 'up', 'pp'),
          }),
          makeField(tr('templates.samples.metrics.newPatterns', '新增异常模式'), 5, 'count', {
            compare: makeCompare('previous', 0, 5, 'count', 'bad'),
          }),
        ],
      };
    case 'log-surge-analysis:levels': {
      // 5-minute buckets aligned with changes timeline; peak ERROR 3050 / 5min = 610 /min vs baseline ~34 /min.
      const buckets: readonly [number, number, number, number][] = [
        [tsAt(0), 2880, 175, 165],
        [tsAt(5), 2960, 190, 175],
        [tsAt(10), 2910, 185, 170],
        [tsAt(15), 3100, 620, 2100],
        [tsAt(20), 3050, 760, 3050],
        [tsAt(25), 2980, 640, 2700],
        [tsAt(30), 2920, 320, 1150],
        [tsAt(35), 2860, 190, 340],
      ];
      return {
        kind: 'stacked_bar',
        orientation: 'vertical',
        unit: 'count',
        categories: buckets.flatMap(([ts, info, warn, err]) => {
          const label = formatClockInTz(ts, timezone);
          return [
            { label, at: ts, series: 'INFO', value: info, unit: 'count' },
            { label, at: ts, series: 'WARN', value: warn, unit: 'count', semantic: 'warn' as const },
            { label, at: ts, series: 'ERROR', value: err, unit: 'count', semantic: 'error' as const },
          ];
        }),
      };
    }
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
            change: -0.857,
            tone: 'ok',
            state: 'ok',
          },
          {
            label: tr('templates.samples.metrics.p99Latency', 'P99 延迟'),
            direction: 'lower_better',
            before: makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 352, 'ms'),
            after: makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 152, 'ms'),
            delta: -200,
            change: -0.568,
            tone: 'ok',
            state: 'ok',
          },
          {
            label: tr('templates.samples.metrics.requestRate', '请求速率'),
            direction: 'higher_better',
            before: makeField(tr('templates.samples.metrics.requestRate', '请求速率'), 2140, 'rps'),
            after: makeField(tr('templates.samples.metrics.requestRate', '请求速率'), 2290, 'rps'),
            delta: 150,
            change: 0.07,
            tone: 'ok',
            state: 'ok',
          },
        ],
      };
    case 'post-release-verify:error_rate':
      // Step-down transition after deployment ending at 0.35% (0.0035).
      return {
        kind: 'line',
        unit: 'ratio',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 0.01, 'ratio'),
        highlight: { start: tsAt(10), text: tr('templates.samples.items.releaseSwitch', '发布切换') },
        series: [
          {
            label: `${tr('templates.samples.objects.searchSvc', '检索推荐服务')} · ${tr('templates.samples.metrics.errorRate', '错误率')}`,
            unit: 'ratio',
            points: [
              [tsAt(0), 0.0245],
              [tsAt(2), 0.0252],
              [tsAt(4), 0.0238],
              [tsAt(6), 0.0255],
              [tsAt(8), 0.0242],
              [tsAt(10), 0.014],
              [tsAt(12), 0.0052],
              [tsAt(14), 0.0044],
              [tsAt(16), 0.0039],
              [tsAt(18), 0.0036],
              [tsAt(20), 0.0035],
              [tsAt(22), 0.0035],
            ],
          },
        ],
      };
    case 'post-release-verify:p99':
      // Step-down latency drop after release ending at 152 ms.
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 250, 'ms'),
        highlight: { start: tsAt(10), text: tr('templates.samples.items.releaseSwitch', '发布切换') },
        series: [
          {
            label: `${tr('templates.samples.objects.searchSvc', '检索推荐服务')} · P99`,
            unit: 'ms',
            points: [
              [tsAt(0), 344],
              [tsAt(2), 355],
              [tsAt(4), 348],
              [tsAt(6), 362],
              [tsAt(8), 351],
              [tsAt(10), 236],
              [tsAt(12), 168],
              [tsAt(14), 159],
              [tsAt(16), 154],
              [tsAt(18), 149],
              [tsAt(20), 151],
              [tsAt(22), 152],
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
      // Smooth traffic-driven P95 wave: peak 312 ms, latest 238 ms matching KPI card.
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 350, 'ms'),
        series: [
          {
            label: `${tr('templates.samples.objects.pushSvc', '消息推送服务')} · P95`,
            unit: 'ms',
            points: [
              [tsAt(0), 142],
              [tsAt(2), 156],
              [tsAt(4), 178],
              [tsAt(6), 214],
              [tsAt(8), 262],
              [tsAt(10), 296],
              [tsAt(12), 312],
              [tsAt(14), 304],
              [tsAt(16), 289],
              [tsAt(18), 271],
              [tsAt(20), 258],
              [tsAt(22), 246],
              [tsAt(24), 238],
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
  }
}
