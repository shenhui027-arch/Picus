import i18next from 'i18next';
import { beforeAll, describe, expect, it, vi } from 'vitest';
import en from '../../locales/en/incidents.json?raw';
import zh from '../../locales/zh-CN/incidents.json?raw';
import type { TimelineEntry } from './api';
import { timelineLine } from './timeline';

// The app's i18n instance (behind lib/format) needs a document; this test has its own.
vi.mock('../../lib/format', () => ({ formatDuration: (ms: number) => `${ms / 60_000} min` }));

const i18n = i18next.createInstance();
beforeAll(() => i18n.init({ lng: 'zh-CN', resources: { 'zh-CN': { incidents: JSON.parse(zh) }, en: { incidents: JSON.parse(en) } }, interpolation: { escapeValue: false } }));

const entry = (fields: Partial<TimelineEntry>): TimelineEntry => ({ id: 1, at: '2026-11-20T00:00:00Z', kind: 'system', actor: '', text: '', ...fields });

describe('timelineLine', () => {
  it('words a coded line and adds what was written with it', () => {
    const t = i18n.getFixedT('zh-CN', 'incidents');
    expect(timelineLine(entry({ kind: 'alert', code: 'alert_fired_created', params: { alert: 'TargetDown' }, text: '目标宕机' }), t)).toBe('TargetDown 触发，事件创建：目标宕机');
    expect(timelineLine(entry({ kind: 'human', code: 'taken_over', params: { previous: 'alice' } }), t)).toBe('从 alice 接手了事件');
    expect(timelineLine(entry({ kind: 'ai', code: 'group_attached', params: { report: 31, group: 4 } }), i18n.getFixedT('en', 'incidents')))
      .toBe('Investigation report #31 judged it related to fault group #4 and added it (can be taken out)');
  });

  it('words the values a module line carries', () => {
    const t = i18n.getFixedT('zh-CN', 'incidents');
    expect(timelineLine(entry({ code: 'restart_recorded', params: { down: '2026-11-20 10:00:00', up: '', cause: 'oom-kill', exit_code: 137 } }), t))
      .toBe('2026-11-20 10:00:00 → 未拉起，内存不足被杀（OOM），退出码 137');
    expect(timelineLine(entry({ code: 'host_security_found', params: { rule: '弱口令', count: 2, item: 'root' } }), i18n.getFixedT('en', 'incidents')))
      .toBe('Host security: 弱口令, 2 findings: root');
  });

  it('shows a line without a known code as its text', () => {
    const t = i18n.getFixedT('en', 'incidents');
    expect(timelineLine(entry({ text: '告警再次触发，事件重开' }), t)).toBe('告警再次触发，事件重开');
    expect(timelineLine(entry({ code: 'from_a_newer_server', text: 'as written' }), t)).toBe('as written');
  });
});
