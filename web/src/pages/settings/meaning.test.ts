import i18next from 'i18next';
import { beforeAll, describe, expect, it } from 'vitest';
import en from '../../locales/en/telemetry.json?raw';
import zh from '../../locales/zh-CN/telemetry.json?raw';
import { seriesMeaning } from './meaning';

const i18n = i18next.createInstance();
beforeAll(() => i18n.init({ lng: 'en', resources: { 'zh-CN': { telemetry: JSON.parse(zh) }, en: { telemetry: JSON.parse(en) } }, interpolation: { escapeValue: false } }));

describe('seriesMeaning', () => {
  it('words a built-in series by its key', () => {
    const series = { name: 'site_node_load1', meaning: '主机一分钟平均负载', meaning_key: 'node_load1', present: true };
    expect(seriesMeaning(series, i18n.getFixedT('en', 'telemetry'))).toBe('Host one-minute load average');
    expect(seriesMeaning(series, i18n.getFixedT('zh-CN', 'telemetry'))).toBe('主机一分钟平均负载');
  });

  it("keeps a site's own words when there is no key, or no text for it", () => {
    const t = i18n.getFixedT('en', 'telemetry');
    expect(seriesMeaning({ name: 'categraf_cpu_usage', meaning: '现场 CPU 使用率', present: true }, t)).toBe('现场 CPU 使用率');
    expect(seriesMeaning({ name: 'x_total', meaning: '某指标', meaning_key: 'x_total', present: false }, t)).toBe('某指标');
  });
});
