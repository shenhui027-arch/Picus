import type { TFunction } from 'i18next';
import { describe, expect, it } from 'vitest';
import enReports from '../../locales/en/reports.json';
import { buildTemplateSnapshot, resolvePersonalTemplate, sampleDataForBlock } from './templatePreview';
import type { ChartBlockData, PageTemplate, PersonalTemplate, TemplateBlock } from './types';

function lookupEn(key: string): string | undefined {
  const parts = key.split('.');
  let cur: unknown = enReports;
  for (const part of parts) {
    if (!cur || typeof cur !== 'object' || !(part in cur)) return undefined;
    cur = (cur as Record<string, unknown>)[part];
  }
  return typeof cur === 'string' ? cur : undefined;
}

const tEnMock = ((key: string, opts?: { defaultValue?: string }) =>
  lookupEn(key) ?? opts?.defaultValue ?? key) as unknown as TFunction<'reports'>;

const tMock = ((key: string, opts?: { defaultValue?: string }) =>
  opts?.defaultValue ?? key) as unknown as TFunction<'reports'>;

function blk(
  key: string,
  type: TemplateBlock['type'],
  kind?: TemplateBlock['kind'],
): TemplateBlock {
  return { key, type, kind, width: 'full', slots: [] };
}

const VISIBLE_TEMPLATES: PageTemplate[] = [
  {
    key: 'trace-bottleneck-diagnosis',
    version: 1,
    title: '慢调用链与下游瓶颈分析',
    category: 'analysis',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['trace', 'hotspots', 'latency'],
    example: true,
    blocks: [
      blk('conclusion', 'callout'),
      blk('metrics', 'stats'),
      blk('trace', 'waterfall'),
      blk('topology', 'topology'),
      blk('hotspots', 'ranking'),
      blk('latency', 'chart', 'line'),
      blk('logs', 'log_excerpt'),
      blk('actions', 'action_list'),
    ],
  },
  {
    key: 'host-saturation-diagnosis',
    version: 1,
    title: '主机资源饱和诊断',
    category: 'analysis',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['metrics', 'cpu', 'memory', 'disk'],
    example: true,
    blocks: [
      blk('conclusion', 'callout'),
      blk('metrics', 'stats'),
      blk('cpu', 'chart', 'line'),
      blk('memory', 'chart', 'line'),
      blk('disk', 'chart', 'bar'),
      blk('io_net', 'chart', 'line'),
      blk('host', 'kv'),
      blk('restarts', 'timeline'),
      blk('logs', 'log_excerpt'),
      blk('actions', 'action_list'),
    ],
  },
  {
    key: 'incident-postmortem',
    version: 1,
    title: '事件复盘报告',
    category: 'incident',
    entrypoints: ['postmortem'],
    skills: [],
    slots: [],
    cover: ['metrics', 'timeline', 'action_items'],
    example: true,
    blocks: [
      blk('summary', 'callout'),
      blk('metrics', 'stats'),
      blk('metric-1', 'chart', 'line'),
      blk('impact', 'kv'),
      blk('timeline', 'timeline'),
      blk('root_cause', 'text'),
      blk('topology', 'topology'),
      blk('evidence', 'evidence'),
      blk('candidates', 'ranking'),
      blk('verification', 'checklist'),
      blk('disposal', 'table'),
      blk('action_items', 'table'),
      blk('lessons', 'text'),
      blk('gaps', 'checklist'),
      blk('process', 'stats'),
    ],
  },
  {
    key: 'rca-investigation',
    version: 1,
    title: '故障根因调查',
    category: 'incident',
    entrypoints: ['investigation'],
    skills: [],
    slots: [],
    cover: ['metrics', 'candidates', 'timeline'],
    example: true,
    blocks: [
      blk('conclusion', 'callout'),
      blk('metrics', 'stats'),
      blk('candidates', 'ranking'),
      blk('timeline', 'timeline'),
      blk('topology', 'topology'),
      blk('impact', 'kv'),
      blk('verification', 'checklist'),
      blk('evidence', 'evidence'),
      blk('context', 'text'),
      blk('gaps', 'checklist'),
      blk('actions', 'action_list'),
      blk('process', 'stats'),
    ],
  },
  {
    key: 'service-health',
    version: 1,
    title: '服务健康分析',
    category: 'analysis',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['signals', 'error_rate', 'qps'],
    example: true,
    blocks: [
      blk('conclusion', 'callout'),
      blk('metrics', 'stats'),
      blk('quantiles', 'stats'),
      blk('qps', 'chart', 'line'),
      blk('signals', 'chart', 'line'),
      blk('error_rate', 'chart', 'line'),
      blk('error_groups', 'chart', 'bar'),
      blk('topology', 'topology'),
      blk('trace', 'waterfall'),
      blk('hotspots', 'ranking'),
      blk('distribution', 'chart', 'heatmap'),
      blk('logs', 'log_excerpt'),
      blk('actions', 'action_list'),
    ],
  },
  {
    key: 'pod-oom-restart',
    version: 1,
    title: '容器 OOM 与异常重启复盘',
    category: 'analysis',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['metrics', 'memory', 'timeline'],
    example: true,
    blocks: [
      blk('conclusion', 'callout'),
      blk('metrics', 'stats'),
      blk('memory', 'sparkline'),
      blk('timeline', 'timeline'),
      blk('identity', 'kv'),
      blk('actions', 'action_list'),
    ],
  },
  {
    key: 'log-surge-analysis',
    version: 1,
    title: '日志异常突增分析',
    category: 'analysis',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['metrics', 'levels', 'patterns'],
    example: true,
    blocks: [
      blk('metrics', 'stats'),
      blk('levels', 'chart', 'stacked_bar'),
      blk('patterns', 'ranking'),
      blk('samples', 'log_excerpt'),
      blk('changes', 'timeline'),
    ],
  },
  {
    key: 'post-release-verify',
    version: 1,
    title: '发布或变更后健康验证',
    category: 'analysis',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['conclusion', 'comparison', 'error_rate'],
    example: true,
    blocks: [
      blk('conclusion', 'callout'),
      blk('comparison', 'comparison'),
      blk('error_rate', 'sparkline'),
      blk('p99', 'sparkline'),
      blk('errors', 'log_excerpt'),
      blk('probes', 'checklist'),
      blk('evidence', 'evidence'),
    ],
  },
  {
    key: 'general-analysis',
    version: 1,
    title: '通用分析',
    category: 'analysis',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['main', 'metrics', 'conclusion'],
    example: true,
    blocks: [
      blk('conclusion', 'callout'),
      blk('metrics', 'stats'),
      blk('main', 'chart', 'line'),
      blk('evidence', 'evidence'),
    ],
  },
  {
    key: 'daily-health-brief',
    version: 2,
    title: '每日健康简报',
    category: 'periodic',
    entrypoints: ['scheduled_workflow'],
    skills: [],
    slots: [],
    cover: ['metrics', 'waterline', 'incidents'],
    example: true,
    blocks: [
      blk('metrics', 'stats'),
      blk('incidents', 'chart', 'bar'),
      blk('waterline', 'chart', 'bar'),
      blk('services', 'table'),
    ],
  },
  {
    key: 'scheduled-inspection',
    version: 1,
    title: '定时巡检结果',
    category: 'periodic',
    entrypoints: ['inspection'],
    skills: [],
    slots: [],
    cover: ['counts', 'distribution', 'changes'],
    example: true,
    blocks: [
      blk('score', 'scorecard'),
      blk('counts', 'stats'),
      blk('distribution', 'chart', 'donut'),
      blk('changes', 'table'),
      blk('checks', 'checklist'),
    ],
  },
  {
    key: 'capacity-forecast',
    version: 2,
    title: '容量周报与水位预测',
    category: 'periodic',
    entrypoints: ['scheduled_workflow'],
    skills: [],
    slots: [],
    cover: ['hosts', 'services', 'top'],
    example: true,
    blocks: [
      blk('hosts', 'chart', 'line'),
      blk('services', 'chart', 'line'),
      blk('top', 'chart', 'bar'),
      blk('forecast', 'chart', 'bar'),
      blk('waterline', 'chart', 'gauge'),
      blk('trend', 'chart', 'area'),
    ],
  },
  {
    key: 'security-posture',
    version: 2,
    title: '主机安全态势与合规周报',
    category: 'periodic',
    entrypoints: ['security_scan'],
    skills: [],
    slots: [],
    cover: ['severity', 'progress', 'findings'],
    example: true,
    blocks: [
      blk('severity', 'stats'),
      blk('progress', 'chart', 'donut'),
      blk('findings', 'table'),
    ],
  },
  {
    key: 'monthly-ops-review',
    version: 1,
    title: '运行月报',
    category: 'periodic',
    entrypoints: ['scheduled_workflow'],
    skills: [],
    slots: [],
    cover: ['metrics', 'trend', 'services'],
    example: true,
    blocks: [
      blk('metrics', 'stats'),
      blk('trend', 'chart', 'stacked_bar'),
      blk('services', 'chart', 'bar'),
      blk('rules', 'chart', 'bar'),
      blk('major', 'table'),
      blk('actions', 'table'),
    ],
  },
  {
    key: 'trend-comparison',
    version: 1,
    title: '趋势对比',
    category: 'chart',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['trend'],
    example: true,
    blocks: [blk('trend', 'chart', 'line')],
  },
  {
    key: 'top-n-ranking',
    version: 1,
    title: 'TopN 排行',
    category: 'chart',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['ranking'],
    example: true,
    blocks: [blk('ranking', 'chart', 'bar')],
  },
  {
    key: 'distribution-heatmap',
    version: 1,
    title: '分布热力图',
    category: 'chart',
    entrypoints: ['assistant'],
    skills: [],
    slots: [],
    cover: ['heatmap'],
    example: true,
    blocks: [blk('heatmap', 'chart', 'heatmap')],
  },
];

describe('templatePreview', () => {
  it('populates non-null sample data for every block of every visible template without duplicate previews', () => {
    const serializedCharts = new Set<string>();

    for (const tpl of VISIBLE_TEMPLATES) {
      const snap = buildTemplateSnapshot(tpl, true, tMock);
      // service-health's error-rate chart only stands in for a missing dual-axis chart.
      const shown = tpl.blocks.filter(b => !(tpl.key === 'service-health' && b.key === 'error_rate'));
      expect(snap.blocks).toHaveLength(shown.length);

      for (const block of snap.blocks) {
        expect(block.data).not.toBeNull();
        expect(block.data).toBeDefined();
      }

      const primaryChart = snap.blocks.find(b => b.type === 'chart' || b.type === 'sparkline');
      if (primaryChart) {
        const key = JSON.stringify(primaryChart.data);
        expect(serializedCharts.has(key)).toBe(false);
        serializedCharts.add(key);
      }

      const serialized = JSON.stringify(snap);
      expect(serialized).not.toContain('api-01');
      expect(serialized).not.toContain('datastore-01');
      expect(serialized).not.toContain('order-service');
    }
  });

  it('gives each template a curve shape matching its domain story', () => {
    // 1. Capacity forecast: steady monotonic rise crossing 85% threshold.
    const capHosts = sampleDataForBlock(
      'capacity-forecast',
      blk('hosts', 'chart', 'line'),
      tMock,
    ) as ChartBlockData;
    const capVals = capHosts.series![0].points.map(([, v]) => v as number);
    for (let i = 1; i < capVals.length; i += 1) {
      expect(capVals[i]).toBeGreaterThan(capVals[i - 1]);
    }
    expect(capVals[0]).toBeLessThan(85);
    expect(capVals[capVals.length - 1]).toBeGreaterThan(85);

    // 2. Pod OOM: sawtooth climb to threshold then sharp drop after restart.
    const oomMem = sampleDataForBlock(
      'pod-oom-restart',
      blk('memory', 'sparkline'),
      tMock,
    ) as ChartBlockData;
    const oomVals = oomMem.series![0].points.map(([, v]) => v as number);
    expect(Math.max(...oomVals)).toBeGreaterThan(950);
    expect(oomVals.some((v, idx) => idx > 0 && oomVals[idx - 1] - v > 500)).toBe(true);

    // 3. Log surge: sharp >10x spike in ERROR logs vs calm baseline.
    const logLevels = sampleDataForBlock(
      'log-surge-analysis',
      blk('levels', 'chart', 'stacked_bar'),
      tMock,
    ) as ChartBlockData;
    const errVals = (logLevels.categories ?? [])
      .filter(c => c.series === 'ERROR')
      .map(c => c.value);
    expect(Math.max(...errVals)).toBeGreaterThan(Math.min(...errVals) * 10);

    // 4. Post-release verify: step-down drop in error rate and latency.
    const releaseErr = sampleDataForBlock(
      'post-release-verify',
      blk('error_rate', 'sparkline'),
      tMock,
    ) as ChartBlockData;
    const relVals = releaseErr.series![0].points.map(([, v]) => v as number);
    expect(relVals[0]).toBeGreaterThan(0.02);
    expect(relVals[relVals.length - 1]).toBeLessThan(0.005);

    // 5. Top-N ranking: descending throughput bars in MiB/s (not % ratios).
    const topN = sampleDataForBlock(
      'top-n-ranking',
      blk('ranking', 'chart', 'bar'),
      tMock,
    ) as ChartBlockData;
    expect(topN.unit).toBe('MiB/s');
    const topVals = (topN.categories ?? []).map(c => c.value);
    for (let i = 1; i < topVals.length; i += 1) {
      expect(topVals[i]).toBeLessThan(topVals[i - 1]);
    }
  });

  it('builds incident-postmortem preview cleanly in English without Chinese characters', () => {
    const pmTpl = VISIBLE_TEMPLATES.find(tpl => tpl.key === 'incident-postmortem')!;
    const enSnap = buildTemplateSnapshot(pmTpl, true, tEnMock);
    const serialized = JSON.stringify(enSnap);
    expect(serialized).not.toMatch(/[\u4e00-\u9fff]/);
    const tl = enSnap.blocks.find(b => b.key === 'timeline')?.data as { events?: { phase?: string }[] };
    expect(tl.events?.some(ev => ev.phase === 'onset')).toBe(true);
  });

  it('preserves personal.key when resolving a legacy personal template for Assistant URLs', () => {
    const base: PageTemplate = {
      ...VISIBLE_TEMPLATES.find(tpl => tpl.key === 'service-health')!,
      slots: [
        {
          key: 'qps',
          label: 'QPS',
          required: false,
          sources: [{ kind: 'query_promql', pick: 'series' }],
        },
      ],
    };
    const personal: PersonalTemplate = {
      key: 'personal:42',
      name: 'My Service Health',
      template_key: 'service-health',
      template_version: 1,
      bindings: { qps: { kind: 'query_promql', pick: 'series' } },
      created_at: '2026-12-25T10:00:00Z',
    };
    const resolved = resolvePersonalTemplate(personal, [base]);
    expect(resolved).not.toBeNull();
    expect(resolved!.key).toBe('personal:42');
    expect(resolved!.title).toBe('My Service Health');
    expect(resolved!.slots[0].sources).toEqual([{ kind: 'query_promql', pick: 'series' }]);
  });
});
