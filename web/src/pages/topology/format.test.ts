import { expect, it, vi } from 'vitest';
import { reasonText, summaryValue } from './format';

vi.mock('../../i18n', async () => {
  const i18n = (await import('i18next')).createInstance();
  const { default: topology } = await import('../../locales/zh-CN/topology.json');
  await i18n.init({ lng: 'zh-CN', resources: { 'zh-CN': { topology } } });
  return { default: i18n, i18n };
});

it('uses the same percentage in topology status reasons and summaries', () => {
  const value = 0.09679835390946503;
  expect(reasonText({ code: 'error_rate', params: { value } })).toBe('错误率 9.68%');
  expect(summaryValue({ key: 'error_rate', unit: 'ratio', value, tone: 'bad' })).toBe('9.68%');
  expect(reasonText({ code: 'call_failures', params: { value: 0.15 } })).toBe('失败率 15.00%');
  expect(reasonText({ code: 'error_rate', params: { value: null } })).toBe('错误率 —');
  expect(reasonText({ code: 'high_usage', params: { metrics: [{ name: 'cpu', percent: 90.123 }] } })).toBe('CPU 90.12%');
  expect(summaryValue({ key: 'cpu', unit: 'percent', value: 90.123, tone: 'bad' })).toBe('90.12%');
});
