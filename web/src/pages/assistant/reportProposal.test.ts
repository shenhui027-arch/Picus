import { describe, expect, it } from 'vitest';
import { editScopes, parseReportProposal, revisionTitleLimit, stripReportProposal } from './reportProposal';

const scope = { id: 7, version: 3, keys: ['trend', 'slow'] };
const fence = (x: unknown) => 'Two changes.\n\n```picus-edit\r\n' + JSON.stringify(x) + '\r\n```';
const edits = [{ key: 'trend', kind: 'area', before: 'slow' }, { key: 'slow', width: 'full' }];
const change = { id: 7, version: 3, edits };

describe('review a proposal anchored to the selected report version', () => {
  it('groups multiple slices by block without mixing versions', () => {
    expect(editScopes(['trend', 'trend', 'slow', 'slow'].map((key, i) => ({
      kind: 'report', report: { id: 7, version: i < 3 ? 3 : 4, key }, rows: [i],
    })))).toEqual([scope, { id: 7, version: 4, keys: ['slow'] }]);
  });
  it('extracts only one reserved block and keeps ordinary Markdown intact', () => {
    expect(parseReportProposal(fence(change), scope)).toEqual({ mode: 'proposal', edits });
    expect(stripReportProposal(fence(change))).toBe('Two changes.');
    expect(stripReportProposal(fence(change).slice(0, -7))).toBe('Two changes.');
    expect(stripReportProposal(fence(change) + '\n' + fence(change))).toBe('Two changes.\nTwo changes.');
    const reply = 'Answer\n```json\n{}\n```';
    expect(stripReportProposal(reply)).toBe(reply);
    expect(parseReportProposal(reply, scope)).toEqual({ mode: 'manual' });
  });
  it('refuses stale, unrelated, partial or executable changes as a whole', () => {
    for (const edited of [
      { ...change, id: 22 }, { ...change, version: 4 }, { ...change, edits: [...edits, ...edits] },
      { ...change, edits: [{ key: 'other', title: 'payment' }] },
      { ...change, edits: [{ key: 'slow', before: 'other' }] },
      { ...change, edits: [{ key: 'slow', data: { rows: [] } }] },
      { ...change, edits: [{ key: 'trend', window: { from_ms: 0, to_ms: 9e15 } }] },
      { ...change, edits: [{ key: 'trend', window: { from_ms: 3, to_ms: 2 } }] },
      { ...change, edits: [{ key: 'trend', series: [1, 1] }] },
    ]) expect(parseReportProposal(fence(edited), scope).mode).toBe('invalid');
    expect(parseReportProposal(fence(change) + '\n' + fence(change), scope).mode).toBe('invalid');
  });
  it('applies the report language and block-specific title limits', () => {
    expect(revisionTitleLimit('chart', 'zh-CN')).toBe(48);
    expect(revisionTitleLimit('callout', 'en')).toBe(30);
    expect(revisionTitleLimit('table', 'en')).toBe(32);
    expect(revisionTitleLimit('table', 'zh-TW')).toBe(16);
  });
  it('supports hidden, section, and after fields while enforcing safety checks', () => {
    const valid = {
      id: 7,
      version: 3,
      edits: [
        { key: 'trend', hidden: true, section: '核心指标' },
        { key: 'slow', after: 'trend', section: '' },
      ],
    };
    expect(parseReportProposal(fence(valid), scope)).toEqual({ mode: 'proposal', edits: valid.edits });

    for (const bad of [
      { id: 7, version: 3, edits: [{ key: 'trend', before: 'slow', after: 'slow' }] },
      { id: 7, version: 3, edits: [{ key: 'trend', after: 'other' }] },
      { id: 7, version: 3, edits: [{ key: 'trend', section: '<script>x</script>' }] },
      { id: 7, version: 3, edits: [{ key: 'trend', section: 'bad {brace}' }] },
    ]) {
      expect(parseReportProposal(fence(bad), scope).mode).toBe('invalid');
    }
  });
});
