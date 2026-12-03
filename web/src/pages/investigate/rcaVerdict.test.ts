import { createInstance } from 'i18next';
import { expect, it } from 'vitest';
import en from '../../locales/en/investigate.json';
import zhCN from '../../locales/zh-CN/investigate.json';
import { rcaVerdictNote, rcaVerdictText } from './rcaVerdict';

const i18n = createInstance();
await i18n.init({
  lng: 'zh-CN',
  fallbackLng: false,
  resources: { 'zh-CN': { investigate: zhCN }, en: { investigate: en } },
  interpolation: { escapeValue: false },
});
const zh = i18n.getFixedT('zh-CN', 'investigate', 'rca');
const english = i18n.getFixedT('en', 'investigate', 'rca');

it.each([
  [undefined, '未发现显著异常'],
  [[], '未发现显著异常'],
  [['latency'], '已观测的延迟未见异常'],
  [['error_rate'], '已观测的错误率未见异常'],
  [['latency', 'error_rate'], '错误率与延迟均未见异常'],
])('scopes no_anomaly to observed metrics %j', (observed, want) => {
  expect(rcaVerdictText({ verdict: 'no_anomaly', observed_metrics: observed }, zh)).toBe(want);
});

it('names the metrics that could not be judged', () => {
  expect(rcaVerdictText({ verdict: 'insufficient_evidence', missing_metrics: ['latency'] }, zh)).toBe('证据不足：缺少可判断的延迟观测');
  expect(rcaVerdictText({ verdict: 'insufficient_evidence', missing_metrics: ['latency', 'error_rate'] }, zh)).toBe('证据不足：缺少可判断的错误率与延迟观测');
  expect(rcaVerdictText({ verdict: 'insufficient_evidence', missing_metrics: ['error_rate'] }, english)).toBe('Insufficient evidence: no usable error rate observations');
  // The triggering metric alone does not mean it is missing.
  expect(rcaVerdictText({ verdict: 'insufficient_evidence', alert_metric: 'latency' }, zh)).toBe('证据不足');
  expect(rcaVerdictText({ verdict: 'insufficient_evidence' }, zh)).toBe('证据不足');
  expect(rcaVerdictText({ verdict: 'no_anomaly', missing_metrics: ['error_rate'], observed_metrics: ['latency'] }, zh)).toBe('已观测的延迟未见异常');
  expect(rcaVerdictText({ verdict: 'candidates', missing_metrics: ['latency'] }, zh)).toBeNull();
});

it('shows the scoping note only under no_anomaly', () => {
  const note = '告警对象 api 在已观测的延迟指标中未找到足以解释告警的异常。';
  expect(rcaVerdictNote({ verdict: 'no_anomaly', note })).toBe(note);
  expect(rcaVerdictNote({ verdict: 'no_anomaly', note: ' ' })).toBeNull();
  expect(rcaVerdictNote({ verdict: 'insufficient_evidence', note })).toBeNull();
});
