import { describe, expect, it } from 'vitest';
import { diffParagraphs, diffPointList, diffSentences, hasSentenceChanges, splitIntoSentences } from './diffText';

describe('diffText', () => {
  it('splits Chinese and English prose into sentences without breaking decimals, versions, or IPs', () => {
    expect(splitIntoSentences('')).toEqual([]);
    expect(splitIntoSentences('   \n  ')).toEqual([]);

    const zh = splitIntoSentences('第一句延迟 7.8 s。第二句版本 v2.3.1 正常！第三句地址 10.0.0.1 无异常。');
    expect(zh).toEqual([
      '第一句延迟 7.8 s。',
      '第二句版本 v2.3.1 正常！',
      '第三句地址 10.0.0.1 无异常。',
    ]);

    const en = splitIntoSentences('P99 reached 7.8 s. Service v2.3.1 recovered! Host 10.0.0.1 is healthy.');
    expect(en).toEqual([
      'P99 reached 7.8 s. ',
      'Service v2.3.1 recovered! ',
      'Host 10.0.0.1 is healthy.',
    ]);
  });

  it('highlights only changed sentences inside a multi-sentence paragraph', () => {
    const before = '第一句保持不变。第二句原本延迟 120 ms。第三句同样未变化。';
    const after = '第一句保持不变。第二句当前延迟 340 ms。第三句同样未变化。';

    const segs = diffSentences(before, after);
    expect(hasSentenceChanges(segs)).toBe(true);
    expect(segs).toEqual([
      { kind: 'equal', text: '第一句保持不变。' },
      { kind: 'removed', text: '第二句原本延迟 120 ms。' },
      { kind: 'added', text: '第二句当前延迟 340 ms。' },
      { kind: 'equal', text: '第三句同样未变化。' },
    ]);

    expect(hasSentenceChanges(diffSentences(before, before))).toBe(false);
  });

  it('diffs multi-paragraph text per paragraph and per sentence', () => {
    const before = [
      '系统整体运行平稳。核心指标未越线。',
      '告警规则触发 3 次。其中一条已自动恢复。',
    ].join('\n');
    const after = [
      '系统整体运行平稳。核心指标未越线。',
      '告警规则触发 5 次。其中一条已自动恢复。',
    ].join('\n');

    const paras = diffParagraphs(before, after);
    expect(paras).toHaveLength(2);
    expect(paras[0]).toEqual([{ kind: 'equal', text: '系统整体运行平稳。核心指标未越线。' }]);
    expect(paras[1]).toEqual([
      { kind: 'removed', text: '告警规则触发 3 次。' },
      { kind: 'added', text: '告警规则触发 5 次。' },
      { kind: 'equal', text: '其中一条已自动恢复。' },
    ]);
  });

  it('aligns bullet points into equal, changed, removed, and added items', () => {
    const items = diffPointList(
      [
        '错误率稳定在 0.2%。',
        'P99 延迟为 180 ms。已超过基线。',
        '旧结论条目已废弃。',
      ],
      [
        '错误率稳定在 0.2%。',
        'P99 延迟为 95 ms。已超过基线。',
        '新增一条建议措施。',
      ],
    );

    expect(items.map(i => i.kind)).toEqual(['equal', 'changed', 'removed', 'added']);
    expect(items[1].segments).toEqual([
      { kind: 'removed', text: 'P99 延迟为 180 ms。' },
      { kind: 'added', text: 'P99 延迟为 95 ms。' },
      { kind: 'equal', text: '已超过基线。' },
    ]);
  });

  it('keeps shifted similar items paired and separates unrelated replacements into removed and added', () => {
    const items = diffPointList(
      [
        '已下线旧告警规则。',
        'P99 延迟为 180 ms。已超过基线。',
      ],
      [
        'P99 延迟为 95 ms。已超过基线。',
        '新增熔断降级策略。',
      ],
    );

    expect(items.map(i => i.kind)).toEqual(['removed', 'changed', 'added']);
    expect(items[0].beforeText).toBe('已下线旧告警规则。');
    expect(items[2].afterText).toBe('新增熔断降级策略。');

    const paras = diffParagraphs(
      '旧段落描述缓存命中率。\n第三句保留。',
      '全新段落说明网关限流。\n第三句保留。',
    );
    expect(paras).toEqual([
      [{ kind: 'removed', text: '旧段落描述缓存命中率。' }],
      [{ kind: 'added', text: '全新段落说明网关限流。' }],
      [{ kind: 'equal', text: '第三句保留。' }],
    ]);
  });
});
