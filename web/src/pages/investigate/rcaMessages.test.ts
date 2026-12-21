import { createInstance } from 'i18next';
import { expect, it } from 'vitest';
import en from '../../locales/en/investigate.json';
import cn from '../../locales/zh-CN/investigate.json';
import tw from '../../locales/zh-TW/investigate.json';
import { evidenceRows } from './rcaMessages';

const i18n = createInstance();
await i18n.init({
  fallbackLng: false,
  resources: { en: { investigate: en }, 'zh-CN': { investigate: cn }, 'zh-TW': { investigate: tw } },
});
const t = i18n.getFixedT('en', 'investigate', 'rca');
const candidate = { id: 'C2', against: ['旧版反证'], supports: [{ text: '原文', trace_ids: ['abc'] }] };

it('renders each evidence template in all three languages and preserves the original observation', () => {
  const value = 'svc-$t(alert) {{raw}} [E3]';
  for (const [language, locale] of Object.entries({ en, 'zh-CN': cn, 'zh-TW': tw })) {
    const translate = i18n.getFixedT(language, 'investigate', 'rca');
    const words = locale.rca.evidenceText;
    expect(Object.keys(words).sort()).toEqual(Object.keys(cn.rca.evidenceText).sort());
    for (const [code, template] of Object.entries(words)) {
      const params = (s: string) => s.match(/{{\w+}}/g)?.sort();
      expect(params(template), code).toEqual(params(cn.rca.evidenceText[code as keyof typeof words]));
    }
    const [row] = evidenceRows(translate, candidate, 'supports', {
      id: 'C2', supports: [[{ code: 'layer_change' }, { code: 'log_new', params: { template: value } }]],
    });
    expect(row.text).toBe(words.layer_change + words.log_new.replace('{{template}}', () => value));
    expect(row.trace_ids).toEqual(['abc']);
  }
});

it('keeps the entire original when metadata is old, incomplete, unknown or misaligned', () => {
  for (const messages of [undefined, { id: 'C1', against: [[{ code: 'trace_only' }]] },
    { id: 'C2', against: [[{ code: 'layer_change' }, { code: 'future_key' }]] },
    { id: 'C2', against: [[{ code: 'metric_rise' }]] }, { id: 'C2', against: [[], []] }]) {
    expect(evidenceRows(t, candidate, 'against', messages)).toEqual([{ text: '旧版反证' }]);
  }
  const [row] = evidenceRows(t, candidate, 'against', {
    id: 'C2', against: [[{ code: 'metric_quality', params: { metric: 'latency', issues: ['quality_outliers', 'quality_missing'] } }]],
  });
  expect(row.text).toContain('baseline outliers, missing samples');
});
