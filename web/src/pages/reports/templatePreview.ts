import type { TFunction } from 'i18next';
import type {
  PageSnapshot,
  PageTemplate,
  PersonalTemplate,
  ResolvedBlock,
  TemplateBlock,
  TemplateSlot,
} from './types';
import { DEFAULT_SAMPLE_TZ, tsAt, dayTsAt, makeField, makeCompare } from './templateSampleUtils';
import { analysisSample } from './analysisSample';
import { operationsSample } from './operationsSample';

function samplePeriodForTemplate(canonicalKey: string): { start: string; end: string } {
  if (canonicalKey === 'monthly-ops-review') {
    return { start: '2026-10-27T00:00:00.000Z', end: '2026-11-25T23:59:59.000Z' };
  }
  if (
    canonicalKey === 'capacity-forecast' ||
    canonicalKey === 'capacity-waterline' ||
    canonicalKey === 'daily-health-brief' ||
    canonicalKey === 'security-posture'
  ) {
    return { start: new Date(dayTsAt(0)).toISOString(), end: new Date(dayTsAt(6)).toISOString() };
  }
  if (canonicalKey === 'incident-postmortem' || canonicalKey === 'rca-investigation') {
    return { start: new Date(tsAt(0)).toISOString(), end: new Date(tsAt(14)).toISOString() };
  }
  if (canonicalKey === 'pod-oom-restart') {
    return { start: new Date(tsAt(0)).toISOString(), end: new Date(tsAt(30)).toISOString() };
  }
  if (canonicalKey === 'log-surge-analysis') {
    return { start: new Date(tsAt(0)).toISOString(), end: new Date(tsAt(35)).toISOString() };
  }
  return { start: new Date(tsAt(0)).toISOString(), end: new Date(tsAt(24)).toISOString() };
}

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

export function sampleDataForBlock(
  tplKey: string,
  blk: TemplateBlock,
  t?: TFunction<'reports'>,
  timezone: string = DEFAULT_SAMPLE_TZ,
): unknown {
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
            [tsAt(2), 0.002],
            [tsAt(4), 0.003],
            [tsAt(6), 0.011],
            [tsAt(8), 0.032],
            [tsAt(10), 0.056],
            [tsAt(12), 0.049],
            [tsAt(14), 0.038],
            [tsAt(16), 0.024],
            [tsAt(18), 0.014],
            [tsAt(20), 0.009],
          ],
        },
        {
          label: `${tr('templates.samples.objects.orderCore', '下单服务')} (ms)`,
          unit: 'ms',
          axis: 1,
          points: [
            [tsAt(0), 95],
            [tsAt(2), 108],
            [tsAt(4), 132],
            [tsAt(6), 240],
            [tsAt(8), 520],
            [tsAt(10), 890],
            [tsAt(12), 760],
            [tsAt(14), 540],
            [tsAt(16), 340],
            [tsAt(18), 220],
            [tsAt(20), 175],
          ],
        },
      ],
    };
  }

  const canonicalKey = canonicalTemplateKey(tplKey);
  const sampleKey = `${canonicalKey}:${blk.key}`;

  const sample = analysisSample(sampleKey, tr, timezone) ?? operationsSample(sampleKey, tr, blk);
  if (sample !== undefined) return sample;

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
              [tsAt(2), 124],
              [tsAt(4), 136],
              [tsAt(6), 158],
              [tsAt(8), 212],
              [tsAt(10), 268],
              [tsAt(12), 245],
              [tsAt(14), 220],
              [tsAt(16), 196],
              [tsAt(18), 168],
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
                [tsAt(2), 35],
                [tsAt(4), 41],
                [tsAt(6), 49],
                [tsAt(8), 58],
                [tsAt(10), 68],
                [tsAt(12), 64],
                [tsAt(14), 58],
                [tsAt(16), 52],
                [tsAt(18), 46],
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
              [tsAt(2), 128],
              [tsAt(4), 139],
              [tsAt(6), 168],
              [tsAt(8), 264],
              [tsAt(10), 380],
              [tsAt(12), 340],
              [tsAt(14), 285],
              [tsAt(16), 235],
              [tsAt(18), 202],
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
        center: 'ord',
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
  options?: { title?: string; summary?: string; sampleKey?: string; timezone?: string },
): PageSnapshot {
  const sampleKey = options?.sampleKey ?? tpl.key;
  const canonicalKey = canonicalTemplateKey(sampleKey);
  const effectiveTz = options?.timezone || DEFAULT_SAMPLE_TZ;
  const title = options?.title ?? t(`templates.titles.${sampleKey}`, {
    defaultValue: t(`templates.titles.${canonicalKey}`, { defaultValue: tpl.title }),
  });
  const summary = options?.summary ?? t(`templates.summaries.${sampleKey}`, {
    defaultValue: t(`templates.summaries.${canonicalKey}`, { defaultValue: tpl.purpose || title }),
  });
  const coverSet = new Set(tpl.cover ?? []);
  const hasSignals = (tpl.blocks ?? []).some(blk => blk.key === 'signals');
  const previewBlocks = (tpl.blocks ?? []).filter(
    blk => !(canonicalKey === 'service-health' && blk.key === 'error_rate' && hasSignals),
  );
  const blocks: ResolvedBlock[] = previewBlocks.map(blk => ({
    key: blk.key,
    type: blk.type,
    title: blk.title_key ? t(blk.title_key, { defaultValue: blk.title }) : blk.title,
    title_key: blk.title_key,
    width: blk.width,
    fold: blk.fold,
    cover: coverSet.has(blk.key),
    data: showExample ? sampleDataForBlock(sampleKey, blk, t, effectiveTz) : undefined,
    state: showExample ? 'ok' : 'missing',
  }));

  return {
    timezone: effectiveTz,
    header: {
      title,
      summary,
      period: showExample ? samplePeriodForTemplate(canonicalKey) : undefined,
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
