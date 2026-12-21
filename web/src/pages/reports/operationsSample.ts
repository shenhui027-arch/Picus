import type { TemplateBlock } from './types';
import {
  tsAt,
  halfDayTsAt,
  buildLatencyHeatmapPoints,
  makeField,
  makeCompare,
  buildMonthlyTrendCategories,
  type SampleTranslator,
} from './templateSampleUtils';

export function operationsSample(sampleKey: string, tr: SampleTranslator, blk: TemplateBlock): unknown {
  switch (sampleKey) {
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
        orientation: 'vertical',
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
        scale: 'percent_fixed',
        unit: '%',
        thresholds: [
          { value: 80, unit: '%', tone: 'warn' },
          { value: 90, unit: '%', tone: 'bad' },
        ],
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
        coverage: {
          passed: 54,
          judged: 60,
          unknown: 1,
          covered_devices: 29,
          devices: 29,
        },
        deductions: [
          { key: 'fail', count: 2 },
          { key: 'warn', count: 4 },
        ],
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
              [halfDayTsAt(0), 74.2],
              [halfDayTsAt(1), 75.4],
              [halfDayTsAt(2), 76.5],
              [halfDayTsAt(3), 77.7],
              [halfDayTsAt(4), 78.9],
              [halfDayTsAt(5), 80.0],
              [halfDayTsAt(6), 81.1],
              [halfDayTsAt(7), 82.3],
              [halfDayTsAt(8), 83.4],
              [halfDayTsAt(9), 84.6],
              [halfDayTsAt(10), 85.8],
              [halfDayTsAt(11), 87.0],
              [halfDayTsAt(12), 88.1],
            ],
          },
          {
            label: tr('templates.samples.objects.archiveVolB', '日志归档卷-乙'),
            unit: '%',
            points: [
              [halfDayTsAt(0), 58.0],
              [halfDayTsAt(1), 58.8],
              [halfDayTsAt(2), 59.6],
              [halfDayTsAt(3), 60.4],
              [halfDayTsAt(4), 61.2],
              [halfDayTsAt(5), 61.9],
              [halfDayTsAt(6), 62.5],
              [halfDayTsAt(7), 63.3],
              [halfDayTsAt(8), 64.1],
              [halfDayTsAt(9), 65.0],
              [halfDayTsAt(10), 65.8],
              [halfDayTsAt(11), 66.6],
              [halfDayTsAt(12), 67.3],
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
              [halfDayTsAt(0), 61.4],
              [halfDayTsAt(1), 62.9],
              [halfDayTsAt(2), 64.5],
              [halfDayTsAt(3), 66.0],
              [halfDayTsAt(4), 67.6],
              [halfDayTsAt(5), 69.1],
              [halfDayTsAt(6), 70.6],
              [halfDayTsAt(7), 72.1],
              [halfDayTsAt(8), 73.6],
              [halfDayTsAt(9), 75.1],
              [halfDayTsAt(10), 76.5],
              [halfDayTsAt(11), 78.0],
              [halfDayTsAt(12), 79.4],
            ],
          },
          {
            label: tr('templates.samples.objects.streamAggSvc', '流式聚合服务'),
            unit: '%',
            points: [
              [halfDayTsAt(0), 48.2],
              [halfDayTsAt(1), 48.8],
              [halfDayTsAt(2), 49.4],
              [halfDayTsAt(3), 50.0],
              [halfDayTsAt(4), 50.5],
              [halfDayTsAt(5), 51.1],
              [halfDayTsAt(6), 51.6],
              [halfDayTsAt(7), 52.2],
              [halfDayTsAt(8), 52.7],
              [halfDayTsAt(9), 53.3],
              [halfDayTsAt(10), 53.8],
              [halfDayTsAt(11), 54.3],
              [halfDayTsAt(12), 54.8],
            ],
          },
        ],
      };
    case 'capacity-forecast:top':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        scale: 'percent_fixed',
        unit: '%',
        thresholds: [
          { value: 80, unit: '%', tone: 'warn' },
          { value: 90, unit: '%', tone: 'bad' },
        ],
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
        scale: 'percent_fixed',
        unit: '%',
        thresholds: [
          { value: 80, unit: '%', tone: 'warn' },
          { value: 90, unit: '%', tone: 'bad' },
        ],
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
              [halfDayTsAt(0), 74.2],
              [halfDayTsAt(1), 75.4],
              [halfDayTsAt(2), 76.5],
              [halfDayTsAt(3), 77.7],
              [halfDayTsAt(4), 78.9],
              [halfDayTsAt(5), 80.0],
              [halfDayTsAt(6), 81.1],
              [halfDayTsAt(7), 82.3],
              [halfDayTsAt(8), 83.4],
              [halfDayTsAt(9), 84.6],
              [halfDayTsAt(10), 85.8],
              [halfDayTsAt(11), 87.0],
              [halfDayTsAt(12), 88.1],
            ],
          },
        ],
      };

    /* ---------- 10. Security posture (findings & remediation) ---------- */
    case 'security-posture:severity':
      return {
        items: [
          makeField(tr('templates.samples.metrics.openCritical', '未处置严重'), 2, 'count', {
            compare: makeCompare('previous', 4, -2, 'count', 'ok', 'down'),
          }),
          makeField(tr('templates.samples.metrics.openHigh', '未处置高危'), 7, 'count', {
            compare: makeCompare('previous', 12, -5, 'count', 'ok', 'down'),
          }),
          makeField(tr('templates.samples.metrics.fixedThisWeek', '本周已修复'), 19, 'count', {
            polarity: 'higher_better',
            compare: makeCompare('previous', 11, 8, 'count', 'ok', 'up'),
          }),
          makeField(tr('templates.samples.metrics.scannedHosts', '已扫描主机'), 36, 'count', {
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
    case 'monthly-ops-review:compression':
      return {
        pairs: [
          {
            label_key: 'diff.currentIssue',
            field: makeField(tr('diff.currentIssue', '本期'), 92.4, '%', {
              polarity: 'higher_better',
              compare: makeCompare('previous', 88.1, 4.3, '%', 'ok', 'up', 'pp'),
            }),
          },
          {
            label_key: 'diff.previousIssue',
            field: makeField(tr('diff.previousIssue', '上一期'), 88.1, '%', {
              polarity: 'higher_better',
            }),
          },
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
    /* ---------- Slow trace & downstream bottleneck ---------- */
    case 'trace-bottleneck-diagnosis:conclusion':
      return {
        tone: 'bad',
        points: [
          tr('templates.samples.items.traceConclusion', '一次下单请求耗时 1.42 s，其中 1.18 s 停在库存服务等待行锁。'),
        ],
      };
    case 'trace-bottleneck-diagnosis:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.p99Latency', 'P99 延迟'), 1420, 'ms', {
            compare: makeCompare('baseline', 480, 940, 'ms', 'bad', 'up'),
          }),
          makeField(tr('templates.samples.metrics.p50Latency', 'P50 延迟'), 210, 'ms', {
            compare: makeCompare('baseline', 96, 114, 'ms', 'warn', 'up'),
          }),
        ],
      };
    case 'trace-bottleneck-diagnosis:trace':
      return {
        duration_ms: 1420,
        rows: [
          { span_id: 'sp-1', service: tr('templates.samples.objects.routeEntry', '路由入口'), operation: 'POST /orders/submit', offset_ms: 0, duration_ms: 1420, status: 'ok' },
          { span_id: 'sp-2', parent_id: 'sp-1', service: tr('templates.samples.objects.orderCore', '下单服务'), operation: 'createOrder', offset_ms: 12, duration_ms: 1396, status: 'error' },
          { span_id: 'sp-3', parent_id: 'sp-2', service: tr('templates.samples.objects.cacheSvc', '缓存'), operation: 'GET sku:detail', offset_ms: 18, duration_ms: 6, status: 'ok' },
          { span_id: 'sp-4', parent_id: 'sp-2', service: tr('templates.samples.objects.stockSvc', '库存服务'), operation: 'reserveStock', offset_ms: 30, duration_ms: 1182, status: 'error' },
          { span_id: 'sp-5', parent_id: 'sp-4', service: tr('templates.samples.objects.stockDb', '库存库'), operation: 'SELECT … FOR UPDATE', offset_ms: 41, duration_ms: 1158, status: 'error' },
          { span_id: 'sp-6', parent_id: 'sp-2', service: tr('templates.samples.objects.paySvc', '支付服务'), operation: 'prePay', offset_ms: 1220, duration_ms: 152, status: 'ok' },
        ],
      };
    case 'trace-bottleneck-diagnosis:topology':
      return {
        center: 'order',
        nodes: [
          { id: 'edge', name: tr('templates.samples.objects.routeEntry', '路由入口'), status: 'ok' },
          { id: 'order', name: tr('templates.samples.objects.orderCore', '下单服务'), status: 'warn' },
          { id: 'stock', name: tr('templates.samples.objects.stockSvc', '库存服务'), status: 'bad' },
          { id: 'stockdb', name: tr('templates.samples.objects.stockDb', '库存库'), status: 'bad' },
          { id: 'pay', name: tr('templates.samples.objects.paySvc', '支付服务'), status: 'ok' },
        ],
        edges: [
          { from: 'edge', to: 'order', state: 'ok' },
          { from: 'order', to: 'stock', state: 'bad' },
          { from: 'stock', to: 'stockdb', state: 'bad' },
          { from: 'order', to: 'pay', state: 'ok' },
        ],
      };
    case 'trace-bottleneck-diagnosis:hotspots':
      return {
        items: [
          { label: `${tr('templates.samples.objects.stockSvc', '库存服务')} reserveStock`, value: 1182, unit: 'ms' },
          { label: `${tr('templates.samples.objects.paySvc', '支付服务')} prePay`, value: 152, unit: 'ms' },
          { label: `${tr('templates.samples.objects.cacheSvc', '缓存')} GET sku:detail`, value: 6, unit: 'ms' },
        ],
      };
    case 'trace-bottleneck-diagnosis:latency':
      return {
        kind: 'line',
        unit: 'ms',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), 800, 'ms'),
        series: [
          {
            label: tr('templates.samples.metrics.p99Latency', 'P99 延迟'),
            unit: 'ms',
            points: [
              [tsAt(0), 470], [tsAt(2), 492], [tsAt(4), 515], [tsAt(6), 760], [tsAt(8), 1180], [tsAt(10), 1420],
              [tsAt(12), 1360], [tsAt(14), 1290], [tsAt(16), 1240], [tsAt(18), 1310], [tsAt(20), 1385],
            ],
          },
          {
            label: tr('templates.samples.metrics.p50Latency', 'P50 延迟'),
            unit: 'ms',
            points: [
              [tsAt(0), 94], [tsAt(2), 98], [tsAt(4), 101], [tsAt(6), 140], [tsAt(8), 188], [tsAt(10), 210],
              [tsAt(12), 204], [tsAt(14), 196], [tsAt(16), 190], [tsAt(18), 199], [tsAt(20), 207],
            ],
          },
        ],
      };
    case 'trace-bottleneck-diagnosis:logs':
      return {
        lines: [
          { index: 1, at: tsAt(10), level: 'ERROR', line: 'reserveStock failed: Lock wait timeout exceeded; try restarting transaction (sku=88231)' },
          { index: 2, at: tsAt(11), level: 'WARN', line: 'slow query 1158 ms: SELECT qty FROM stock WHERE sku_id = ? FOR UPDATE' },
        ],
      };
    case 'trace-bottleneck-diagnosis:actions':
      return {
        items: [
          { title: tr('templates.samples.items.traceAction1', '拆分热点商品库存行，并为扣减设置 200 ms 行锁超时'), kind: 'approval' },
        ],
      };

    /* ---------- Host saturation ---------- */
    case 'host-saturation-diagnosis:conclusion':
      return {
        tone: 'bad',
        points: [
          tr('templates.samples.items.hostConclusion', '计算宿主机-07 内存使用率越过 95% 后触发 OOM 终止，重启后又升回 96%；CPU 仍有余量，瓶颈在内存。'),
        ],
      };
    case 'host-saturation-diagnosis:metrics':
      return {
        items: [
          makeField(tr('templates.samples.metrics.memoryUsage', '内存使用率'), 96.4, '%', {
            compare: makeCompare('threshold', 90, 6.4, '%', 'bad', 'up', 'pp'),
          }),
          makeField(tr('templates.samples.metrics.cpuUsage', 'CPU 使用率'), 62.5, '%', {
            compare: makeCompare('threshold', 85, -22.5, '%', 'ok', 'down', 'pp'),
          }),
        ],
      };
    case 'host-saturation-diagnosis:cpu':
    case 'host-saturation-diagnosis:memory': {
      const memory = blk.key === 'memory';
      const values = memory
        ? [71.2, 74.8, 79.5, 84.1, 88.6, 92.3, 95.1, 96.8, 62.4, 84.7, 96.4]
        : [41.5, 44.2, 47.9, 52.6, 58.3, 63.1, 66.4, 64.8, 55.2, 60.7, 62.5];
      return {
        kind: 'line',
        unit: '%',
        scale: 'percent_fixed',
        threshold: makeField(tr('kpiCompare.threshold', '阈值'), memory ? 90 : 85, '%'),
        series: [
          {
            label: tr('templates.samples.objects.computeNode07', '计算宿主机-07'),
            unit: '%',
            points: values.map((v, i) => [tsAt(i * 3), v]),
          },
        ],
      };
    }
    case 'host-saturation-diagnosis:disk':
      return {
        kind: 'bar',
        orientation: 'horizontal',
        scale: 'percent_fixed',
        unit: '%',
        thresholds: [
          { value: 80, unit: '%', tone: 'warn' },
          { value: 90, unit: '%', tone: 'bad' },
        ],
        categories: [
          { label: '/data', value: 86.3, unit: '%', semantic: 'warn' },
          { label: '/', value: 71.2, unit: '%' },
          { label: '/var/log', value: 58.4, unit: '%' },
          { label: '/boot', value: 31.0, unit: '%' },
        ],
      };
    case 'host-saturation-diagnosis:io_net':
      return {
        kind: 'line',
        unit: 'B/s',
        series: [
          {
            label: tr('templates.samples.metrics.diskWrite', '磁盘写入'),
            unit: 'B/s',
            points: [12, 14, 13, 18, 26, 41, 58, 63, 37, 44, 52].map((v, i) => [tsAt(i * 3), v * 1024 * 1024]),
          },
          {
            label: tr('templates.samples.metrics.netOut', '网络出流量'),
            unit: 'B/s',
            points: [22, 21, 24, 23, 25, 24, 22, 23, 21, 24, 23].map((v, i) => [tsAt(i * 3), v * 1024 * 1024]),
          },
        ],
      };
    case 'host-saturation-diagnosis:host':
      return {
        pairs: [
          { key: tr('table.columns.host', '主机'), text: tr('templates.samples.objects.computeNode07', '计算宿主机-07') },
          { key: tr('templates.samples.items.osLabel', '操作系统'), text: 'Kylin V10 SP3' },
          { key: tr('templates.samples.items.cpuCores', 'CPU 核数'), field: makeField(tr('templates.samples.items.cpuCores', 'CPU 核数'), 16, 'count') },
          { key: tr('templates.samples.items.memTotal', '内存总量'), field: makeField(tr('templates.samples.items.memTotal', '内存总量'), 64, 'GiB') },
        ],
      };
    case 'host-saturation-diagnosis:restarts':
      return {
        events: [
          { at: tsAt(18), label: tr('templates.samples.items.hostEvent1', '内存使用率超过 95%'), kind: 'alert' },
          { at: tsAt(24), label: tr('templates.samples.items.hostEvent2', 'java 进程被 OOM Killer 终止，systemd 自动拉起'), kind: 'restart' },
          { at: tsAt(30), label: tr('templates.samples.items.hostEvent3', '内存再次升至 96%'), kind: 'alert' },
        ],
      };
    case 'host-saturation-diagnosis:logs':
      return {
        lines: [
          { index: 1, at: tsAt(24), level: 'ERROR', line: 'kernel: Out of memory: Killed process 23817 (java) total-vm:18932104kB, anon-rss:15240332kB' },
          { index: 2, at: tsAt(24), level: 'INFO', line: 'systemd[1]: order-worker.service: Scheduled restart job, restart counter is at 1.' },
        ],
      };
    case 'host-saturation-diagnosis:actions':
      return {
        items: [
          { title: tr('templates.samples.items.hostAction1', '为 order-worker 设置 MemoryMax，并排查堆外内存增长'), kind: 'approval' },
        ],
      };

    case 'trend-comparison:trend':
    case 'trend-comparison:chart':
      // Two regional clusters diverging during a transient spike.
      return {
        kind: 'line',
        unit: 'ms',
        series: [
          {
            label: `${tr('templates.samples.objects.eastAz', '华东可用区')} · ${tr('templates.samples.metrics.apiP99', '接口 P99')}`,
            unit: 'ms',
            points: [
              [tsAt(0), 32],
              [tsAt(2), 34],
              [tsAt(4), 36],
              [tsAt(6), 38],
              [tsAt(8), 41],
              [tsAt(10), 56],
              [tsAt(12), 78],
              [tsAt(14), 91],
              [tsAt(16), 96],
              [tsAt(18), 90],
              [tsAt(20), 84],
              [tsAt(22), 71],
              [tsAt(24), 62],
            ],
          },
          {
            label: `${tr('templates.samples.objects.southAz', '华南可用区')} · ${tr('templates.samples.metrics.apiP99', '接口 P99')}`,
            unit: 'ms',
            points: [
              [tsAt(0), 29],
              [tsAt(2), 30],
              [tsAt(4), 31],
              [tsAt(6), 32],
              [tsAt(8), 33],
              [tsAt(10), 34],
              [tsAt(12), 35],
              [tsAt(14), 37],
              [tsAt(16), 38],
              [tsAt(18), 37],
              [tsAt(20), 36],
              [tsAt(22), 35],
              [tsAt(24), 34],
            ],
          },
        ],
      };
    case 'top-n-ranking:ranking':
    case 'top-n-ranking:chart': {
      const metricSeries = tr('templates.samples.metrics.diskNetThroughput', '节点吞吐');
      return {
        kind: 'bar',
        orientation: 'horizontal',
        unit: 'MiB/s',
        categories: [
          { label: tr('templates.samples.objects.cdnNode', '内容分发节点'), series: metricSeries, value: 486, unit: 'MiB/s', semantic: 'error' },
          { label: tr('templates.samples.objects.mediaNode', '媒体处理节点'), series: metricSeries, value: 342, unit: 'MiB/s', semantic: 'warn' },
          { label: tr('templates.samples.objects.logCollectorNode', '日志采集节点'), series: metricSeries, value: 265, unit: 'MiB/s', semantic: 'warn' },
          { label: tr('templates.samples.objects.syncNode', '数据同步节点'), series: metricSeries, value: 218, unit: 'MiB/s' },
          { label: tr('templates.samples.objects.metricsStoreNode', '时序存储节点'), series: metricSeries, value: 164, unit: 'MiB/s' },
          { label: tr('templates.samples.objects.searchNode', '搜索索引节点'), series: metricSeries, value: 129, unit: 'MiB/s' },
          { label: tr('templates.samples.objects.backupXferNode', '备份传输节点'), series: metricSeries, value: 74, unit: 'MiB/s' },
        ],
      };
    }
    case 'distribution-heatmap:heatmap':
    case 'distribution-heatmap:chart':
      return {
        kind: 'heatmap',
        unit: 'count',
        time_x: true,
        points: buildLatencyHeatmapPoints('standalone'),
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
              [tsAt(2), 4.2],
              [tsAt(4), 4.3],
              [tsAt(6), 4.5],
              [tsAt(8), 4.7],
              [tsAt(10), 4.9],
              [tsAt(12), 4.8],
              [tsAt(14), 4.6],
              [tsAt(16), 4.5],
              [tsAt(18), 4.6],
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
}
