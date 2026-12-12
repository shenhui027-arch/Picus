import { describe, expect, it, vi } from 'vitest';

// The real English and Traditional Chinese texts, so what is checked is what a reader would see.
vi.mock('../i18n', async () => {
  const { default: i18next } = await import('i18next');
  const files = import.meta.glob<Record<string, unknown>>('../locales/{en,zh-TW}/{errors,telemetry,investigate}.json', { eager: true, import: 'default' });
  const resources: Record<string, Record<string, Record<string, unknown>>> = {};
  for (const [path, tree] of Object.entries(files)) {
    const [, language, file] = /locales\/([^/]+)\/([^/]+)\.json$/.exec(path)!;
    (resources[language] ??= {})[file] = tree;
  }
  const instance = i18next.createInstance();
  await instance.init({ lng: 'en', fallbackLng: false, resources, interpolation: { escapeValue: false } });
  return { default: instance };
});

const { default: i18n } = await import('../i18n');
const { errorText } = await import('./api');
const { draftRejectedDetail } = await import('../pages/investigate/draftProblems');

const han = /[一-鿿]/;

describe('coded texts in English', () => {
  it('word the cause of a failed restore instead of passing the server’s Chinese along', () => {
    const text = errorText('alertrules.restore_reload_failed', {
      detail: 'Prometheus 没能加载新的规则：10 秒内没有响应',
      cause_code: 'alertrules.reload_timeout',
      cause_params: { seconds: 10 },
    }, '规则没有保存');
    expect(text).toContain('within 10 seconds');
    expect(text).not.toMatch(han);
  });

  it('word why the loaded rules could not be read, also inside a failed restore', () => {
    const unreadable = { cause_code: 'telemetry.query_timeout', cause_params: { source: 'Prometheus' }, detail: 'Prometheus 在 10 秒内没有返回结果' };
    const text = errorText('alertrules.rules_unreadable', unreadable, '');
    expect(text).toContain("Prometheus didn't answer in time");
    expect(text).not.toMatch(han);
    const restore = errorText('alertrules.restore_reload_failed', { detail: '', cause_code: 'alertrules.rules_unreadable', cause_params: unreadable }, '');
    expect(restore).toContain("couldn't read the rules Prometheus has loaded (Prometheus didn't answer in time");
    expect(errorText('alertrules.reload_url_invalid', null, '地址不合法')).not.toMatch(han);
  });

  it('keep the server’s detail when the cause has no code', () => {
    expect(errorText('alertrules.restore_failed', { detail: 'commit: conn closed' }, '')).toContain('(commit: conn closed)');
  });

  it('word both outcomes of a probe timeout and a source change', () => {
    expect(errorText('telemetry.capabilities_probe_timeout', { cached: true }, '本次探测超时')).toBe('The probe timed out; showing the previous result');
    expect(errorText('telemetry.capabilities_probe_timeout', { cached: false }, '本次探测超时')).toBe('The probe timed out');
    expect(errorText('telemetry.capabilities_source_changed', null, '探测期间指标数据源已切换')).not.toMatch(han);
  });

  it('word each problem of a rejected draft', () => {
    const t = i18n.getFixedT('en', 'investigate');
    const detail = draftRejectedDetail({
      detail: '依据引用的 "E9" 不是本次运行里成功工具调用的引用号',
      problems: [
        { code: 'evidence_ref_unknown', params: { refs: ['E9'], available: ['E1', 'E2'] } },
        { code: 'candidate_unknown', params: { candidate: 'C7', available: [] } },
        { code: 'earlier_top_root_cause', params: { top_object: 'mysql@node-1:3306' } },
        { code: 'root_cause_empty' },
      ],
    }, t);
    expect(detail).toBe([
      'The evidence cites E9, which are not references of this run\'s successful tool calls (available: E1, E2)',
      'Candidate C7 is not in the last root-cause candidate result (available: none)',
      'The root cause is not mysql@node-1:3306, the top candidate of an earlier call, and why it was ruled out cites no tool result',
      'The conclusion is a root cause, but none is written',
    ].join('; '));
    expect(t('systemGaps.draft_rejected', { detail })).not.toMatch(han);
    expect(t('systemGaps.check_waived', { detail })).not.toMatch(han);
  });

  it('keep the server detail of a rejection it could not tell apart', () => {
    const t = i18n.getFixedT('en', 'investigate');
    expect(draftRejectedDetail({ detail: '校验时出现内部错误' }, t)).toBe('校验时出现内部错误');
  });

  it('word the Loki failure from its inner code', () => {
    const t = i18n.getFixedT('en', 'telemetry');
    const error = errorText('telemetry.source_unreachable', { source: 'Loki', reason: 'refused' }, '连接 Loki 异常：拒绝连接');
    expect(t('services.warnings.loki_failed', { error })).not.toMatch(han);
  });

  it('list the window lengths a terminal request may ask for', () => {
    const text = errorText('actions.minutes_invalid', { param: 'minutes', choices: '30/60/120/240/480' }, '参数 minutes 不合法');
    expect(text).toBe('Invalid duration; choose 30/60/120/240/480 minutes');
  });
});

describe('coded texts in Traditional Chinese', () => {
  it('word a probe timeout', () => {
    expect(i18n.getFixedT('zh-TW', 'telemetry')('errors.capabilities_probe_timeout', { cached: true })).toBe('本次探測超時，顯示的是上一次的結果');
  });

  it('list the window lengths a terminal request may ask for', () => {
    expect(i18n.getFixedT('zh-TW', 'errors')('actions.minutes_invalid', { choices: '30/60/120/240/480' })).toBe('時長不合法，可選 30/60/120/240/480 分鐘');
  });
});
